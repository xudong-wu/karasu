package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"karasu/internal/private"
	"karasu/internal/transport"
)

type Endpoint struct {
	Profile
	spec Provider
	key  string
}
type Usage map[string]int
type Sink func(text string) error

// StreamOptions lets callers such as full-transcript proofreading request a
// larger output budget than the short-answer tutor defaults.
type StreamOptions struct {
	MaxTokens int
	MaxRunes  int
}

func (ep Endpoint) request(ctx context.Context, ms []Message, opts StreamOptions) (*http.Request, error) {
	if len(ms) < 2 || ms[0].Role != "system" {
		return nil, formatError
	}
	p := ep.spec
	urlModel := strings.Contains(p.Suffix, "{model}")
	path := strings.ReplaceAll(p.Suffix, "{model}", url.PathEscape(ep.Model))
	data := Object{}
	maps.Copy(data, p.Params)
	if strings.HasPrefix(ep.Base, "ssh://") || strings.HasPrefix(ep.Base, "http://") {
		maps.Copy(data, p.Local)
	}
	maps.Copy(data, p.Efforts[ep.Effort].Params)
	if opts.MaxTokens > 0 {
		switch p.Format {
		case "chat", "messages":
			data["max_tokens"] = opts.MaxTokens
		case "responses":
			data["max_output_tokens"] = opts.MaxTokens
		case "ollama":
			nested := Object{}
			if cur, ok := data["options"].(map[string]any); ok {
				maps.Copy(nested, cur)
			}
			nested["num_predict"] = opts.MaxTokens
			data["options"] = nested
		case "generate":
			nested := Object{}
			if cur, ok := data["generationConfig"].(map[string]any); ok {
				maps.Copy(nested, cur)
			}
			nested["maxOutputTokens"] = opts.MaxTokens
			data["generationConfig"] = nested
		}
	}
	if !urlModel {
		data["model"] = ep.Model
	}
	maps.Copy(data, formats[p.Format].encode(ms))
	body, err := json.Marshal(data)
	if err != nil {
		return nil, formatError
	}
	r, err := http.NewRequestWithContext(ctx, "POST", ep.Base+path, bytes.NewReader(body))
	if err != nil {
		return nil, formatError
	}
	for k, v := range p.Headers {
		r.Header.Set(k, v)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream, application/x-ndjson, application/json")
	if ep.key != "" {
		switch p.Auth {
		case "bearer":
			r.Header.Set("Authorization", "Bearer "+ep.key)
		case "x-api-key", "x-goog-api-key":
			r.Header.Set(p.Auth, ep.key)
		}
	}
	return r, nil
}

func statusError(code int) error {
	var msg string
	switch code {
	case 400:
		msg = "模型拒绝了请求，请检查模型 ID 和选段长度。"
	case 401:
		msg = "密钥未通过验证。"
	case 402:
		msg = "账户余额不足。"
	case 403:
		msg = "此密钥没有调用权限。"
	case 404:
		msg = "找不到模型或接口。"
	case 429:
		msg = "请求频繁或额度不足，请稍后重试。"
	case 503:
		msg = "模型正在加载或暂时离线。"
	default:
		msg = "模型服务暂时不可用。"
	}
	return private.Problem(fmt.Sprintf("%s (HTTP %d)", msg, code))
}

const maxResponse = 4 << 20

func (ep Endpoint) Stream(ctx context.Context, client transport.Doer, ms []Message, emit Sink) (Usage, error) {
	return ep.StreamWithOptions(ctx, client, ms, StreamOptions{}, emit)
}

func (ep Endpoint) StreamWithOptions(ctx context.Context, client transport.Doer, ms []Message, opts StreamOptions, emit Sink) (Usage, error) {
	timeout := 150 * time.Second
	if ep.Effort != "" && ep.Effort != "none" {
		timeout = 240 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := ep.request(ctx, ms, opts)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, private.Problem("模型响应超时，请稍后重试。")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, private.Problem("无法连接模型。请确认地址、网络和服务状态。")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, statusError(res.StatusCode)
	}
	single := strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "application/json") && ep.spec.Format != "ollama"
	usage, err := readStream(res.Body, single, formats[ep.spec.Format], opts.MaxRunes, emit)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, private.Problem("模型响应超时，请稍后重试。")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return usage, err
}

func collectUsage(usage Usage, f frame) {
	set := func(key string, v *int) {
		if v != nil && *v >= 0 {
			usage[key] = *v
		}
	}
	apply := func(u *usageFields) {
		if u == nil {
			return
		}
		set("prompt_tokens", u.PromptTokens)
		set("completion_tokens", u.CompletionTokens)
		set("prompt_cache_hit_tokens", u.PromptCacheHitTokens)
		set("prompt_cache_miss_tokens", u.PromptCacheMiss)
		set("input_tokens", u.InputTokens)
		set("output_tokens", u.OutputTokens)
	}
	apply(f.Usage)
	if f.Response != nil {
		apply(f.Response.Usage)
	}
	apply(f.Message.Usage)
	if m := f.UsageMeta; m != nil {
		set("promptTokenCount", m.PromptTokenCount)
		set("candidatesTokenCount", m.CandidatesTokenCount)
	}
	if f.PromptEval > 0 {
		usage["prompt_tokens"] = f.PromptEval
	}
	if f.EvalCount > 0 {
		usage["completion_tokens"] = f.EvalCount
	}
}

