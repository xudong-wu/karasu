package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"karasu/internal/config"
	"karasu/internal/inbox"
	"karasu/internal/library"
)

func TestManagedLibrary(t *testing.T) {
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
	id, err := lib.Import(library.Import{Dir: scratch, Mode: "subtitles", Title: "test", Subtitles: []byte("1\n00:00:00,000 --> 00:00:03,000\nこんにちは。\n")})
	if err != nil {
		t.Fatal(err)
	}
	f := config.Folders{Inbox: filepath.Join(dir, "drop"), Processed: filepath.Join(dir, "library")}
	w, err := inbox.Open(f.Inbox, lib)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	h := New(8767, Dependencies{Library: lib, Inbox: w, Folders: f})
	var cookie *http.Cookie
	request := func(method, path string, body object, expect int, headers ...string) string {
		t.Helper()
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "http://127.0.0.1:8767"+path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Karasu", "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		if path == "/" {
			cookie = out.Result().Cookies()[0]
		}
		if out.Code != expect || strings.Contains(out.Body.String(), dir) {
			t.Fatalf("%s %s got %d expected %d or leaked path", method, path, out.Code, expect)
		}
		return out.Body.String()
	}
	item, archived := "/api/library/"+id, "/api/trash/"+id
	request("GET", "/api/inbox", nil, 403)
	request("DELETE", item, object{"expected": "test"}, 403)
	request("GET", "/", nil, 200)
	if !strings.Contains(request("GET", "/api/inbox", nil, 200), `"enabled":true`) {
		t.Error("watcher missing")
	}
	request("POST", "/api/inbox/retry", object{}, 200)
	request("POST", "/api/inbox/retry", object{"path": "/tmp"}, 400)
	request("PATCH", item, object{"title": "name", "expected": "test", "file": "malicious"}, 400)
	request("PATCH", item, object{"title": "name", "expected": "test"}, 403, "X-Karasu", "")
	request("DELETE", item, object{"expected": "test"}, 403, "Origin", "https://other.invalid")
	request("DELETE", item, object{}, 400)
	request("PATCH", item, object{"title": "name", "expected": "test"}, 200)
	request("DELETE", item, object{"expected": "test"}, 409)
	body := object{"expected": "name"}
	request("DELETE", item, body, 200)
	request("GET", "/api/"+id, nil, 404)
	request("GET", "/api/trash", nil, 200)
	request("DELETE", archived, body, 400)
	request("POST", archived+"/restore", body, 200)
	request("GET", "/api/"+id, nil, 200)
	request("DELETE", item, body, 200)
	request("DELETE", archived, object{"expected": "name", "confirm": true}, 200)
	request("POST", archived+"/restore", body, 404)
	request("DELETE", "/api/library/..%2Fprivate", body, 404)
}
