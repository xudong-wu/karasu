// Package httpapi is the local-only browser boundary. Handlers receive
// validated browser requests, never generic upstream URLs or shell commands.
package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"karasu/internal/ai"
	"karasu/internal/anki"
	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/inbox"
	"karasu/internal/library"
	"karasu/internal/private"
	"karasu/internal/study"
	"karasu/internal/transport"
	"karasu/web"
)

type Dependencies struct {
	Processing   *config.Processing
	Logs         *diagnostics.Log
	Version        string
	YouTubeProxy   bool
	YouTubeCookies *config.YouTubeCookies
	Integrated     bool
	Container    bool
	Access       Access
	Library      *library.Store
	Inbox        *inbox.Watcher
	Folders      config.Folders
	Profiles     *ai.Store
	Models       transport.Doer
	Analyzer     *study.Analyzer
	Anki         *anki.Client
	Bridge       *anki.Bridge
	Workers      []config.Worker
}
type handler struct {
	Dependencies
	port             string
	session          string
	sessionBytes     []byte
	remoteWorker     bool
	inboxDisplay     string
	processedDisplay string
	streams          chan struct{}
	uploads          chan struct{}
	listeners        chan struct{}
	proofMu          sync.Mutex
	proofreading     map[string]bool
	authMu           sync.Mutex
	authNext         time.Time
	authLogAt        time.Time
}
type endpoint func(http.ResponseWriter, *http.Request) (any, error)
type object = map[string]any
type created struct {
	ID string `json:"id"`
}
type queued struct {
	ID string `json:"id"`
}

const bad = private.Problem("请检查请求格式和参数。")

var forbidden = errors.New("forbidden")

func New(port int, deps Dependencies) http.Handler {
	uploads := config.Defaults().Uploads
	if deps.Library != nil {
		uploads = deps.Library.Limits().Uploads
	}
	sess := private.Token(32)
	h := &handler{Dependencies: deps, port: strconv.Itoa(port), session: sess, sessionBytes: []byte(sess),
		streams: make(chan struct{}, 2), uploads: make(chan struct{}, uploads), listeners: make(chan struct{}, 12),
		proofreading: map[string]bool{}}
	for _, w := range deps.Workers {
		if w.Host != "" {
			h.remoteWorker = true
			break
		}
	}
	if deps.Anki != nil && !deps.Access.Remote() && !deps.Container {
		home, _ := os.UserHomeDir()
		resolvedHome := home
		if home != "" {
			if r, err := filepath.EvalSymlinks(home); err == nil {
				resolvedHome = r
			}
		}
		display := func(path string) string {
			for _, base := range []string{resolvedHome, home} {
				if base != "" && strings.HasPrefix(path, base+string(filepath.Separator)) {
					return "~" + strings.TrimPrefix(path, base)
				}
			}
			return path
		}
		h.inboxDisplay = display(deps.Folders.Inbox)
		h.processedDisplay = display(deps.Folders.Processed)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.home)
	mux.HandleFunc("GET /settings", h.home)
	mux.HandleFunc("GET /static/{name}", h.asset)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, object{"ready": true}) })
	for path, fn := range map[string]endpoint{
		"GET /api/library": h.list,
		"GET /api/shelf":   h.page, "GET /api/{id}/status": h.summary,
		"POST /api/{id}/cancel":          h.cancelJob,
		"GET /api/recognition/settings":  h.recognitionSettings,
		"POST /api/recognition/settings": h.saveRecognition,
		"POST /api/library":              h.create, "GET /api/import/settings": h.importSettings,
		"GET /api/inbox": h.inboxStatus, "POST /api/inbox/retry": h.retryInbox,
		"GET /api/debug/logs":     h.debugLogs,
		"PATCH /api/library/{id}": h.rename, "DELETE /api/library/{id}": h.remove,
		"GET /api/trash": h.trashed, "POST /api/trash/{id}/restore": h.restore, "DELETE /api/trash/{id}": h.purge,
		"GET /api/{id}": h.lesson, "GET /api/{id}/video": h.video, "GET /api/{id}/original": h.original, "POST /api/{id}/process": h.process,
		"POST /api/{id}/track": h.track, "PATCH /api/{id}/row/{index}": h.edit,
		"GET /api/{id}/clip": h.clip, "GET /api/{id}/export/{format}": h.export,
		"GET /api/tutor/settings": h.settings, "POST /api/tutor/settings": h.configure,
		"GET /api/youtube/cookies": h.youtubeCookiesStatus, "POST /api/youtube/cookies": h.saveYouTubeCookies, "DELETE /api/youtube/cookies": h.deleteYouTubeCookies,
		"POST /api/{id}/context": h.preview, "POST /api/{id}/explain": h.explain, "POST /api/{id}/proofread": h.proofread, "POST /api/tutor/test": h.test,
		"GET /api/bridge/status": h.status,
	} {
		mux.HandleFunc(path, handle(fn))
	}
	// Never expose desktop integration through a network-facing deployment.
	if h.Bridge != nil && h.Anki != nil && !h.Access.Remote() {
		for path, fn := range map[string]endpoint{
			"GET /api/anki/decks": h.decks, "GET /api/anki/notes": h.notes, "POST /api/{id}/anki": h.manual,
			"POST /api/bridge/added": h.added, "POST /api/bridge/wait": h.wait, "POST /api/yomitan/cancel": h.cancel, "POST /api/{id}/lookup": h.lookup,
		} {
			mux.HandleFunc(path, handle(fn))
		}
	}
	return h.protect(mux)
}