var (
	doneBytes   = []byte("[DONE]")
	dataPrefix  = []byte("data:")
	idPrefix    = []byte("id:")
	retryPrefix = []byte("retry:")
	eventPrefix = []byte("event:")
)

func readStream(body io.Reader, single bool, wire protocol, maxRunes int, emit Sink) (Usage, error) {
	if maxRunes <= 0 {
		maxRunes = 6000
	}
	r := &io.LimitedReader{R: body, N: maxResponse + 1}
	usage := Usage{}
	visible, done := false, false
	size := 0
	processFrame := func(f frame) error {
		if (len(f.Error) > 0 && string(f.Error) != "null") || f.Type == "error" || f.Type == "response.failed" {
			return private.Problem("模型服务返回错误，请检查配置。")
		}
		collectUsage(usage, f)
		s, last, err := wire.decode(f)
		if err != nil {
			return err
		}
		if s != "" {
			size += utf8.RuneCountInString(s)
			if size > maxRunes {
				return private.Problem("回复过长，请缩短问题。")
			}
			visible = visible || strings.TrimSpace(s) != ""
			if err = emit(s); err != nil {
				return err
			}
		}
		done = done || last
		return nil
	}
	handle := func(raw []byte) error {
		var f frame
		if json.Unmarshal(raw, &f) != nil {
			return formatError
		}
		return processFrame(f)
	}
	if single {
		b, err := io.ReadAll(r)
		if err != nil || r.N <= 0 {
			return nil, formatError
		}
		if err = handle(b); err != nil {
			return nil, err
		}
		done = true
	} else {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 4096), 256<<10)
		var pending bytes.Buffer
		depth, inStr, escaped, seenBrace := 0, false, false, false
		resetPending := func() {
			pending.Reset()
			depth, inStr, escaped, seenBrace = 0, false, false, false
		}
		scanBraces := func(b []byte) {
			for _, c := range b {
				if inStr {
					if escaped {
						escaped = false
						continue
					}
					if c == '\\' {
						escaped = true
						continue
					}
					if c == '"' {
						inStr = false
					}
					continue
				}
				switch c {
				case '"':
					inStr = true
				case '{':
					depth++
					seenBrace = true
				case '}':
					if depth > 0 {
						depth--
					}
				}
			}
		}
		flushPending := func() error {
			if pending.Len() == 0 {
				return nil
			}
			payload := bytes.TrimSpace(pending.Bytes())
			resetPending()
			if len(payload) == 0 {
				return nil
			}
			if bytes.Equal(payload, doneBytes) {
				done = true
				return nil
			}
			return handle(payload)
		}
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				if err := flushPending(); err != nil {
					return nil, err
				}
				continue
			}
			if line[0] == ':' || bytes.HasPrefix(line, idPrefix) || bytes.HasPrefix(line, retryPrefix) || bytes.HasPrefix(line, eventPrefix) {
				continue
			}
			if bytes.HasPrefix(line, dataPrefix) {
				line = bytes.TrimSpace(line[len(dataPrefix):])
				if len(line) == 0 {
					continue
				}
			}
			if pending.Len() == 0 {
				if bytes.Equal(line, doneBytes) {
					done = true
					break
				}
				if line[0] == '{' && line[len(line)-1] == '}' {
					var f frame
					if json.Unmarshal(line, &f) == nil {
						if err := processFrame(f); err != nil {
							return nil, err
						}
						continue
					}
				}
			}
			if pending.Len() > 0 {
				pending.WriteByte('\n')
			}
			pending.Write(line)
			if pending.Len() > 256<<10 {
				return nil, private.Problem("回复中断或过长。")
			}
			scanBraces(line)
			if seenBrace && depth == 0 && !inStr {
				var f frame
				if json.Unmarshal(pending.Bytes(), &f) == nil {
					resetPending()
					if err := processFrame(f); err != nil {
						return nil, err
					}
				}
			}
		}
		if scanner.Err() != nil || r.N <= 0 {
			return nil, private.Problem("回复中断或过长。")
		}
		if err := flushPending(); err != nil {
			return nil, err
		}
	}
	if !visible {
		return nil, private.Problem("模型未返回正文，请检查模型 ID 和设置。")
	}
	if !done {
		return nil, private.Problem("连接中断，回复未完成。请重试。")
	}
	return usage, nil
}
