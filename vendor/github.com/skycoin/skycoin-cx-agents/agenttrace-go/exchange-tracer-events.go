package agenttrace

import (
	"encoding/json"
	"strings"
	"sync"
)

// Exchange is one model request and its reply as the host saw them.
type Exchange struct {
	URL       string
	Request   []byte
	Status    int
	Reply     []byte
	StartNano int64
	EndNano   int64
	// Images are the images the request carried, from the net-image
	// records of a tape or the client that attached them.
	Images []Image
}

// ExchangeTracer turns the model exchanges of one run, in order, into llm
// and tool events. A tool event is complete when the next request carries
// its tool_result, so ExchangeEvents returns the tools of the previous
// reply before the llm event of this one. It is safe for concurrent use.
type ExchangeTracer struct {
	mutex   sync.Mutex
	source  string
	pending []Event
}

// ExchangeTracerMake returns a tracer whose events name source.
func ExchangeTracerMake(source string) *ExchangeTracer {
	return &ExchangeTracer{source: source}
}

// ExchangeEvents returns the events of exchange: the tool events the
// request answers and the llm event.
func (tracer *ExchangeTracer) ExchangeEvents(exchange Exchange) []Event {
	tracer.mutex.Lock()
	defer tracer.mutex.Unlock()
	var events []Event
	results := requestToolResults(exchange.Request)
	for _, event := range tracer.pending {
		if toolRunResult, found := results[event.ToolCallIdentifier]; found {
			event.ToolResult, event.ToolFailed = toolRunResult.text, toolRunResult.failed
		}
		if exchange.StartNano > event.StartNano && event.StartNano > 0 {
			event.DurationNano = exchange.StartNano - event.StartNano
		}
		events = append(events, event)
	}
	tracer.pending = nil

	redactedRequest, redacted := ImagesRedact(exchange.Request)
	llm := Event{Kind: KindLLM, Source: tracer.source, StartNano: exchange.StartNano, URL: exchange.URL, Status: exchange.Status, Request: string(exchange.Request), Reply: string(exchange.Reply)}
	llm.Request = string(redactedRequest)
	llm.Images = imagesJoin(exchange.Images, redacted)
	if exchange.EndNano > exchange.StartNano {
		llm.DurationNano = exchange.EndNano - exchange.StartNano
	}
	var request struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(exchange.Request, &request) == nil {
		llm.Model = request.Model
	}
	var reply struct {
		Model   string `json:"model"`
		Content []struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(exchange.Reply, &reply) == nil {
		if llm.Model == "" {
			llm.Model = reply.Model
		}
		llm.TokensIn, llm.TokensOut = reply.Usage.InputTokens, reply.Usage.OutputTokens
		for _, block := range reply.Content {
			if block.Type != "tool_use" {
				continue
			}
			tracer.pending = append(tracer.pending, Event{Kind: KindTool, Source: tracer.source, StartNano: exchange.EndNano, ToolName: block.Name, ToolCallIdentifier: block.ID, ToolInput: block.Input})
		}
	}
	return append(events, llm)
}

// ExchangeFinish returns the tool events of the last reply, whose results
// no request carried, as when a run stops after a tool call.
func (tracer *ExchangeTracer) ExchangeFinish() []Event {
	tracer.mutex.Lock()
	defer tracer.mutex.Unlock()
	events := tracer.pending
	tracer.pending = nil
	return events
}

type toolResult struct {
	text   string
	failed bool
}

// requestToolResults returns the tool_result blocks of the last message of
// an Anthropic Messages request, by tool_use_id.
func requestToolResults(body []byte) map[string]toolResult {
	var request struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	results := map[string]toolResult{}
	if json.Unmarshal(body, &request) != nil || len(request.Messages) == 0 {
		return results
	}
	var blocks []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		Failed    bool            `json:"is_error"`
	}
	if json.Unmarshal(request.Messages[len(request.Messages)-1].Content, &blocks) != nil {
		return results
	}
	for _, block := range blocks {
		if block.Type == "tool_result" {
			results[block.ToolUseID] = toolResult{text: contentText(block.Content), failed: block.Failed}
		}
	}
	return results
}

// contentText is the text of a tool_result content, a string or a list of
// text blocks.
func contentText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return string(content)
	}
	var builder strings.Builder
	for _, block := range blocks {
		builder.WriteString(block.Text)
	}
	return builder.String()
}