func (h *handler) debugLogs(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return object{"version": h.Version, "integrated": h.Integrated, "youtubeProxy": h.YouTubeProxy,
		"limit": diagnostics.Limit, "events": h.Logs.Snapshot()}, nil
}

func handle(f endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := f(w, r)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			code := http.StatusInternalServerError
			var problem private.Problem
			var large *http.MaxBytesError
			switch {
			case errors.Is(err, forbidden):
				code = 403
				err = private.Problem("请求未获授权。")
			case errors.Is(err, library.Missing):
				code = 404
			case errors.Is(err, config.StaleSettings), errors.Is(err, ai.ErrConflict), errors.Is(err, library.Changed), errors.Is(err, library.Stale), errors.Is(err, library.QueueAtCapacity), errors.Is(err, library.Working):
				code = http.StatusConflict
			case errors.As(err, &large):
				code = 413
				err = private.Problem("请求过大。")
			case errors.As(err, &problem):
				code = 400
			}
			respond(w, code, object{"error": private.Message(err)})
			return
		}
		if data == nil {
			return
		}
		code := 200
		switch data.(type) {
		case created:
			code = 201
		case queued:
			code = 202
		}
		respond(w, code, data)
	}
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func decode(r *http.Request, v any) error {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" {
		return bad
	}
	if err := private.DecodeStrict(r.Body, v); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return err
		}
		return bad
	}
	return nil
}

func (h *handler) cookieName() string {
	if h.Access.Remote() {
		return "karasu_session"
	}
	return "karasu_" + h.port
}

