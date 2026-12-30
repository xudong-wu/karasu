package httpapi

import (
	"net/http"
	"strconv"

	"karasu/internal/config"
	"karasu/internal/library"
)

func (h *handler) page(_ http.ResponseWriter, r *http.Request) (any, error) {
	params := r.URL.Query()
	q := library.Query{Search: params.Get("q"), Active: params.Get("active"), Limit: 30}
	switch params.Get("view") {
	case "trash":
		q.Trash = true
	case "", "lessons":
	default:
		return nil, bad
	}
	for name, dest := range map[string]*int{"offset": &q.Offset, "limit": &q.Limit} {
		if params.Has(name) {
			n, err := strconv.Atoi(params.Get(name))
			if err != nil {
				return nil, bad
			}
			*dest = n
		}
	}
	return h.Library.Page(q)
}
func (h *handler) summary(_ http.ResponseWriter, r *http.Request) (any, error) {
	return h.Library.Summary(r.PathValue("id"))
}
func (h *handler) cancelJob(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		JobID string `json:"jobId"`
	}
	if err := decode(r, &req); err != nil || req.JobID == "" {
		return nil, bad
	}
	id := r.PathValue("id")
	return object{"id": id}, h.Library.Cancel(id, req.JobID)
}
func (h *handler) recognitionSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	if h.Processing == nil {
		return nil, library.Missing
	}
	return h.Processing.Snapshot(), nil
}
func (h *handler) saveRecognition(_ http.ResponseWriter, r *http.Request) (any, error) {
	if h.Processing == nil {
		return nil, library.Missing
	}
	var req struct {
		Revision uint64             `json:"revision"`
		Current  config.Recognition `json:"current"`
	}
	if err := decode(r, &req); err != nil {
		return nil, bad
	}
	return h.Processing.Save(req.Current, req.Revision)
}
