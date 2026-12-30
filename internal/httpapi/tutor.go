package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"karasu/internal/ai"
	"karasu/internal/diagnostics"
	"karasu/internal/library"
	"karasu/internal/private"
	"karasu/internal/study"
)

func (h *handler) settings(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return h.Profiles.Public()
}
func (h *handler) configure(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req ai.Change
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return h.Profiles.Change(req)
}
func (h *handler) anchor(r *http.Request, s study.Selection) (study.Context, error) {
	id := r.PathValue("id")
	if s.Key != "" && s.Key != id {
		return study.Context{}, bad
	}
	rows, err := h.Library.Transcript(id, s.Track)
	if err != nil {
		return study.Context{}, err
	}
	c, err := study.Anchor(rows, s)
	if err == nil {
		h.Analyzer.Annotate(r.Context(), &c)
	}
	return c, err
}
func (h *handler) preview(_ http.ResponseWriter, r *http.Request) (any, error) {
	var s study.Selection
	if err := decode(r, &s); err != nil {
		return nil, err
	}
	return h.anchor(r, s)
}

func (h *handler) test(w http.ResponseWriter, r *http.Request) (any, error) {
	var s ai.Selection
	if err := decode(r, &s); err != nil {
		return nil, err
	}
	return h.reply(w, r, s, []ai.Message{{Role: "system", Content: "Respond in Japanese with a single word."}, {Role: "user", Content: "Please say こんにちは"}})
}

type modelChoice = ai.Selection
type explanation struct {
	study.Selection
	study.Conversation
	modelChoice
	Digest string `json:"digest"`
}

func (h *handler) explain(w http.ResponseWriter, r *http.Request) (any, error) {
	var req explanation
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	c, err := h.anchor(r, req.Selection)
	if err != nil {
		return nil, err
	}
	if c.Digest != req.Digest {
		return nil, private.Problem("原文或上下文已变化，请重新选择。")
	}
	messages, err := study.Messages(c, req.Conversation)
	if err != nil {
		return nil, err
	}
	return h.reply(w, r, req.modelChoice, messages)
}

// ndjsonStream manages response headers, per-write deadlines, serialization,
// and automatic stream context cancellation when a client stalls or disconnects.
type ndjsonStream struct {
	control *http.ResponseController
	enc     *json.Encoder
	cancel  context.CancelFunc
	mu      sync.Mutex
	failed  bool
}

func openNDJSONStream(w http.ResponseWriter, parent context.Context) (*ndjsonStream, context.Context) {
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	ctx, cancel := context.WithCancel(parent)
	return &ndjsonStream{
		control: http.NewResponseController(w),
		enc:     json.NewEncoder(w),
		cancel:  cancel,
	}, ctx
}

func (s *ndjsonStream) send(msg any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed {
		return context.Canceled
	}
	_ = s.control.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if err := s.enc.Encode(msg); err != nil {
		s.failed = true
		s.cancel()
		return err
	}
	if err := s.control.Flush(); err != nil {
		s.failed = true
		s.cancel()
		return err
	}
	_ = s.control.SetWriteDeadline(time.Time{})
	return nil
}

func (s *ndjsonStream) broken() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed
}

func (h *handler) reply(w http.ResponseWriter, r *http.Request, sel ai.Selection, ms []ai.Message) (any, error) {
	start := time.Now()
	ep, err := h.Profiles.Resolve(sel)
	if err != nil {
		h.Logs.Record(diagnostics.ModelFailed, r.PathValue("id"), start)
		return nil, err
	}
	select {
	case h.streams <- struct{}{}:
		defer func() { <-h.streams }()
	default:
		return nil, private.Problem("已有两条模型任务进行中，请稍后重试。")
	}
	type streamMsg struct {
		Ready bool     `json:"ready,omitempty"`
		Text  string   `json:"text,omitempty"`
		Error string   `json:"error,omitempty"`
		Done  bool     `json:"done,omitempty"`
		Usage ai.Usage `json:"usage,omitempty"`
	}
	stream, ctx := openNDJSONStream(w, r.Context())
	defer stream.cancel()
	if stream.send(streamMsg{Ready: true}) != nil {
		return nil, nil
	}
	usage, err := ep.Stream(ctx, h.Models, ms, func(s string) error { return stream.send(streamMsg{Text: s}) })
	if r.Context().Err() != nil || stream.broken() {
		return nil, nil
	}
	if err != nil {
		h.Logs.Record(diagnostics.ModelFailed, r.PathValue("id"), start)
		_ = stream.send(streamMsg{Error: private.Message(err)})
	} else {
		h.Logs.Record(diagnostics.ModelOK, r.PathValue("id"), start)
		_ = stream.send(streamMsg{Done: true, Usage: usage})
	}
	return nil, nil
}

