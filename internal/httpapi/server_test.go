package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"karasu/internal/ai"
	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/library"
	"karasu/internal/private"
	"karasu/internal/study"
)

func TestHTTPSAccessFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password")
	password := private.Token(32)
	if err := private.Write(path, []byte(password+"\n")); err != nil {
		t.Fatal(err)
	}
	const origin = "https://reader.example"
	for _, v := range [][2]string{{origin, ""}, {"", path}, {"http://reader.example", path}, {origin + "/other", path}, {"https://user@reader.example", path}} {
		if _, err := NewAccess(v[0], v[1]); err == nil {
			t.Error("unsafe access config accepted")
		}
	}
	access, err := NewAccess(origin, path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(8767, Dependencies{Access: access})
	check := func(url, pass, remote string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", url, nil)
		if remote != "" {
			req.RemoteAddr = remote
		}
		req.Header.Set("X-Forwarded-Host", "reader.example")
		if pass != "" {
			req.SetBasicAuth("karasu", pass)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code || strings.Contains(w.Body.String(), password) {
			t.Fatalf("unexpected access result %d", w.Code)
		}
		return w
	}
	check("http://127.0.0.1:8767/healthz", "", "127.0.0.1:12345", 200)
	check("http://127.0.0.1:8767/healthz", "", "192.0.2.1:12345", 403)
	check("http://127.0.0.1:8767/", "", "127.0.0.1:12345", 403)
	check("https://wrong.invalid/", password, "", 403)
	if check(origin+"/", "", "", 401).Header().Get("WWW-Authenticate") == "" {
		t.Fatal("missing challenge")
	}
	check(origin+"/", "wrong", "", 401)
	cookies := check(origin+"/", password, "", 200).Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("missing protected session")
	}
}

type fakeProvider struct {
	t     *testing.T
	key   string
	calls int
}

func (f *fakeProvider) Do(req *http.Request) (*http.Response, error) {
	f.calls++
	body, err := io.ReadAll(req.Body)
	if err != nil || req.Header.Get("Authorization") != "Bearer "+f.key {
		f.t.Fatal("bad auth")
	}
	if bytes.Contains(body, []byte("confidential")) || bytes.Contains(body, []byte(f.key)) || !bytes.Contains(body, []byte("休んで")) {
		f.t.Fatal("outbound context boundary")
	}
	if f.calls == 2 && !bytes.Contains(body, []byte("why?")) {
		f.t.Error("lost follow-up")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"回复\"}}]}\n\ndata: [DONE]\n"))}, nil
}

