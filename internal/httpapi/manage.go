package httpapi

import "net/http"

func (h *handler) inboxStatus(_ http.ResponseWriter, _ *http.Request) (any, error) {
	result := object{"inbox": h.Inbox.Status(), "revision": h.Library.Revision(),
		"limits": h.Library.Limits(), "language": h.Processing.Current().Language}
	if h.remoteWorker {
		result["remote"] = true
	}
	// A native desktop can show the learner where to drop files. Never
	// expose private host paths through a container or remote reader.
	if h.inboxDisplay != "" || h.processedDisplay != "" {
		result["inboxDir"] = h.inboxDisplay
		result["processedDir"] = h.processedDisplay
	}
	return result, nil
}
func (h *handler) retryInbox(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct{}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return object{"ok": true}, h.Inbox.Retry()
}
func (h *handler) trashed(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return h.Library.TrashList()
}

func (h *handler) rename(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Title    string  `json:"title"`
		Expected *string `json:"expected"`
	}
	if err := decode(r, &req); err != nil || req.Expected == nil {
		return nil, bad
	}
	return h.Library.Rename(r.PathValue("id"), req.Title, *req.Expected)
}

type selection struct {
	Expected *string `json:"expected"`
}

func manage(r *http.Request, fn func(string, string) error) (any, error) {
	var req selection
	if err := decode(r, &req); err != nil || req.Expected == nil {
		return nil, bad
	}
	id := r.PathValue("id")
	return object{"id": id}, fn(id, *req.Expected)
}
func (h *handler) remove(_ http.ResponseWriter, r *http.Request) (any, error) {
	return manage(r, h.Library.MoveToTrash)
}
func (h *handler) restore(_ http.ResponseWriter, r *http.Request) (any, error) {
	return manage(r, h.Library.Restore)
}
func (h *handler) purge(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		selection
		Confirm bool `json:"confirm"`
	}
	if err := decode(r, &req); err != nil || !req.Confirm || req.Expected == nil {
		return nil, bad
	}
	id := r.PathValue("id")
	return object{"id": id}, h.Library.Purge(id, *req.Expected)
}