type proofreadRequest struct {
	Track string `json:"track"`
	Scope string `json:"scope"`
	modelChoice
}

func (h *handler) proofread(w http.ResponseWriter, r *http.Request) (any, error) {
	var req proofreadRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Scope != "" && req.Scope != "unchecked" && req.Scope != "all" {
		return nil, bad
	}
	id := r.PathValue("id")
	rows, err := h.Library.Transcript(id, req.Track)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, private.Problem("当前版本没有可校对的字幕。")
	}
	start := time.Now()
	ep, err := h.Profiles.Resolve(req.modelChoice)
	if err != nil {
		h.Logs.Record(diagnostics.ModelFailed, id, start)
		return nil, err
	}
	h.proofMu.Lock()
	if h.proofreading[id] {
		h.proofMu.Unlock()
		return nil, library.Working
	}
	h.proofreading[id] = true
	h.proofMu.Unlock()
	defer func() {
		h.proofMu.Lock()
		delete(h.proofreading, id)
		h.proofMu.Unlock()
	}()

	select {
	case h.streams <- struct{}{}:
		defer func() { <-h.streams }()
	default:
		return nil, private.Problem("已有两条模型任务进行中，请稍后重试。")
	}

	hints := h.Library.ScreenHints(id)
	type proofreadMsg struct {
		Ready    bool                     `json:"ready,omitempty"`
		Progress *study.ProofreadProgress `json:"progress,omitempty"`
		Error    string                   `json:"error,omitempty"`
		Done     bool                     `json:"done,omitempty"`
		Track    string                   `json:"track,omitempty"`
		Changed  int                      `json:"changed,omitempty"`
		Failed   int                      `json:"failed,omitempty"`
		Usage    ai.Usage                 `json:"usage,omitempty"`
	}
	stream, ctx := openNDJSONStream(w, r.Context())
	defer stream.cancel()
	if stream.send(proofreadMsg{Ready: true}) != nil {
		return nil, nil
	}

	skipChecked := req.Scope != "all"
	opts := study.ProofreadOptions{SkipChecked: skipChecked}
	res, err := study.Proofread(ctx, ep, h.Models, rows, hints, opts, func(p study.ProofreadProgress) {
		_ = stream.send(proofreadMsg{Progress: &p})
	})
	if r.Context().Err() != nil || stream.broken() {
		return nil, nil
	}
	if err != nil {
		h.Logs.Record(diagnostics.ModelFailed, id, start)
		_ = stream.send(proofreadMsg{Error: private.Message(err)})
		return nil, nil
	}
	trackID := req.Track
	changed := res.Changed
	if len(res.Edits) > 0 {
		trackID, changed, err = h.Library.SaveProofreadTrack(id, req.Track, "AI 校对", rows, res.Edits, skipChecked)
		if err != nil {
			h.Logs.Record(diagnostics.ModelFailed, id, start)
			_ = stream.send(proofreadMsg{Error: private.Message(err)})
			return nil, nil
		}
	}
	h.Logs.Record(diagnostics.ModelOK, id, start)
	_ = stream.send(proofreadMsg{
		Done:    true,
		Track:   trackID,
		Changed: changed,
		Failed:  res.FailedChunks,
		Usage:   res.Usage,
	})
	return nil, nil
}