func TestLocalProtectionAndTutor(t *testing.T) {
	dir := t.TempDir()
	lib, err := library.New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	scratch, err := lib.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	line := "少し休んでから帰ろう。"
	id, err := lib.Import(library.Import{Dir: scratch, Title: "confidential", Mode: "subtitles", Subtitles: []byte("1\n00:00:00,000 --> 00:00:04,000\n" + line + "\n")})
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := ai.NewStore(dir, study.Languages, nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{t: t, key: private.Token(24)}
	h := New(8767, Dependencies{Library: lib, Profiles: profiles, Models: provider, Logs: diagnostics.New(nil), YouTubeProxy: true})
	var cookie *http.Cookie
	do := func(path string, body object, want int, extra ...string) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, "http://127.0.0.1:8767"+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Karasu", "1")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		for i := 0; i < len(extra); i += 2 {
			req.Header.Set(extra[i], extra[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), provider.key) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status %d, expected %d or leaked data", path, w.Code, want)
		}
		return w
	}
	do("/api/library", nil, 403)
	do("/api/debug/logs", nil, 403)
	reader := do("/", nil, 200)
	if strings.Contains(reader.Body.String(), "providerKey") || !strings.Contains(reader.Body.String(), `href="/settings"`) {
		t.Error("reader should link to the separate settings page")
	}
	page := do("/settings", nil, 200)
	if !strings.Contains(page.Body.String(), `id="providerKey"`) || len(page.Result().Cookies()) != 1 {
		t.Fatal("cannot start on the settings page")
	}
	cookie = page.Result().Cookies()[0]
	do("/static/settings.html", nil, 404)
	do("/api/anki/notes", nil, 404)
	do("/api/bridge/added", object{}, 404)
	if strings.Contains(do("/api/bridge/status", nil, 200).Body.String(), "true") {
		t.Error("desktop integration enabled on the server")
	}
	do("/api/library", nil, 200)
	do("/api/library", nil, 403, "Sec-Fetch-Site", "cross-site")
	do("/api/debug/logs", nil, 403, "Sec-Fetch-Site", "cross-site")
	do("/api/debug/logs", nil, 403, "Origin", "https://other.invalid")
	do("/api/tutor/settings", object{}, 403, "Origin", "https://not-local.invalid")
	do("/api/tutor/settings", object{}, 403, "X-Karasu", "")
	do("/api/tutor/settings", object{"unexpected": true}, 400)
	do("/api/tutor/settings", object{"action": "save", "name": "test", "key": provider.key, "model": "learn", "base": "https://fixture.invalid", "provider": "chat"}, 200)
	do("/api/tutor/settings", object{"action": "prefer", "revision": "stale"}, 409)
	do("/api/tutor/settings", nil, 200)
	p, err := profiles.Public()
	if err != nil || len(p.Profiles) != 1 {
		t.Fatal("profile not saved")
	}
	base := "/api/" + id
	req := object{"track": "1", "first": 0, "last": 0, "start": 2, "end": 5, "lines": []string{line}}
	var c study.Context
	if json.Unmarshal(do(base+"/context", req, 200).Body.Bytes(), &c) != nil || c.Focus != "休んで" || provider.calls != 0 {
		t.Fatal("context must remain local")
	}
	req["language"] = "zh-CN"
	req["profile"] = p.Active
	req["version"] = p.Profiles[0].Version
	req["digest"] = "invalid"
	do(base+"/explain", req, 400)
	req["digest"] = c.Digest
	w := do(base+"/explain", req, 200)
	if !strings.Contains(w.Body.String(), `"done":true`) || !strings.Contains(w.Body.String(), "回复") {
		t.Fatal("stream incomplete")
	}
	req["history"] = []study.Turn{{Answer: "回复"}}
	req["question"] = "why?"
	do(base+"/explain", req, 200)
	if provider.calls != 2 {
		t.Fatal("sent unexpected model traffic")
	}
	logs := do("/api/debug/logs", nil, 200).Body.String()
	if strings.Count(logs, "model.complete") != 2 || !strings.Contains(logs, `"youtubeProxy":true`) {
		t.Fatal("missing model diagnostics")
	}
	for _, secret := range []string{"fixture.invalid", "why?", "回复", "休んで", "confidential", dir, provider.key} {
		if strings.Contains(logs, secret) {
			t.Fatal("logged private model data")
		}
	}
}

type fakeProofreadProvider struct {
	t    *testing.T
	key  string
	seen string
}

func (f *fakeProofreadProvider) Do(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil || req.Header.Get("Authorization") != "Bearer "+f.key {
		f.t.Fatal("bad auth")
	}
	f.seen = string(body)
	chunk, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"delta": map[string]any{"content": `{"edits":[{"i":0,"text":"東京へ行きます。"}]}`}}},
		"usage":   map[string]int{"prompt_tokens": 90, "completion_tokens": 20},
	})
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader("data: " + string(chunk) + "\n\ndata: [DONE]\n")),
	}, nil
}

