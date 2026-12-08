// Package modelbackend forwards the Anthropic Messages requests of the
// agents to a model provider, translates them for OpenAI chat completions
// APIs, keys them for a reply store and prices their replies. backendstore
// and the agent server share it.
package modelbackend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	modelstub "github.com/skycoin/skycoin-cx-agents/modelstub-go"
)

// The ports send Anthropic Messages requests and read Anthropic replies.
// A provider is the API the backend forwards them to: the Anthropic
// Messages API as it is, or an OpenAI chat completions API, which local
// servers such as Ollama and llama.cpp also serve, through the
// translations below. The ports do not change with the provider.
const (
	ProviderAnthropic = "anthropic"
	ProviderOpenAI    = "openai"
	// ProviderOpenRouter is OpenRouter, an OpenAI chat completions API for
	// many models. zclaw-c/n0009-main-config.h has the same URL.
	ProviderOpenRouter = "openrouter"
)

// ProviderDefaultUpstream is the URL of each provider's hosted API.
var ProviderDefaultUpstream = map[string]string{
	ProviderAnthropic:  "https://api.anthropic.com/v1/messages",
	ProviderOpenAI:     "https://api.openai.com/v1/chat/completions",
	ProviderOpenRouter: "https://openrouter.ai/api/v1/chat/completions",
}

