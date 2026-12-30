// Package inference routes bounded audio and image requests to task-specific
// providers. Only a trusted deployment can choose a URL or give it credentials.
package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/private"
	"karasu/internal/transport"
)

const (
	MaxAudio    = 64 << 20
	MaxImage    = 16 << 20
	speechReply = 32 << 20
	imageReply  = 512 << 10
)

type Request struct {
	Operation string
	Input     []byte
	Settings  config.Recognition
	Threshold float64
}
type Progress func(float64) error

// Backends return the same timestamped segments or normalized OCR lines.
// The worker never decides a destination or receives provider error bodies.
type Backend interface {
	Infer(context.Context, Request, Progress) (json.RawMessage, error)
}

type Router struct {
	Speech, OCR Backend
	limits      config.Limits
}

func FromEnv(l config.Limits) (*Router, error) {
	speech, err := backend("SPEECH", l.Device, 1800)
	if err != nil {
		return nil, err
	}
	ocr, err := backend("OCR", l.OCRDevice, 90)
	if err != nil {
		return nil, err
	}
	return &Router{Speech: speech, OCR: ocr, limits: l}, nil
}

func backend(task, device string, timeout int) (Backend, error) {
	prefix := "KARASU_" + task + "_"
	env := func(k string) string { return os.Getenv(prefix + k) }
	invalid := private.Problem("请检查 " + prefix + "URL、MODEL、API_KEY 和服务配置。")
	if v := env("TIMEOUT_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 86400 {
			return nil, private.Problem(prefix + "TIMEOUT_SECONDS 需要 1 至 86400 的整数。")
		}
		timeout = n
	}
	tr := &http.Transport{
		Proxy: nil, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns: 16, MaxIdleConnsPerHost: 8,
		IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	}
	client := &http.Client{Transport: tr, Timeout: time.Duration(timeout) * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	raw, model, key, file, provider := env("URL"), env("MODEL"), env("API_KEY"), env("API_KEY_FILE"), env("PROVIDER")
	if device != "remote" {
		if raw != "" || key != "" || file != "" || (task == "OCR" && ((provider != "" && provider != "rapidocr") || model != "")) {
			return nil, invalid
		}
		path := "/run/karasu/" + strings.ToLower(task) + "/run/inference.sock"
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", path)
		}
		return &local{client: client}, nil
	}
	if raw == "" || model == "" || len(model) > 256 || strings.ContainsAny(model, "\r\n\x00") ||
		strings.TrimSpace(model) != model || (provider != "" && provider != "openai") {
		return nil, invalid
	}
	if file != "" {
		if key != "" || !filepath.IsAbs(file) {
			return nil, invalid
		}
		b, err := private.ReadRegular(file, 4096, false)
		if err != nil || strings.TrimSpace(string(b)) == "" {
			return nil, invalid
		}
		key = strings.TrimSpace(string(b))
	}
	if len(key) > 4096 || strings.IndexFunc(key, func(c rune) bool { return c < 33 || c > 126 }) >= 0 {
		return nil, invalid
	}
	endpoint, err := endpointURL(raw, task, env("ALLOW_HTTP") == "1")
	if err != nil {
		return nil, invalid
	}
	return &compatible{client: client, url: endpoint, model: model, key: key}, nil
}

func endpointURL(raw, task string, allowHTTP bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		strings.ContainsAny(raw, "?#\\%") || strings.Contains(u.Path, "..") {
		return "", errors.New("invalid inference URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (allowHTTP || transport.Loopback(u.Hostname()))) {
		return "", errors.New("HTTPS required")
	}
	if u.Port() != "" {
		port, e := strconv.Atoi(u.Port())
		if e != nil || port < 1 || port > 65535 {
			return "", errors.New("invalid port")
		}
	}
	suffix := "/audio/transcriptions"
	if task == "OCR" {
		suffix = "/chat/completions"
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	if !strings.HasSuffix(u.Path, suffix) {
		u.Path += suffix
	}
	return u.String(), nil
}

// Each session is owned by one video attempt. A failed endpoint cannot cause
// a storm of requests, a credential crossover or an automatic provider swap.
type Session struct {
	router   *Router
	settings config.Recognition
	count    [2]int
	failed   [2]error
}

func (r *Router) Session(settings config.Recognition) *Session {
	return &Session{router: r, settings: settings}
}
func InputLimit(op string) int64 {
	switch op {
	case "transcribe":
		return MaxAudio
	case "locate", "read", "line", "gate":
		return MaxImage
	}
	return 0
}
func (s *Session) Infer(ctx context.Context, op string, b []byte, threshold float64, progress Progress) (json.RawMessage, error) {
	if s == nil || s.router == nil {
		return nil, diagnostics.Failure{Kind: diagnostics.Worker}
	}
	r := s.router
	i, target, remote, limit, failure := 1, r.OCR, r.limits.OCRDevice == "remote", r.limits.OCRRequests, diagnostics.OCRService
	if op == "transcribe" {
		i, target, remote, limit, failure = 0, r.Speech, r.limits.Device == "remote", r.limits.SpeechRequests, diagnostics.SpeechService
	}
	if s.failed[i] != nil {
		return nil, s.failed[i]
	}
	valid := len(b) > 0 && int64(len(b)) <= InputLimit(op)
	if i == 0 {
		valid = valid && len(b) >= 44 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE" &&
			threshold >= .1 && threshold <= .9 && (s.settings.Provider == "external") == remote
	} else {
		valid = valid && bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n"))
	}
	if !valid || target == nil {
		return nil, diagnostics.Failure{Kind: failure}
	}
	if remote {
		if op == "gate" {
			return json.RawMessage(`{"present":true}`), nil
		}
		if s.count[i] >= limit {
			s.failed[i] = diagnostics.Failure{Kind: diagnostics.InferenceLimit}
			return nil, s.failed[i]
		}
		s.count[i]++
	} else {
		// Generous local ceiling guards against runaway loops from remote workers.
		localCap := max(limit, 50000)
		if i == 0 {
			localCap = max(limit, 4096)
		}
		if s.count[i] >= localCap {
			s.failed[i] = diagnostics.Failure{Kind: diagnostics.InferenceLimit}
			return nil, s.failed[i]
		}
		s.count[i]++
	}
	data, err := target.Infer(ctx, Request{op, b, s.settings, threshold}, progress)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var status statusError
		kind := failure
		if errors.Is(err, badResult) {
			kind = diagnostics.MLFormat
		}
		_ = errors.As(err, &status)
		safe := diagnostics.Failure{Kind: kind, HTTP: int(status)}
		// Failure of an optional local screening pass should not suppress OCR.
		if op != "gate" {
			s.failed[i] = safe
		}
		return nil, safe
	}
	return data, nil
}

var badResult = errors.New("invalid inference result")

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("inference HTTP %d", e) }
