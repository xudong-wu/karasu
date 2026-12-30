package ai

import (
	"encoding/json"
	"strings"

	"karasu/internal/private"
)

// Stream events are decoded by wire format, not by the provider's name.
// Register a new pair only for a genuinely different API contract.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type protocol struct {
	encode func([]Message) Object
	decode func(frame) (string, bool, error)
}

var formats = map[string]protocol{
	"chat":      {messages, chatDelta},
	"ollama":    {messages, ollamaDelta},
	"responses": {responseInput, responseDelta},
	"messages":  {messageInput, messageDelta},
	"generate":  {generateInput, generateDelta},
}

func messages(ms []Message) Object { return Object{"messages": ms, "stream": true} }
func responseInput(ms []Message) Object {
	return Object{"instructions": ms[0].Content, "input": ms[1:], "stream": true}
}
func messageInput(ms []Message) Object {
	return Object{"system": ms[0].Content, "messages": ms[1:], "stream": true}
}
func generateInput(ms []Message) Object {
	var content []Object
	for _, m := range ms[1:] {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		content = append(content, Object{"role": role, "parts": []Object{{"text": m.Content}}})
	}
	return Object{"systemInstruction": Object{"parts": []Object{{"text": ms[0].Content}}}, "contents": content}
}

type block struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Thought bool   `json:"thought"`
}
type message struct {
	Content json.RawMessage `json:"content"`
	Usage   *usageFields    `json:"usage"`
}
type usageFields struct {
	PromptTokens         *int `json:"prompt_tokens"`
	CompletionTokens     *int `json:"completion_tokens"`
	PromptCacheHitTokens *int `json:"prompt_cache_hit_tokens"`
	PromptCacheMiss      *int `json:"prompt_cache_miss_tokens"`
	InputTokens          *int `json:"input_tokens"`
	OutputTokens         *int `json:"output_tokens"`
}
type usageMetaFields struct {
	PromptTokenCount     *int `json:"promptTokenCount"`
	CandidatesTokenCount *int `json:"candidatesTokenCount"`
}
type frame struct {
	Type       string           `json:"type"`
	Status     string           `json:"status"`
	Stop       string           `json:"stop_reason"`
	Error      json.RawMessage  `json:"error"`
	Usage      *usageFields     `json:"usage"`
	UsageMeta  *usageMetaFields `json:"usageMetadata"`
	Response   *struct {
		Usage *usageFields `json:"usage"`
	} `json:"response"`
	PromptEval int `json:"prompt_eval_count"`
	EvalCount  int `json:"eval_count"`
	Choices    []struct {
		Finish  string  `json:"finish_reason"`
		Delta   message `json:"delta"`
		Message message `json:"message"`
	} `json:"choices"`
	Message    message         `json:"message"`
	Done       bool            `json:"done"`
	Reason     string          `json:"done_reason"`
	Delta      json.RawMessage `json:"delta"`
	Content    []block         `json:"content"`
	Candidates []struct {
		Finish  string `json:"finishReason"`
		Content struct {
			Parts []block `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Output []struct {
		Content []block `json:"content"`
	} `json:"output"`
}

func visibleText(content []block, kind string) string {
	var out strings.Builder
	for _, p := range content {
		if !p.Thought && p.Type == kind {
			out.WriteString(p.Text)
		}
	}
	return out.String()
}

const (
	formatError = private.Problem("回复格式与所选接口不符。")
	clipped     = private.Problem("模型没有完成回复，请尝试更短的选段或问题。")
)

func rawText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value, nil
	}
	var parts []block
	if json.Unmarshal(raw, &parts) != nil {
		return "", formatError
	}
	return visibleText(parts, "text"), nil
}

func chatDelta(f frame) (string, bool, error) {
	if len(f.Choices) == 0 {
		return "", false, nil
	}
	c := f.Choices[0]
	if c.Finish != "" && c.Finish != "stop" {
		return "", false, clipped
	}
	raw := c.Delta.Content
	if len(raw) == 0 {
		raw = c.Message.Content
	}
	out, err := rawText(raw)
	return out, c.Finish == "stop", err
}
func ollamaDelta(f frame) (string, bool, error) {
	if f.Reason != "" && f.Reason != "stop" {
		return "", false, clipped
	}
	text, err := rawText(f.Message.Content)
	return text, f.Done, err
}
func responseDelta(f frame) (string, bool, error) {
	if f.Status == "incomplete" || f.Status == "failed" {
		return "", false, clipped
	}
	switch f.Type {
	case "response.incomplete":
		return "", false, clipped
	case "response.output_text.delta":
		text, err := rawText(f.Delta)
		return text, false, err
	case "response.completed":
		return "", true, nil
	}
	var text strings.Builder
	for _, out := range f.Output {
		text.WriteString(visibleText(out.Content, "output_text"))
	}
	return text.String(), len(f.Output) > 0, nil
}
func messageDelta(f frame) (string, bool, error) {
	if f.Stop == "max_tokens" || f.Stop == "refusal" {
		return "", false, clipped
	}
	if len(f.Content) > 0 {
		return visibleText(f.Content, "text"), true, nil
	}
	var d struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Stop string `json:"stop_reason"`
	}
	if len(f.Delta) > 0 && json.Unmarshal(f.Delta, &d) != nil {
		return "", false, formatError
	}
	if d.Stop == "max_tokens" || d.Stop == "refusal" {
		return "", false, clipped
	}
	if d.Type == "text_delta" {
		return d.Text, false, nil
	}
	return "", f.Type == "message_stop", nil
}
func generateDelta(f frame) (string, bool, error) {
	if len(f.Candidates) == 0 {
		return "", false, nil
	}
	part := f.Candidates[0]
	if part.Finish != "" && part.Finish != "STOP" {
		return "", false, clipped
	}
	return visibleText(part.Content.Parts, ""), part.Finish == "STOP", nil
}
