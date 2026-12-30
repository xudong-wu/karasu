package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"karasu/internal/private"
)

type callFunc func(*http.Request) (*http.Response, error)

func (fn callFunc) Do(req *http.Request) (*http.Response, error) { return fn(req) }

func TestWireProtocols(t *testing.T) {
	catalog, err := LoadCatalog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	messages := []Message{{"system", "instructions"}, {"user", "この文は？"}, {"assistant", "reply"}, {"user", "why?"}}
	for _, tc := range []struct{ provider, path, header, field, reply string }{
		{"chat", "/v1/chat/completions", "Authorization", "messages", `: keep-alive
data: {"choices":[{"delta":{"reasoning_content":"not visible"}}]}
data: {"choices":[{"delta":{"content":"分"}}]}
data: {"choices":[{"delta":{"content":"析"},"finish_reason":"stop"}]}
data: [DONE]`},
		{"ollama", "/api/chat", "Authorization", "messages", `{"message":{"content":"分析","thinking":"not visible"}}
{"done":true,"done_reason":"stop"}`},
		{"responses", "/v1/responses", "Authorization", "input", `event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"分析"}

data: {"type":"response.completed"}`},
		{"anthropic", "/v1/messages", "x-api-key", "messages", `data: {"type":"content_block_delta","delta":{"type":"thinking_delta","text":"not visible"}}
data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"分析"}}
data: {"type":"message_stop"}`},
		{"gemini", "/v1beta/models/test:streamGenerateContent?alt=sse", "x-goog-api-key", "contents", `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"not visible"},{"text":"分析"}]},"finishReason":"STOP"}]}`},
		{"deepseek", "/chat/completions", "Authorization", "messages", `data: {"choices":[{"delta":{"content":"分析"},"finish_reason":"stop"}]}
data: {"choices":[],"usage":{"prompt_tokens":91,"completion_tokens":12,"ignored":12}}
data: [DONE]`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			spec := catalog[tc.provider]
			model := "test"
			if spec.DefaultModel != "" {
				model = spec.DefaultModel
			}
			key := private.Token(30)
			ep := Endpoint{Profile: Profile{Base: spec.Base, Provider: tc.provider, Model: model, Effort: "none"}, spec: spec, key: key}
			var visible strings.Builder
			fixture := callFunc(func(r *http.Request) (*http.Response, error) {
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(b), key) || strings.Contains(r.URL.String(), key) || !strings.HasSuffix(r.Header.Get(tc.header), key) || r.URL.RequestURI() != tc.path || r.Method != "POST" {
					t.Fatal("unsafe request or wrong endpoint")
				}
				var body Object
				if json.Unmarshal(b, &body) != nil || body[tc.field] == nil || !strings.Contains(string(b), "why?") || !strings.Contains(string(b), "instructions") {
					t.Fatal("missing context")
				}
				if tc.provider == "responses" && body["store"] != false {
					t.Error("Responses storage enabled")
				}
				if tc.provider == "deepseek" && !strings.Contains(string(b), `"type":"disabled"`) {
					t.Error("effort missing")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
			})
			usage, err := ep.Stream(t.Context(), fixture, messages, func(s string) error { visible.WriteString(s); return nil })
			if err != nil || visible.String() != "分析" {
				t.Error("bad stream", err)
			}
			if tc.provider == "deepseek" && (len(usage) != 2 || usage["prompt_tokens"] != 91) {
				t.Error(usage)
			}
		})
	}
}

func TestRejectIncompleteAndHiddenResponses(t *testing.T) {
	cases := []struct {
		format, body string
		single       bool
	}{
		{"chat", `data: {"choices":[{"delta":{"content":"partial"}}]}`, false},
		{"chat", `{"choices":[{"message":{"content":"partial"},"finish_reason":"length"}]}`, true},
		{"chat", `{"choices":[{"delta":{"reasoning_content":"hidden"},"finish_reason":"stop"}]}`, false},
		{"messages", `{"stop_reason":"max_tokens","content":[{"type":"text","text":"partial"}]}`, true},
		{"responses", `{"status":"incomplete","output":[{"content":[{"type":"output_text","text":"partial"}]}]}`, true},
		{"ollama", `{"message":{"content":"partial"},"done_reason":"length","done":true}`, false},
		{"generate", `{"candidates":[{"finishReason":"SAFETY","content":{"parts":[{"text":"no"}]}}]}`, true},
		{"chat", `data: {"error":"hidden"}`, false},
		{"chat", "data: [DONE]", false},
		{"chat", strings.Repeat("x", 300<<10), false},
		{"chat", `{"choices":[{"message":{"content":"` + strings.Repeat("あ", 6001) + `"}}]}`, true},
	}
	for _, tc := range cases {
		_, err := readStream(strings.NewReader(tc.body), tc.single, formats[tc.format], 0, func(s string) error {
			if strings.Contains(s, "hidden") {
				t.Error("private reasoning in output")
			}
			return nil
		})
		if err == nil || strings.Contains(private.Message(err), "hidden") {
			t.Error(tc.format, "expected safe stream failure")
		}
	}
	const body = `{"choices":[{"message":{"content":"正文"}}]}`
	_, err := readStream(strings.NewReader(body), true, formats["chat"], 0, func(string) error { return context.Canceled })
	if !errors.Is(err, context.Canceled) {
		t.Error("did not propagate cancellation")
	}
}

func TestErrorsNeverEchoCredentials(t *testing.T) {
	key := private.Token(30)
	ep := Endpoint{Profile: Profile{Base: "https://fixture.invalid", Model: "ja"}, spec: Provider{Format: "chat", Suffix: "/v1", Auth: "bearer"}, key: key}
	fixture := callFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(key))}, nil
	})
	_, err := ep.Stream(t.Context(), fixture, []Message{{"system", "role"}, {"user", "request"}}, func(string) error { t.Error("received text"); return nil })
	if err == nil || strings.Contains(private.Message(err), key) || !strings.Contains(private.Message(err), "401") {
		t.Error("invalid error handling")
	}
}

func TestSSEEmptyDataAndMultiLineEvents(t *testing.T) {
	sse := "data:\n\ndata: {\ndata: \"choices\": [{\"delta\": {\"content\": \"分\"}, \"finish_reason\": \"stop\"}]\ndata: }\n\ndata: [DONE]\n"
	var out strings.Builder
	if _, err := readStream(strings.NewReader(sse), false, formats["chat"], 0, func(s string) error { out.WriteString(s); return nil }); err != nil || out.String() != "分" {
		t.Fatalf("multiline SSE failed: %q %v", out.String(), err)
	}
}