func (h *handler) noteAuthFailure(ctx context.Context) {
	h.authMu.Lock()
	now := time.Now()
	slot := now
	if h.authNext.After(slot) {
		slot = h.authNext
	}
	h.authNext = slot.Add(200 * time.Millisecond)
	wait := slot.Sub(now)
	logEvent := h.authLogAt.IsZero() || now.Sub(h.authLogAt) >= 5*time.Second
	if logEvent {
		h.authLogAt = now
	}
	h.authMu.Unlock()
	if logEvent && h.Logs != nil {
		h.Logs.Record(diagnostics.AuthFailed, "", time.Time{})
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
}

func (h *handler) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		head := w.Header()
		head.Set("Cache-Control", "no-store")
		head.Set("X-Content-Type-Options", "nosniff")
		head.Set("Referrer-Policy", "no-referrer")
		head.Set("X-Frame-Options", "DENY")
		head.Set("Cross-Origin-Resource-Policy", "same-origin")
		head.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		head.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; script-src 'self'; media-src 'self' blob:; img-src 'self' blob: data:; style-src 'self' 'unsafe-inline'; object-src 'none'; frame-src 'self' chrome-extension:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		deny := func() { respond(w, 403, object{"error": "请在本机刷新精读页后再试。"}) }
		status, expected := h.Access.check(r, h.port)
		if status == 401 {
			h.noteAuthFailure(r.Context())
			w.Header().Set("WWW-Authenticate", `Basic realm="Karasu", charset="UTF-8"`)
			respond(w, 401, object{"error": "请先登录。"})
			return
		}
		if status != 200 {
			deny()
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != expected {
			deny()
			return
		}
		site := r.Header.Get("Sec-Fetch-Site")
		if site != "" && site != "same-origin" && site != "none" && r.URL.Path != "/" && r.URL.Path != "/settings" {
			deny()
			return
		}
		addon := r.URL.Path == "/api/bridge/added" && r.Method == "POST"
		if strings.HasPrefix(r.URL.Path, "/api/") && !addon && r.URL.Path != "/api/bridge/status" {
			cookie, err := r.Cookie(h.cookieName())
			if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), h.sessionBytes) != 1 {
				deny()
				return
			}
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if r.Header.Get("X-Karasu") != "1" && !(addon && r.Header.Get("X-Kotoba") == "1") {
				deny()
				return
			}
			limit := int64(192 << 10)
			if r.URL.Path == "/api/library" && r.Method == "POST" {
				limits := config.Defaults()
				if h.Library != nil {
					limits = h.Library.Limits()
				}
				limit = limits.Bytes() + (12 << 20)
				_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(limits.TransferTimeout()))
			} else if strings.HasSuffix(r.URL.Path, "/track") {
				limit = 9 << 20
			} else if strings.HasSuffix(r.URL.Path, "/explain") {
				limit = 512 << 10
			} else if r.URL.Path == "/api/youtube/cookies" {
				limit = 1 << 20
			}
			if r.ContentLength > limit {
				respond(w, 413, object{"error": "请求过大。"})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}
var (
	assetCacheOnce sync.Once
	assetCache     map[string]cachedAsset
)

type cachedAsset struct {
	data []byte
	typ  string
	etag string
}

func lookupAsset(name string) (cachedAsset, bool) {
	assetCacheOnce.Do(func() {
		assetCache = map[string]cachedAsset{}
		entries, err := web.Assets.ReadDir("static")
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			b, err := web.Assets.ReadFile("static/" + e.Name())
			if err != nil {
				continue
			}
			typ := mime.TypeByExtension(filepath.Ext(e.Name()))
			if typ == "" {
				typ = "text/plain; charset=utf-8"
			}
			sum := sha256.Sum256(b)
			assetCache[e.Name()] = cachedAsset{
				data: b,
				typ:  typ,
				etag: `"` + hex.EncodeToString(sum[:8]) + `"`,
			}
		}
	})
	a, ok := assetCache[name]
	return a, ok
}

func (h *handler) home(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: h.cookieName(), Value: h.session, Path: "/api/", HttpOnly: true, Secure: h.Access.Remote(), SameSite: http.SameSiteStrictMode})
	if r.URL.Path == "/settings" {
		serveAsset(w, r, "settings.html", false)
		return
	}
	serveAsset(w, r, "index.html", false)
}
func (h *handler) asset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if strings.Contains(name, "/") || strings.HasSuffix(name, ".html") {
		http.NotFound(w, r)
		return
	}
	serveAsset(w, r, name, true)
}
func serveAsset(w http.ResponseWriter, r *http.Request, name string, cacheable bool) {
	a, ok := lookupAsset(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", a.typ)
	if cacheable {
		w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
		w.Header().Set("ETag", a.etag)
		if r.Header.Get("If-None-Match") == a.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(a.data))
}
