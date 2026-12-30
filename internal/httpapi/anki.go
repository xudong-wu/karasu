package httpapi

import (
	"net/http"

	"karasu/internal/anki"
	"karasu/internal/library"
)

func (h *handler) status(_ http.ResponseWriter, _ *http.Request) (any, error) {
	enabled := h.Bridge != nil && h.Anki != nil && !h.Access.Remote()
	return object{"enabled": enabled, "ready": enabled && h.Bridge.Ready(), "version": 1}, nil
}
func (h *handler) decks(_ http.ResponseWriter, r *http.Request) (any, error) {
	return h.Anki.Decks(r.Context())
}
func (h *handler) notes(_ http.ResponseWriter, r *http.Request) (any, error) {
	return h.Anki.Recent(r.Context())
}
func (h *handler) manual(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		library.Segment
		anki.Manual
		Key string `json:"key"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	if req.Key != id {
		return nil, bad
	}
	src, err := h.Library.Segment(id, req.Segment)
	if err != nil {
		return nil, err
	}
	clip, err := h.Library.Audio(src)
	if err != nil {
		return nil, err
	}
	note, err := h.Anki.Send(r.Context(), req.Manual, src.Text, clip)
	return object{"note": note}, err
}
func (h *handler) lookup(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		library.Segment
		Tab     string `json:"tab"`
		Surface string `json:"surface"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	src, err := h.Library.Segment(r.PathValue("id"), req.Segment)
	if err != nil {
		return nil, err
	}
	return h.Bridge.Begin(req.Tab, req.Surface, src)
}
func (h *handler) added(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		ID int64 `json:"noteId"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	status := h.Bridge.Added(req.ID, r.Header.Get("Authorization"))
	if status == "" {
		return nil, forbidden
	}
	return object{"status": status}, nil
}
func (h *handler) cancel(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Tab     string `json:"tab"`
		Token   string `json:"token"`
		Release bool   `json:"release"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return object{"status": "cancelled"}, h.Bridge.Cancel(req.Tab, req.Token, req.Release)
}
func (h *handler) wait(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Tab   string `json:"tab"`
		After int64  `json:"after"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	select {
	case h.listeners <- struct{}{}:
		defer func() { <-h.listeners }()
	default:
		return object{"pending": true, "busy": true, "receipts": []any{}}, nil
	}
	return h.Bridge.Wait(r.Context(), req.Tab, req.After)
}
