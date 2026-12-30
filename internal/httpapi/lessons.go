package httpapi

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"karasu/internal/caption"
	"karasu/internal/diagnostics"
	"karasu/internal/library"
	"karasu/internal/media"
	"karasu/internal/private"
)

func (h *handler) list(_ http.ResponseWriter, r *http.Request) (any, error) {
	if r.URL.Query().Get("storage") == "1" {
		return h.Library.Files()
	}
	return h.Library.List()
}
func (h *handler) lesson(_ http.ResponseWriter, r *http.Request) (any, error) {
	return h.Library.Detail(r.PathValue("id"))
}
func (h *handler) importSettings(_ http.ResponseWriter, _ *http.Request) (any, error) {
	hosts := []string{}
	ocr := false
	for _, w := range h.Workers {
		ocr = ocr || w.OCR
		if w.Host != "" {
			if h.Access.Remote() {
				hosts = append(hosts, "远程节点")
			} else {
				hosts = append(hosts, w.Host)
			}
		} else {
			hosts = append(hosts, "本机")
		}
	}
	return object{"workers": hosts, "ocr": ocr, "video": len(h.Workers) > 0, "limits": h.Library.Limits(), "queue": h.Library.Queue(), "recognition": h.Processing.Current()}, nil
}

func short(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return nil, err
		}
		return nil, bad
	}
	if int64(len(b)) > limit {
		return nil, bad
	}
	return b, nil
}
func (h *handler) readForm(r *http.Request, dir string) (library.Import, error) {
	in := library.Import{Dir: dir, Mode: "auto"}
	reader, err := r.MultipartReader()
	if err != nil {
		return in, bad
	}
	var file, sub string
	seen := map[string]bool{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				return in, err
			}
			return in, bad
		}
		key := part.FormName()
		if seen[key] {
			return in, bad
		}
		seen[key] = true
		name := filepath.Base(strings.ReplaceAll(part.FileName(), `\`, "/"))
		ext := strings.ToLower(filepath.Ext(name))
		if name == "." {
			name = ""
		}
		switch key {
		case "file":
			if dir == "" {
				return in, bad
			}
			if name == "" {
				continue
			}
			if !library.VideoName("source" + ext) {
				return in, private.Problem("请选择视频文件，例如 MP4 或 WebM。")
			}
			// Reject a full queue before staging a large body. The atomic
			// admission check in Store.Import still covers concurrent arrivals.
			if h.Library.QueueFull() {
				return in, library.QueueAtCapacity
			}
			if err = library.WriteVideo(r.Context(), filepath.Join(dir, "source"+ext), part, h.Library.Limits().Bytes()); err != nil {
				return in, err
			}
			file = name
		case "sub":
			if name == "" {
				continue
			}
			if ext != ".srt" && ext != ".vtt" {
				return in, private.Problem("请选择 SRT 或 WebVTT 字幕。")
			}
			in.Subtitles, err = short(part, caption.MaxBytes)
			if err != nil {
				var large *http.MaxBytesError
				if errors.As(err, &large) {
					return in, err
				}
				return in, private.Problem("字幕为空或大于 8 MB。")
			}
			if len(in.Subtitles) == 0 {
				return in, private.Problem("字幕为空或大于 8 MB。")
			}
			sub = name
		case "url", "mode":
			b, err := short(part, 4096)
			if err != nil {
				return in, err
			}
			if key == "url" {
				in.URL = strings.TrimSpace(string(b))
			} else {
				in.Mode = string(b)
			}
		default:
			return in, bad
		}
	}
	if dir == "" {
		if len(seen) != 1 || sub == "" {
			return in, bad
		}
		return in, nil
	}
	title := func(name, fallback string) string {
		t := strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name)))
		if t == "" {
			return fallback
		}
		return t
	}
	if in.Mode == "subtitles" {
		if sub == "" || file != "" || in.URL != "" {
			return in, bad
		}
		in.Title = title(sub, "导入字幕")
		return in, private.Write(filepath.Join(dir, "sidecar"+strings.ToLower(filepath.Ext(sub))), in.Subtitles)
	}
	if (in.URL == "") == (file == "") {
		return in, private.Problem("请提供一个视频链接或本地视频文件。")
	}
	if in.URL != "" {
		if _, err := media.Validate(in.URL); err != nil {
			return in, err
		}
		in.Title = "链接导入"
	} else {
		in.Title = title(file, "导入视频")
	}
	if sub != "" {
		if _, err = caption.Parse(in.Subtitles, 86400); err != nil {
			return in, err
		}
		if err = private.Write(filepath.Join(dir, "sidecar"+strings.ToLower(filepath.Ext(sub))), in.Subtitles); err != nil {
			return in, err
		}
	}
	return in, nil
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) (_ any, err error) {
	start := time.Now()
	defer func() {
		if err != nil && r.Context().Err() == nil {
			h.Logs.Record(diagnostics.Rejected, "", start)
		}
	}()
	select {
	case h.uploads <- struct{}{}:
		defer func() { <-h.uploads }()
	default:
		return nil, private.Problem("上传已达并发上限，请稍后重试。")
	}
	dir, err := h.Library.Scratch()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, err := h.readForm(r, dir)
	if err != nil {
		return nil, err
	}
	id, err := h.Library.Import(in)
	if errors.Is(err, library.Working) {
		return nil, library.QueueAtCapacity
	}
	if err != nil {
		return nil, err
	}
	if in.Mode == "subtitles" {
		return created{ID: id}, nil
	}
	return queued{ID: id}, nil
}

func (h *handler) process(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Mode   string    `json:"mode"`
		Box    []float64 `json:"box"`
		Bright *bool     `json:"bright"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	return queued{ID: id}, h.Library.Retry(id, req.Mode, req.Box, req.Bright)
}
func (h *handler) track(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Track     string `json:"track"`
		Sentences bool   `json:"sentences"`
	}
	var sub []byte
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ == "multipart/form-data" {
		in, err := h.readForm(r, "")
		if err != nil {
			return nil, err
		}
		sub = in.Subtitles
	} else if err := decode(r, &req); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	return object{"id": id}, h.Library.Track(id, req.Track, req.Sentences, sub)
}
func (h *handler) edit(_ http.ResponseWriter, r *http.Request) (any, error) {
	i, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		return nil, bad
	}
	var edit library.Edit
	if err = decode(r, &edit); err != nil {
		return nil, err
	}
	return h.Library.Edit(r.PathValue("id"), i, edit)
}
func (h *handler) video(w http.ResponseWriter, r *http.Request) (any, error) {
	f, err := h.Library.Video(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	typ := "video/mp4"
	if strings.HasSuffix(f.Name(), ".webm") {
		typ = "video/webm"
	}
	w.Header().Set("Content-Type", typ)
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	return nil, nil
}

func (h *handler) original(w http.ResponseWriter, r *http.Request) (any, error) {
	f, name, err := h.Library.Original(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, info.ModTime(), f)
	return nil, nil
}
func (h *handler) export(w http.ResponseWriter, r *http.Request) (any, error) {
	name, text, err := h.Library.Export(r.PathValue("id"), r.URL.Query().Get("track"), r.PathValue("format"))
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, text)
	return nil, nil
}
func (h *handler) clip(w http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	var s library.Segment
	var err error
	s.Index, err = strconv.Atoi(q.Get("i"))
	if err != nil {
		return nil, bad
	}
	s.Track = q.Get("track")
	if v := q.Get("pre"); v != "" {
		if s.Pre, err = strconv.ParseFloat(v, 64); err != nil {
			return nil, bad
		}
	}
	if v := q.Get("post"); v != "" {
		if s.Post, err = strconv.ParseFloat(v, 64); err != nil {
			return nil, bad
		}
	}
	id := r.PathValue("id")
	src, err := h.Library.Segment(id, s)
	if err != nil {
		return nil, err
	}
	clip, err := h.Library.Audio(src)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("karasu-%s-%03d.mp3", id, s.Index+1)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(clip)))
	_, _ = w.Write(clip)
	return nil, nil
}