// StoreKey is the key of a request in the store: the hex SHA-256 of the
// provider, the model the request goes to, the reply limit and reasoning
// the forwarded copy carries, and the request bytes, so a reply is only
// reused for a request that goes upstream the same. With no reply limit and
// no reasoning the key is the one stores were recorded with before.
func StoreKey(provider, model string, maxTokens int, reasoning json.RawMessage, body []byte) string {
	h := sha256.New()
	if maxTokens == 0 && len(reasoning) == 0 {
		fmt.Fprintf(h, "backendstore key 2\x00%s\x00%s\x00", provider, model)
	} else {
		fmt.Fprintf(h, "backendstore key 3\x00%s\x00%s\x00%d\x00%s\x00", provider, model, maxTokens, reasoning)
	}
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// RequestModel is the model an Anthropic request names, or "" when the body
// is not JSON or names none.
func RequestModel(body []byte) string {
	var r struct {
		Model string `json:"model"`
	}
	json.Unmarshal(body, &r)
	return r.Model
}

// RequestModelSet returns the request with its model replaced, keeping the
// other fields as they are.
func RequestModelSet(body []byte, model string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(model)
	fields["model"] = encoded
	return json.Marshal(fields)
}

// RequestCacheMark returns the request with a cache breakpoint on its system
// prompt, so the tools and the system prompt are cached as one prefix
// (https://platform.claude.com/docs/en/build-with-claude/prompt-caching).
// A system string becomes one text block, and a block array gets the mark
// on its last block. A request with no system prompt is returned as it is.
func RequestCacheMark(body []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	system, found := fields["system"]
	if !found {
		return body, nil
	}
	mark := json.RawMessage(`{"type":"ephemeral"}`)
	var text string
	if json.Unmarshal(system, &text) == nil {
		if text == "" {
			return body, nil
		}
		blocks, err := json.Marshal([]map[string]any{{"type": "text", "text": text, "cache_control": mark}})
		if err != nil {
			return nil, err
		}
		fields["system"] = blocks
		return json.Marshal(fields)
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(system, &blocks); err != nil {
		return nil, fmt.Errorf("system is neither a string nor a block array: %w", err)
	}
	if len(blocks) == 0 {
		return body, nil
	}
	if _, marked := blocks[len(blocks)-1]["cache_control"]; marked {
		return body, nil
	}
	blocks[len(blocks)-1]["cache_control"] = mark
	encoded, err := json.Marshal(blocks)
	if err != nil {
		return nil, err
	}
	fields["system"] = encoded
	return json.Marshal(fields)
}

// Forward sends an Anthropic request body to the provider at
// upstream and returns the reply as an Anthropic reply.
func Forward(provider, upstream, apiKey, apiVersion string, body []byte) (int, []byte, error) {
	return ForwardThrough(http.DefaultClient, provider, upstream, apiKey, apiVersion, body)
}

// ForwardThrough is Forward with client, such as one whose transport goes
// through a proxy to an upstream only the proxy can resolve.
func ForwardThrough(client *http.Client, provider, upstream, apiKey, apiVersion string, body []byte) (int, []byte, error) {
	if upstream == "" {
		return 0, nil, errors.New("a live request with no upstream")
	}
	outgoing := body
	if ProviderOpenAIFormat(provider) {
		var err error
		if outgoing, err = AnthropicRequestToOpenAIConvert(body); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequest(http.MethodPost, upstream, bytes.NewReader(outgoing))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	switch provider {
	case ProviderAnthropic:
		req.Header.Set("anthropic-version", apiVersion)
		if apiKey != "" {
			req.Header.Set("x-api-key", apiKey)
		}
	case ProviderOpenAI, ProviderOpenRouter:
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	default:
		return 0, nil, fmt.Errorf("unknown provider %q", provider)
	}
	// Go keeps a custom header such as x-api-key on a redirect to another
	// host, so the key would follow it. A provider call follows no redirect.
	noRedirectClient := *client
	noRedirectClient.CheckRedirect = func(redirected *http.Request, _ []*http.Request) error {
		return fmt.Errorf("the upstream redirected to %s, and a request that holds a key follows no redirect", redirected.URL.Redacted())
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	if ProviderOpenAIFormat(provider) {
		return AnthropicReplyFromOpenAI(resp.StatusCode, reply)
	}
	return resp.StatusCode, reply, nil
}

type anthropicBlock struct {
	Type              string                `json:"type"`
	Text              string                `json:"text,omitempty"`
	Identifier        string                `json:"id,omitempty"`
	ToolName          string                `json:"name,omitempty"`
	Input             json.RawMessage       `json:"input,omitempty"`
	ToolUseIdentifier string                `json:"tool_use_id,omitempty"`
	Content           json.RawMessage       `json:"content,omitempty"`
	ToolCallFailed    bool                  `json:"is_error,omitempty"`
	Source            *anthropicImageSource `json:"source,omitempty"`
}

// anthropicImageSource is the base64 source of an image block.
type anthropicImageSource struct {
	Type       string `json:"type"`
	MediaType  string `json:"media_type,omitempty"`
	Base64Text string `json:"data,omitempty"`
}

type anthropicTurn struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	ToolName    string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model     string              `json:"model"`
	MaxTokens int                 `json:"max_tokens,omitempty"`
	Reasoning json.RawMessage     `json:"reasoning,omitempty"`
	System    anthropicSystemText `json:"system,omitempty"`
	Messages  []anthropicTurn     `json:"messages"`
	Tools     []anthropicTool     `json:"tools,omitempty"`
}

// anthropicSystemText is the system prompt, sent as a string or, by pi, as
// a list of text blocks, which it joins.
type anthropicSystemText string

func (s *anthropicSystemText) UnmarshalJSON(jsonBytes []byte) error {
	var blocks []anthropicBlock
	if json.Unmarshal(jsonBytes, &blocks) != nil {
		var text string
		if err := json.Unmarshal(jsonBytes, &text); err != nil {
			return err
		}
		*s = anthropicSystemText(text)
		return nil
	}
	var b bytes.Buffer
	for i, block := range blocks {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(block.Text)
	}
	*s = anthropicSystemText(b.String())
	return nil
}

type anthropicUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type anthropicReply struct {
	Identifier string           `json:"id"`
	Type       string           `json:"type"`
	Role       string           `json:"role"`
	Model      string           `json:"model"`
	Content    []anthropicBlock `json:"content"`
	StopReason string           `json:"stop_reason"`
	Usage      *anthropicUsage  `json:"usage,omitempty"`
}

type openAIToolCall struct {
	Identifier string `json:"id"`
	Type       string `json:"type"`
	Function   struct {
		ToolName  string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAITurn struct {
	Role               string           `json:"role"`
	Content            *string          `json:"content"`
	ToolCalls          []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallIdentifier string           `json:"tool_call_id,omitempty"`
	// Parts is the content as a list of parts, which a message with images
	// needs. It is sent in place of Content when set.
	Parts []openAIPart `json:"-"`
}

// openAIPart is a part of a message content given as a list: text or an
// image as a data URL.
type openAIPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url,omitempty"`
}

// openAIMessagePlain is openAIMessage without its JSON methods.
type openAITurnPlain openAITurn

func (m openAITurn) MarshalJSON() ([]byte, error) {
	if len(m.Parts) == 0 {
		return json.Marshal(openAITurnPlain(m))
	}
	return json.Marshal(struct {
		openAITurnPlain
		Content []openAIPart `json:"content"`
	}{openAITurnPlain(m), m.Parts})
}

func (m *openAITurn) UnmarshalJSON(jsonBytes []byte) error {
	var probe struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(jsonBytes, &probe); err != nil {
		return err
	}
	if !bytes.HasPrefix(bytes.TrimSpace(probe.Content), []byte("[")) {
		return json.Unmarshal(jsonBytes, (*openAITurnPlain)(m))
	}
	var withParts struct {
		Role       string           `json:"role"`
		Content    []openAIPart     `json:"content"`
		ToolCalls  []openAIToolCall `json:"tool_calls"`
		ToolCallID string           `json:"tool_call_id"`
	}
	if err := json.Unmarshal(jsonBytes, &withParts); err != nil {
		return err
	}
	*m = openAITurn{Role: withParts.Role, ToolCalls: withParts.ToolCalls, ToolCallIdentifier: withParts.ToolCallID, Parts: withParts.Content}
	return nil
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		ToolName    string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type openAIRequest struct {
	Model     string          `json:"model"`
	MaxTokens int             `json:"max_tokens,omitempty"`
	Reasoning json.RawMessage `json:"reasoning,omitempty"`
	Messages  []openAITurn    `json:"messages"`
	Tools     []openAITool    `json:"tools,omitempty"`
}

type openAIReply struct {
	Identifier string `json:"id"`
	Model      string `json:"model"`
	Choices    []struct {
		Turn         openAITurn `json:"message"`
		FinishReason string     `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage,omitempty"`
	Error *struct {
		ErrorText string `json:"message"`
		Type      string `json:"type"`
	} `json:"error,omitempty"`
}

func stringPointer(s string) *string { return &s }

// anthropicBlocks reads message content, a string or a list of blocks.
func anthropicBlocks(content json.RawMessage) ([]anthropicBlock, error) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return []anthropicBlock{{Type: "text", Text: text}}, nil
	}
	var blocks []anthropicBlock
	err := json.Unmarshal(content, &blocks)
	return blocks, err
}

// AnthropicRequestToOpenAIConvert translates an Anthropic Messages request into
// an OpenAI chat completions request. The system prompt becomes the first
// message, a tool_use block a tool call of the assistant message and a
// tool_result block a message of role tool.
func AnthropicRequestToOpenAIConvert(body []byte) ([]byte, error) {
	var in anthropicRequest
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	out := openAIRequest{Model: in.Model, MaxTokens: in.MaxTokens, Reasoning: in.Reasoning}
	if in.System != "" {
		out.Messages = append(out.Messages, openAITurn{Role: "system", Content: stringPointer(string(in.System))})
	}
	for _, m := range in.Messages {
		blocks, err := anthropicBlocks(m.Content)
		if err != nil {
			return nil, err
		}
		turn := openAITurn{Role: m.Role}
		var text bytes.Buffer
		var parts []openAIPart
		images := false
		for _, b := range blocks {
			switch b.Type {
			case "text":
				text.WriteString(b.Text)
				parts = append(parts, openAIPart{Type: "text", Text: b.Text})
			case "image":
				part, err := openAIImagePart(b.Source)
				if err != nil {
					return nil, err
				}
				parts, images = append(parts, part), true
			case "tool_use":
				call := openAIToolCall{Identifier: b.Identifier, Type: "function"}
				call.Function.ToolName = b.ToolName
				call.Function.Arguments = string(b.Input)
				turn.ToolCalls = append(turn.ToolCalls, call)
			case "tool_result":
				toolResultText := modelstub.ToolResultText(b.Content)
				if b.ToolCallFailed {
					toolResultText = "error: " + toolResultText
				}
				out.Messages = append(out.Messages, openAITurn{Role: "tool", ToolCallIdentifier: b.ToolUseIdentifier, Content: stringPointer(toolResultText)})
			default:
				return nil, fmt.Errorf("content block of type %q has no translation", b.Type)
			}
		}
		if images {
			if m.Role != "user" || len(turn.ToolCalls) > 0 {
				return nil, fmt.Errorf("an image in a %s message has no translation", m.Role)
			}
			turn.Parts = parts
			out.Messages = append(out.Messages, turn)
			continue
		}
		if text.Len() > 0 || len(turn.ToolCalls) > 0 {
			if text.Len() > 0 || m.Role != "assistant" {
				turn.Content = stringPointer(text.String())
			}
			out.Messages = append(out.Messages, turn)
		}
	}
	for _, t := range in.Tools {
		toolDefinition := openAITool{Type: "function"}
		toolDefinition.Function.ToolName = t.ToolName
		toolDefinition.Function.Description = t.Description
		toolDefinition.Function.Parameters = t.InputSchema
		out.Tools = append(out.Tools, toolDefinition)
	}
	return json.Marshal(out)
}

// openAIImagePart is an Anthropic base64 image source as an OpenAI image part
// with a data URL. A reference the client did not resolve has none.
func openAIImagePart(source *anthropicImageSource) (openAIPart, error) {
	if source == nil || source.Type != "base64" {
		kind := ""
		if source != nil {
			kind = source.Type
		}
		return openAIPart{}, fmt.Errorf("an image block with source %q has no translation, only base64 images do", kind)
	}
	part := openAIPart{Type: "image_url"}
	part.ImageURL = &struct {
		URL string `json:"url"`
	}{URL: "data:" + source.MediaType + ";base64," + source.Base64Text}
	return part, nil
}

// openAIStopReasons maps an OpenAI finish reason to an Anthropic stop
// reason.
var openAIStopReasons = map[string]string{
	"stop":           "end_turn",
	"tool_calls":     "tool_use",
	"function_call":  "tool_use",
	"length":         "max_tokens",
	"content_filter": "refusal",
}

// AnthropicReplyFromOpenAI translates an OpenAI chat completions reply and
// its status into an Anthropic Messages reply. An error reply becomes an
// Anthropic error with the same status.
func AnthropicReplyFromOpenAI(status int, body []byte) (int, []byte, error) {
	var in openAIReply
	if err := json.Unmarshal(body, &in); err != nil || status != http.StatusOK || in.Error != nil || len(in.Choices) == 0 {
		errorText := string(body)
		kind := "api_error"
		if in.Error != nil {
			errorText, kind = in.Error.ErrorText, in.Error.Type
		}
		if status == http.StatusOK {
			status = http.StatusBadGateway
		}
		reply, err := json.Marshal(modelstub.ErrorReply{Type: "error", Error: modelstub.ErrorDetail{Type: kind, ErrorText: errorText}})
		return status, reply, err
	}
	choice := in.Choices[0]
	out := anthropicReply{Identifier: in.Identifier, Type: "message", Role: "assistant", Model: in.Model, StopReason: openAIStopReasons[choice.FinishReason]}
	if out.StopReason == "" {
		out.StopReason = "end_turn"
	}
	if choice.Turn.Content != nil && *choice.Turn.Content != "" {
		out.Content = append(out.Content, anthropicBlock{Type: "text", Text: *choice.Turn.Content})
	}
	for _, call := range choice.Turn.ToolCalls {
		input := json.RawMessage(call.Function.Arguments)
		if !json.Valid(input) || len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		out.Content = append(out.Content, anthropicBlock{Type: "tool_use", Identifier: call.Identifier, ToolName: call.Function.ToolName, Input: input})
	}
	if len(choice.Turn.ToolCalls) > 0 {
		out.StopReason = "tool_use"
	}
	if in.Usage != nil {
		out.Usage = &anthropicUsage{InputTokens: in.Usage.PromptTokens, OutputTokens: in.Usage.CompletionTokens}
	}
	reply, err := json.Marshal(out)
	return status, reply, err
}

// AnthropicRequestFromOpenAI translates an OpenAI chat completions request
// back into an Anthropic Messages request, for the stub in the OpenAI
// format. Tool messages that follow one another become one user message of
// tool_result blocks.
func AnthropicRequestFromOpenAI(body []byte) ([]byte, error) {
	var in openAIRequest
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	out := anthropicRequest{Model: in.Model, MaxTokens: in.MaxTokens}
	var results []anthropicBlock
	flush := func() {
		if len(results) > 0 {
			content, _ := json.Marshal(results)
			out.Messages = append(out.Messages, anthropicTurn{Role: "user", Content: content})
			results = nil
		}
	}
	for _, m := range in.Messages {
		text := ""
		if m.Content != nil {
			text = *m.Content
		}
		if len(m.Parts) > 0 {
			flush()
			blocks, err := anthropicBlocksFromParts(m.Parts)
			if err != nil {
				return nil, err
			}
			content, _ := json.Marshal(blocks)
			out.Messages = append(out.Messages, anthropicTurn{Role: m.Role, Content: content})
			continue
		}
		if m.Role == "tool" {
			content, _ := json.Marshal(text)
			results = append(results, anthropicBlock{Type: "tool_result", ToolUseIdentifier: m.ToolCallIdentifier, Content: content})
			continue
		}
		flush()
		if m.Role == "system" {
			out.System = anthropicSystemText(text)
			continue
		}
		if len(m.ToolCalls) == 0 {
			content, _ := json.Marshal(text)
			out.Messages = append(out.Messages, anthropicTurn{Role: m.Role, Content: content})
			continue
		}
		var blocks []anthropicBlock
		if text != "" {
			blocks = append(blocks, anthropicBlock{Type: "text", Text: text})
		}
		for _, call := range m.ToolCalls {
			blocks = append(blocks, anthropicBlock{Type: "tool_use", Identifier: call.Identifier, ToolName: call.Function.ToolName, Input: json.RawMessage(call.Function.Arguments)})
		}
		content, _ := json.Marshal(blocks)
		out.Messages = append(out.Messages, anthropicTurn{Role: m.Role, Content: content})
	}
	flush()
	for _, t := range in.Tools {
		out.Tools = append(out.Tools, anthropicTool{ToolName: t.Function.ToolName, Description: t.Function.Description, InputSchema: t.Function.Parameters})
	}
	return json.Marshal(out)
}

// anthropicBlocksFromParts turns the text and data URL image parts of an
// OpenAI message into Anthropic blocks.
func anthropicBlocksFromParts(parts []openAIPart) ([]anthropicBlock, error) {
	var blocks []anthropicBlock
	for _, part := range parts {
		switch {
		case part.Type == "text":
			blocks = append(blocks, anthropicBlock{Type: "text", Text: part.Text})
		case part.Type == "image_url" && part.ImageURL != nil:
			mediaType, base64Text, found := strings.Cut(strings.TrimPrefix(part.ImageURL.URL, "data:"), ";base64,")
			if !found || !strings.HasPrefix(part.ImageURL.URL, "data:") {
				return nil, errors.New("an image part that is not a base64 data URL has no translation")
			}
			blocks = append(blocks, anthropicBlock{Type: "image", Source: &anthropicImageSource{Type: "base64", MediaType: mediaType, Base64Text: base64Text}})
		default:
			return nil, fmt.Errorf("a content part of type %q has no translation", part.Type)
		}
	}
	return blocks, nil
}

// AnthropicReplyToOpenAIConvert translates an Anthropic reply and its status
// into an OpenAI chat completions reply, for the stub in the OpenAI format.
func AnthropicReplyToOpenAIConvert(status int, body []byte) (int, []byte, error) {
	if status != http.StatusOK {
		var e modelstub.ErrorReply
		json.Unmarshal(body, &e)
		reply, err := json.Marshal(map[string]any{"error": map[string]string{"message": e.Error.ErrorText, "type": e.Error.Type}})
		return status, reply, err
	}
	var in anthropicReply
	if err := json.Unmarshal(body, &in); err != nil {
		return 0, nil, err
	}
	turn := openAITurn{Role: "assistant"}
	var text bytes.Buffer
	for _, b := range in.Content {
		switch b.Type {
		case "text":
			text.WriteString(b.Text)
		case "tool_use":
			call := openAIToolCall{Identifier: b.Identifier, Type: "function"}
			call.Function.ToolName = b.ToolName
			call.Function.Arguments = string(b.Input)
			turn.ToolCalls = append(turn.ToolCalls, call)
		}
	}
	turn.Content = stringPointer(text.String())
	finish := "stop"
	if in.StopReason == "tool_use" {
		finish = "tool_calls"
	}
	out := map[string]any{
		"id": "chatcmpl-" + in.Identifier, "object": "chat.completion", "model": in.Model,
		"choices": []map[string]any{{"index": 0, "message": turn, "finish_reason": finish}},
	}
	if in.Usage != nil {
		out["usage"] = map[string]int{"prompt_tokens": in.Usage.InputTokens, "completion_tokens": in.Usage.OutputTokens}
	}
	reply, err := json.Marshal(out)
	return status, reply, err
}

// StubReplyInFormat answers a request in the format of a provider: an
// OpenAI request is translated to the Anthropic request the stub reads, and
// the stub's reply back to an OpenAI reply.
func StubReplyInFormat(format string, body []byte) (int, []byte, error) {
	if !ProviderOpenAIFormat(format) {
		return modelstub.ReplyFor(body)
	}
	request, err := AnthropicRequestFromOpenAI(body)
	if err != nil {
		return 0, nil, err
	}
	status, reply, err := modelstub.ReplyFor(request)
	if err != nil {
		return 0, nil, err
	}
	return AnthropicReplyToOpenAIConvert(status, reply)
}

// ProviderOpenAIFormat reports whether provider speaks OpenAI chat
// completions.
func ProviderOpenAIFormat(provider string) bool {
	return provider == ProviderOpenAI || provider == ProviderOpenRouter
}

// ReasoningJSON is the OpenRouter reasoning request field of a -reasoning
// setting, or nil for default. off is effort none, which turns reasoning
// off, and low is effort low
// (https://openrouter.ai/docs/use-cases/reasoning-tokens).
func ReasoningJSON(setting string) (json.RawMessage, error) {
	switch setting {
	case "", "default":
		return nil, nil
	case "off":
		return json.RawMessage(`{"effort":"none"}`), nil
	case "low":
		return json.RawMessage(`{"effort":"low"}`), nil
	}
	return nil, fmt.Errorf("unknown reasoning %q, want off, low or default", setting)
}

// RequestLimitsSet returns the request with its max_tokens and reasoning
// fields replaced when set, keeping the other fields as they are.
func RequestLimitsSet(body []byte, maxTokens int, reasoning json.RawMessage) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	if maxTokens > 0 {
		fields["max_tokens"], _ = json.Marshal(maxTokens)
	}
	if reasoning != nil {
		fields["reasoning"] = reasoning
	}
	return json.Marshal(fields)
}
