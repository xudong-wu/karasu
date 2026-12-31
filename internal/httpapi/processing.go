package httpapi

import (
	"io"
	"mime"
	"net/http"
	"strconv"

	"karasu/internal/config"
	"karasu/internal/library"
	"karasu/internal/private"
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

func (h *handler) youtubeCookiesStatus(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return h.YouTubeCookies.Status(), nil
}

func (h *handler) saveYouTubeCookies(_ http.ResponseWriter, r *http.Request) (any, error) {
	if h.YouTubeCookies == nil {
		return nil, library.Missing
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var raw []byte
	switch typ {
	case "application/json":
		var req struct {
			Text string `json:"text"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		raw = []byte(req.Text)
	case "multipart/form-data":
		if err := r.ParseMultipartForm(config.MaxYouTubeCookieBytes + (32 << 10)); err != nil {
			return nil, bad
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		f, _, err := r.FormFile("cookies")
		if err != nil {
			return nil, private.Problem("请选择导出的 cookies.txt 文件。")
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, config.MaxYouTubeCookieBytes+1))
		if err != nil {
			return nil, bad
		}
		if len(b) > config.MaxYouTubeCookieBytes {
			return nil, private.Problem("Cookies 文件过大（上限 512 KB）。")
		}
		raw = b
	default:
		return nil, bad
	}
	return h.YouTubeCookies.Save(raw)
}

func (h *handler) deleteYouTubeCookies(_ http.ResponseWriter, _ *http.Request) (any, error) {
	if h.YouTubeCookies == nil {
		return nil, library.Missing
	}
	return h.YouTubeCookies.Clear()
}
