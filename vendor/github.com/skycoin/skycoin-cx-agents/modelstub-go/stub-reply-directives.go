// Package modelstub is a deterministic stand in for a model that speaks the
// Anthropic Messages API. Its reply depends only on the request bytes, so a
// recording made against it is repeatable. backendstore stub serves it, and
// a page can answer an agent with it when it has no key.
package modelstub

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// RequestHash is the hex SHA-256 of a request's bytes, the tag of the stub's
// replies.
func RequestHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Usage is the token count of a reply.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// ContentBlock is a text or tool_use block of a reply.
type ContentBlock struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	Identifier string          `json:"id,omitempty"`
	ToolName   string          `json:"name,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
}

// Reply is a reply of the stub.
type Reply struct {
	Identifier string         `json:"id"`
	Type       string         `json:"type"`
	Role       string         `json:"role"`
	Model      string         `json:"model"`
	Content    []ContentBlock `json:"content"`
	StopReason string         `json:"stop_reason"`
	Usage      *Usage         `json:"usage,omitempty"`
}

type request struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// RequestAttemptReply is the answer of the stub to one attempt of a request.
type RequestAttemptReply struct {
	Status int
	Body   []byte
	// RetryAfterText is the Retry-After header, empty for none.
	RetryAfterText string
	// ConnectionDropped closes the connection in place of an answer.
	ConnectionDropped bool
}

// ReplyFor builds the stub reply to the first attempt of an Anthropic Messages
// request body and its HTTP status.
func ReplyFor(body []byte) (int, []byte, error) {
	reply, err := ReplyForAttempt(body, 1)
	return reply.Status, reply.Body, err
}

// ReplyForAttempt is the answer to attempt attemptIndex of a request, from 1.
func ReplyForAttempt(body []byte, attemptIndex int) (RequestAttemptReply, error) {
	directives, err := requestDirectives(body)
	if err != nil {
		return RequestAttemptReply{}, err
	}
	directives = attemptDirectives(directives, attemptIndex)
	if connectionDropDirective(directives) {
		return RequestAttemptReply{ConnectionDropped: true}, nil
	}
	status, reply, err := replyBuild(body, attemptIndex)
	return RequestAttemptReply{Status: status, Body: reply, RetryAfterText: retryAfterDirective(directives)}, err
}

// requestDirectives are the directives of the step body asks for.
func requestDirectives(body []byte) (string, error) {
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		return "", err
	}
	if len(req.Messages) == 0 {
		return "", errors.New("no messages")
	}
	last := req.Messages[len(req.Messages)-1]
	if text, found := userText(last.Content); found {
		directives, _, _ := strings.Cut(text, stepSeparator)
		return directives, nil
	}
	results, err := toolResults(last.Content)
	if err != nil {
		return "", err
	}
	return nextStep(req.Messages, results), nil
}

// replyBuild builds the reply to attempt attemptIndex of a request.
func replyBuild(body []byte, attemptIndex int) (int, []byte, error) {
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		return 0, nil, err
	}
	if len(req.Messages) == 0 {
		return 0, nil, errors.New("no messages")
	}
	tag := RequestHash(body)[:12]
	reply := Reply{Identifier: "msg_stub_" + tag, Type: "message", Role: "assistant", Model: req.Model, StopReason: "end_turn"}
	last := req.Messages[len(req.Messages)-1]

	text, found := userText(last.Content)
	if !found {
		results, err := toolResults(last.Content)
		if err != nil {
			return 0, nil, err
		}
		directives := attemptDirectives(nextStep(req.Messages, results), attemptIndex)
		if status, found := statusDirective(directives); found {
			return statusErrorReplyMarshal(status, tag)
		}
		if status, raw, found := rawDirective(directives); found {
			return status, raw, nil
		}
		if calls := toolDirectives(directives, tag); len(calls) > 0 {
			reply.StopReason = "tool_use"
			reply.Content = append([]ContentBlock{{Type: "text", Text: "Next step."}}, calls...)
			return replyMarshal(body, reply)
		}
		if say, found := sayDirective(directives); found {
			reply.Content = []ContentBlock{{Type: "text", Text: say}}
			return replyMarshal(body, reply)
		}
		reply.Content = []ContentBlock{{Type: "text", Text: fmt.Sprintf(
			"Stub %s: the tools returned %d result(s):\n%s", tag, len(results), strings.Join(results, "\n---\n"))}}
		return replyMarshal(body, reply)
	}
	text, _, _ = strings.Cut(text, stepSeparator)
	text = attemptDirectives(text, attemptIndex)

	if status, raw, found := rawDirective(text); found {
		return status, raw, nil
	}

	if say, found := sayDirective(text); found {
		reply.Content = []ContentBlock{{Type: "text", Text: say}}
		return replyMarshal(body, reply)
	}

	if status, found := statusDirective(text); found {
		return statusErrorReplyMarshal(status, tag)
	}
	calls := toolDirectives(text, tag)
	if len(calls) > 0 {
		reply.StopReason = "tool_use"
		reply.Content = append([]ContentBlock{{Type: "text", Text: "Let me check."}}, calls...)
		return replyMarshal(body, reply)
	}

	lower := strings.ToLower(text)
	if strings.Contains(lower, "time") {
		calls = append(calls, ContentBlock{Type: "tool_use", Identifier: "toolu_" + tag + "_time", ToolName: "get_current_time", Input: json.RawMessage(`{}`)})
	}
	if i := strings.Index(text, "/spiffs/"); i >= 0 {
		path := strings.FieldsFunc(text[i:], func(r rune) bool { return r == ' ' || r == '\n' || r == '?' || r == ',' })[0]
		calls = append(calls, ContentBlock{Type: "tool_use", Identifier: "toolu_" + tag + "_read", ToolName: "read_file", Input: pathInput(path)})
	}
	if len(calls) > 0 {
		reply.StopReason = "tool_use"
		reply.Content = append([]ContentBlock{{Type: "text", Text: "Let me check."}}, calls...)
		return replyMarshal(body, reply)
	}
	reply.Content = []ContentBlock{{Type: "text", Text: fmt.Sprintf(
		"Stub %s: you said \"%s\". I see %d message(s) in this conversation.", tag, text, len(req.Messages))}}
	return replyMarshal(body, reply)
}

// stepSeparator splits the directives of a message into model steps. The
// stub answers the message with the tools of step 1, the results of those
// tools with the tools of step 2, and so on, then with its summary text.
const stepSeparator = "[[then]]"

func toolResults(content json.RawMessage) ([]string, error) {
	var blocks []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(content, &blocks); err != nil {
		return nil, err
	}
	var results []string
	for _, b := range blocks {
		if b.Type == "tool_result" {
			results = append(results, ToolResultText(b.Content))
		}
	}
	return results, nil
}

// userText is the text of a user message whose content is a string, or
// only text and image blocks, as pi and an agent with images send it. The
// images are left out. A message with tool results has none.
func userText(content json.RawMessage) (string, bool) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text, true
	}
	var blocks []ContentBlock
	if json.Unmarshal(content, &blocks) != nil || len(blocks) == 0 {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "image":
			continue
		case "text":
			parts = append(parts, b.Text)
		default:
			return "", false
		}
	}
	return strings.Join(parts, "\n"), true
}

// sayDirective finds "[[say TEXT]]" in the directives of a step. The
// stub then answers with TEXT as its final reply. TEXT runs to the last "]]".
func sayDirective(text string) (string, bool) {
	i := strings.Index(text, "[[say ")
	if i < 0 {
		return "", false
	}
	rest := text[i+len("[[say "):]
	end := strings.LastIndex(rest, "]]")
	if end < 0 {
		return "", false
	}
	return rest[:end], true
}

// nextStep returns the directives of the next step of the last user
// text message, or "" when that message has no further step. In a step,
// "{{result N}}" is replaced by result N of the previous step, escaped for
// use inside a JSON string, so a later step can depend on an earlier one.
func nextStep(messages []struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}, results []string) string {
	step := 0
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		text, found := userText(messages[i].Content)
		if !found {
			step++
			continue
		}
		steps := strings.Split(text, stepSeparator)
		if step >= len(steps) {
			return ""
		}
		directives := steps[step]
		for n := len(results); n >= 1; n-- {
			escaped, _ := json.Marshal(results[n-1])
			directives = strings.ReplaceAll(directives, fmt.Sprintf("{{result %d}}", n), string(escaped[1:len(escaped)-1]))
		}
		return directives
	}
	return ""
}

func pathInput(path string) json.RawMessage {
	input, _ := json.Marshal(map[string]string{"path": path})
	return input
}

func statusReplyMarshal(status int, reply any) (int, []byte, error) {
	encoded, err := json.Marshal(reply)
	return status, encoded, err
}

// statusErrorReplyMarshal is the error reply of a [[status N]] directive.
func statusErrorReplyMarshal(status int, tag string) (int, []byte, error) {
	return statusReplyMarshal(status, ErrorReply{Type: "error", Error: ErrorDetail{Type: "overloaded_error", ErrorText: fmt.Sprintf("Stub %s: status %d", tag, status)}})
}

// ErrorDetail is the error of an ErrorReply.
type ErrorDetail struct {
	Type      string `json:"type"`
	ErrorText string `json:"message"`
}

// ErrorReply is the Anthropic error body the stub answers a status with.
type ErrorReply struct {
	Type  string      `json:"type"`
	Error ErrorDetail `json:"error"`
}

// statusDirective finds "[[status N]]" in a message, which may name a
// Retry-After, see retryAfterDirective. The stub then
// answers with HTTP status N and an Anthropic error body.
func statusDirective(text string) (int, bool) {
	i := strings.Index(text, "[[status ")
	if i < 0 {
		return 0, false
	}
	rest := text[i+len("[[status "):]
	end := strings.Index(rest, "]]")
	if end < 0 {
		return 0, false
	}
	code, _, _ := strings.Cut(rest[:end], " ")
	status, err := strconv.Atoi(code)
	if err != nil || status < 100 || status > 599 {
		return 0, false
	}
	return status, true
}

// toolDirectives turns each "[[tool NAME JSON]]" in a message into a
// tool_use block, so a test can make the stub call any tool of any agent.
func toolDirectives(text, tag string) []ContentBlock {
	var calls []ContentBlock
	rest := text
	for {
		i := strings.Index(rest, "[[tool ")
		if i < 0 {
			return calls
		}
		rest = rest[i+len("[[tool "):]
		end := strings.Index(rest, "]]")
		if end < 0 {
			return calls
		}
		directive := rest[:end]
		rest = rest[end+2:]
		toolName, input, _ := strings.Cut(directive, " ")
		if input == "" {
			input = "{}"
		}
		var compact bytes.Buffer
		if json.Compact(&compact, []byte(input)) != nil {
			continue
		}
		calls = append(calls, ContentBlock{Type: "tool_use", Identifier: fmt.Sprintf("toolu_%s_%d", tag, len(calls)+1), ToolName: toolName, Input: json.RawMessage(compact.Bytes())})
	}
}

// rawDirective finds "[[raw N BODY]]" in the directives of a step. The
// stub then answers with HTTP status N and BODY as it is, which need not be
// valid JSON. BODY runs to the last "]]" of the step.
func rawDirective(text string) (int, []byte, bool) {
	i := strings.Index(text, "[[raw ")
	if i < 0 {
		return 0, nil, false
	}
	rest := text[i+len("[[raw "):]
	end := strings.LastIndex(rest, "]]")
	if end < 0 {
		return 0, nil, false
	}
	code, body, _ := strings.Cut(rest[:end], " ")
	status, err := strconv.Atoi(code)
	if err != nil || status < 100 || status > 599 {
		return 0, nil, false
	}
	return status, []byte(body), true
}

// HeadDirective finds the last "[[head ok DATE]]" or "[[head error]]"
// in a request body and returns what backendstore head prints for it. DATE
// must hold no quote or backslash, since it is read from the JSON text.
func HeadDirective(body []byte) (string, bool) {
	text := string(body)
	i := strings.LastIndex(text, "[[head ")
	if i < 0 {
		return "", false
	}
	rest := text[i+len("[[head "):]
	end := strings.Index(rest, "]]")
	if end < 0 {
		return "", false
	}
	outcome, date, _ := strings.Cut(rest[:end], " ")
	switch outcome {
	case "ok":
		return "ok\n" + date, true
	case "error":
		return "error\n", true
	}
	return "", false
}

// replyMarshal encodes a 200 reply of the stub with a usage field. The
// stub has no model and no tokenizer, so the counts are an estimate: input
// tokens are ceil(request body bytes / 4) and output tokens are ceil(bytes
// of the reply's content array as JSON / 4). Reports mark them estimated.
func replyMarshal(request []byte, reply Reply) (int, []byte, error) {
	content, err := json.Marshal(reply.Content)
	if err != nil {
		return 0, nil, err
	}
	reply.Usage = &Usage{InputTokens: TokenEstimate(len(request)), OutputTokens: TokenEstimate(len(content))}
	return statusReplyMarshal(http.StatusOK, reply)
}

// TokenEstimate is the token estimate of the stub, ceil(bytes / 4).
func TokenEstimate(bytes int) int {
	return (bytes + 3) / 4
}

// ToolResultText is the text of a tool_result content, a string or text
// blocks.
func ToolResultText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []ContentBlock
	json.Unmarshal(content, &blocks)
	var b bytes.Buffer
	for _, block := range blocks {
		b.WriteString(block.Text)
	}
	return b.String()
}