func TestProofreadEndpoint(t *testing.T) {
	dir := t.TempDir()
	lib, err := library.New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	scratch, err := lib.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	sub := "1\n00:00:00,000 --> 00:00:02,000\n東京え行きます。\n\n2\n00:00:02,100 --> 00:00:04,000\nまた明日。\n"
	id, err := lib.Import(library.Import{Dir: scratch, Title: "secret-podcast", Mode: "subtitles", Subtitles: []byte(sub)})
	if err != nil {
		t.Fatal(err)
	}
	checked := true
	if _, err := lib.Edit(id, 1, library.Edit{Track: "1", Checked: &checked}); err != nil {
		t.Fatal(err)
	}
	profiles, err := ai.NewStore(dir, study.Languages, nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := &fakeProofreadProvider{t: t, key: private.Token(24)}
	h := New(8767, Dependencies{Library: lib, Profiles: profiles, Models: provider, Logs: diagnostics.New(nil)})

	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest("GET", "http://127.0.0.1:8767/", nil))
	cookie := page.Result().Cookies()[0]

	call := func(method, path string, body object, want int) *httptest.ResponseRecorder {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:8767"+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Karasu", "1")
		}
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d (%s)", method, path, w.Code, want, w.Body.String())
		}
		return w
	}

	call("POST", "/api/tutor/settings", object{
		"action": "save", "name": "proof", "key": provider.key,
		"model": "proof-model", "base": "https://proof.invalid", "provider": "chat",
	}, 200)
	p, err := profiles.Public()
	if err != nil || len(p.Profiles) != 1 {
		t.Fatal("profile not saved")
	}

	// Reject invalid scope.
	call("POST", "/api/"+id+"/proofread", object{
		"track": "1", "scope": "invalid", "profile": p.Active, "version": p.Profiles[0].Version,
	}, 400)

	// Run proofread and check NDJSON stream + new track creation.
	w := call("POST", "/api/"+id+"/proofread", object{
		"track": "1", "scope": "unchecked", "profile": p.Active, "version": p.Profiles[0].Version,
	}, 200)
	out := w.Body.String()
	if !strings.Contains(out, `"ready":true`) || !strings.Contains(out, `"done":true`) || !strings.Contains(out, `"track":"2"`) || !strings.Contains(out, `"changed":1`) {
		t.Fatalf("unexpected proofread stream: %s", out)
	}
	if strings.Contains(provider.seen, "secret-podcast") {
		t.Fatal("leaked lesson title to model")
	}
	d, err := lib.Detail(id)
	if err != nil || d.Track != "2" || d.Source != "AI 校对" || d.Rows[0].Text != "東京へ行きます。" || !d.Rows[1].Checked {
		t.Fatalf("unexpected lesson after proofread: %+v %v", d, err)
	}
	// Original track 1 preserved.
	if err := lib.Track(id, "1", false, nil); err != nil {
		t.Fatal(err)
	}
	orig, err := lib.Transcript(id, "1")
	if err != nil || orig[0].Text != "東京え行きます。" {
		t.Fatalf("original track changed: %+v %v", orig, err)
	}
	logs := call("GET", "/api/debug/logs", nil, 200).Body.String()
	if !strings.Contains(logs, "model.complete") {
		t.Fatalf("missing model.complete in logs: %s", logs)
	}
	for _, secret := range []string{"secret-podcast", "東京え行きます", "東京へ行きます", "proof.invalid", provider.key} {
		if strings.Contains(logs, secret) {
			t.Fatalf("leaked %q in logs", secret)
		}
	}

	// Verify static asset caching headers and ETag 304 revalidation.
	asset := httptest.NewRecorder()
	h.ServeHTTP(asset, httptest.NewRequest("GET", "http://127.0.0.1:8767/static/logs.js", nil))
	if asset.Code != 200 || asset.Header().Get("Cache-Control") != "private, max-age=0, must-revalidate" || asset.Header().Get("ETag") == "" {
		t.Fatalf("unexpected static asset headers: code=%d cc=%q etag=%q", asset.Code, asset.Header().Get("Cache-Control"), asset.Header().Get("ETag"))
	}
	req304 := httptest.NewRequest("GET", "http://127.0.0.1:8767/static/logs.js", nil)
	req304.Header.Set("If-None-Match", asset.Header().Get("ETag"))
	res304 := httptest.NewRecorder()
	h.ServeHTTP(res304, req304)
	if res304.Code != 304 {
		t.Fatalf("expected 304 Not Modified, got %d", res304.Code)
	}
}

func TestYouTubeCookiesEndpoint(t *testing.T) {
	dir := t.TempDir()
	cookies, err := config.NewYouTubeCookies(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	h := New(8767, Dependencies{YouTubeCookies: cookies, Logs: diagnostics.New(nil)})

	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest("GET", "http://127.0.0.1:8767/settings", nil))
	cookie := page.Result().Cookies()[0]

	call := func(method, path string, body object, want int) *httptest.ResponseRecorder {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:8767"+path, r)
		if method != "GET" {
			req.Header.Set("X-Karasu", "1")
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d (%s)", method, path, w.Code, want, w.Body.String())
		}
		return w
	}

	w := call("GET", "/api/youtube/cookies", nil, 200)
	if !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("unexpected initial cookie status: %s", w.Body.String())
	}
	call("POST", "/api/youtube/cookies", object{"text": "not valid cookies"}, 400)

	secret := "yt-cookie-secret-" + private.Token(12)
	payload := "# Netscape HTTP Cookie File\n.bank.example\tTRUE\t/\tTRUE\t2147483647\tsess\tbank-secret\n.youtube.com\tTRUE\t/\tTRUE\t2147483647\tLOGIN_INFO\t" + secret + "\n"
	w = call("POST", "/api/youtube/cookies", object{"text": payload}, 200)
	if !strings.Contains(w.Body.String(), `"configured":true`) || !strings.Contains(w.Body.String(), `"count":1`) {
		t.Fatalf("unexpected saved cookie status: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), "bank-secret") {
		t.Fatal("cookie secret leaked in response")
	}

	w = call("DELETE", "/api/youtube/cookies", nil, 200)
	if !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("unexpected cleared cookie status: %s", w.Body.String())
	}
}
