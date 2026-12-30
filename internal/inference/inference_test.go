package inference

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"karasu/internal/config"
	"karasu/internal/diagnostics"
)

func audio() []byte {
	b := make([]byte, 64044)
	copy(b, "RIFF")
	copy(b[8:], "WAVE")
	return b
}

var png = []byte("\x89PNG\r\n\x1a\nimage")

func external(t *testing.T, task, endpoint string) {
	t.Helper()
	for k, v := range map[string]string{"URL": endpoint, "API_KEY": "token-" + task, "MODEL": "model-" + task, "DEVICE": "cuda"} {
		t.Setenv("KARASU_"+task+"_"+k, v)
	}
}
func router(t *testing.T) (*Router, config.Recognition) {
	t.Helper()
	l, err := config.Resources()
	if err != nil {
		t.Fatal(err)
	}
	r, err := FromEnv(l)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := config.NewProcessing(t.TempDir(), l)
	if err != nil {
		t.Fatal(err)
	}
	return r, prefs.Current()
}
func TestTaskSeparation(t *testing.T) {
	var speech, ocr atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("method")
		}
		switch r.URL.Path {
		case "/speech/v1/audio/transcriptions":
			speech.Add(1)
			if r.Header.Get("Authorization") != "Bearer token-SPEECH" {
				t.Error("speech credentials")
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			if r.FormValue("model") != "model-SPEECH" || r.FormValue("language") != "ja" || r.FormValue("response_format") != "verbose_json" ||
				!slices.Equal(r.MultipartForm.Value["timestamp_granularities[]"], []string{"word", "segment"}) {
				t.Error("speech metadata")
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			data, _ := io.ReadAll(file)
			if header.Filename != "audio.wav" || !bytes.Equal(data, audio()) {
				t.Error("unexpected audio")
			}
			fmt.Fprint(w, `{"words":[{"start":0.1,"end":0.3,"word":"あ"},{"start":0.4,"end":0.6,"word":"い","probability":0.75}]}`)
		case "/vision/v1/chat/completions":
			ocr.Add(1)
			if r.Header.Get("Authorization") != "Bearer token-OCR" || r.Header.Get("Content-Type") != "application/json" {
				t.Error("vision headers")
			}
			data, _ := io.ReadAll(r.Body)
			for _, part := range []string{"model-OCR", "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), "box"} {
				if !bytes.Contains(data, []byte(part)) {
					t.Error("missing vision content")
				}
			}
			content := "```json\n" + `{"lines":[{"text":" 一二三 ","box":[0,0.5,1,0.6],"score":0.93}]}` + "\n```"
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, content)
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer server.Close()
	external(t, "SPEECH", server.URL+"/speech/v1/")
	external(t, "OCR", server.URL+"/vision/v1/chat/completions")
	t.Setenv("KARASU_SPEECH_MAX_REQUESTS", "1")
	t.Setenv("KARASU_OCR_MAX_REQUESTS", "1")
	r, p := router(t)
	raw, _ := json.Marshal([]any{r.limits, p})
	if bytes.Contains(raw, []byte("token-")) || bytes.Contains(raw, []byte("model-")) || bytes.Contains(raw, []byte(server.URL)) || p.Provider != "external" || p.Model != "configured" {
		t.Fatal("private route in settings")
	}
	session := r.Session(p)
	ctx := context.Background()
	message, err := session.Infer(ctx, "transcribe", audio(), .4, nil)
	if err != nil || !strings.Contains(string(message), `"text":"あい"`) || !strings.Contains(string(message), `"from":100,"to":600`) {
		t.Fatal(err, string(message))
	}
	if _, err = session.Infer(ctx, "transcribe", audio(), .4, nil); err == nil {
		t.Fatal("missing per-task speech limit")
	}
	if _, err = session.Infer(ctx, "gate", png, 0, nil); err != nil || ocr.Load() != 0 {
		t.Fatal("external gate billed")
	}
	message, err = session.Infer(ctx, "locate", png, 0, nil)
	if err != nil || !strings.Contains(string(message), `"text":"一二三"`) {
		t.Fatal(err, string(message))
	}
	if _, err = session.Infer(ctx, "read", png, 0, nil); err == nil {
		t.Fatal("missing OCR limit")
	}
	if speech.Load() != 1 || ocr.Load() != 1 {
		t.Fatal("crossed task budgets")
	}
	if _, err = r.Session(p).Infer(ctx, "transcribe", audio(), .4, nil); err != nil || speech.Load() != 2 {
		t.Fatal("budget did not reset")
	}
}
func TestOnlyOneExternalTaskAndNoRedirect(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", "/private")
		w.WriteHeader(307)
		fmt.Fprint(w, "secret reply")
	}))
	defer server.Close()
	external(t, "OCR", server.URL)
	r, p := router(t)
	if _, ok := r.Speech.(*local); !ok || p.Provider != "whisper-cpp" {
		t.Fatal("wrong speech route")
	}
	sess := r.Session(p)
	for _, test := range []struct {
		op   string
		data []byte
	}{{"unknown", png}, {"locate", audio()}, {"transcribe", png}, {"line", png}, {"read", png}} {
		_, err := sess.Infer(context.Background(), test.op, test.data, .4, nil)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), server.URL) {
			t.Fatal("unsafe error")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("redirect or repeated request on failure", calls.Load())
	}
}
func TestExternalConfiguration(t *testing.T) {
	for _, u := range []string{"file:///tmp/x", "https://user@example.invalid", "https:///path", "https://example.invalid:99999", "http://example.invalid", "https://example.invalid?q=b", "https://example.invalid/path#fragment", "https://example.invalid/a/../b"} {
		if _, err := endpointURL(u, "OCR", false); err == nil {
			t.Error("accepted invalid endpoint", u)
		}
	}
	for _, test := range [][2]string{{"https://example.invalid", "https://example.invalid/v1/chat/completions"}, {"http://localhost:8080/v1/", "http://localhost:8080/v1/chat/completions"}} {
		if got, err := endpointURL(test[0], "OCR", false); err != nil || got != test[1] {
			t.Error(got, err)
		}
	}
	if _, err := endpointURL("http://ml:9000", "SPEECH", true); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("fake-test-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	external(t, "SPEECH", "https://example.invalid")
	t.Setenv("KARASU_SPEECH_API_KEY_FILE", key)
	if _, err := backend("SPEECH", "remote", 30); err == nil {
		t.Fatal("conflicting keys")
	}
	t.Setenv("KARASU_SPEECH_API_KEY", "")
	b, err := backend("SPEECH", "remote", 30)
	if err != nil || b.(*compatible).key != "fake-test-token" {
		t.Fatal("mounted key")
	}
	if err = os.Symlink(key, key+"-link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KARASU_SPEECH_API_KEY_FILE", key+"-link")
	if _, err := backend("SPEECH", "remote", 30); err == nil {
		t.Fatal("symlink accepted")
	}
	t.Setenv("KARASU_SPEECH_API_KEY_FILE", "")
	t.Setenv("KARASU_SPEECH_MODEL", "")
	if _, err := backend("SPEECH", "remote", 30); err == nil {
		t.Fatal("missing model")
	}
	t.Setenv("KARASU_OCR_API_KEY", "unscoped")
	if _, err := backend("OCR", "cpu", 30); err == nil {
		t.Fatal("unexpected key")
	}
}

func TestAutoLanguageSpacing(t *testing.T) {
	for _, test := range []struct{ lang, first, second, want string }{
		{"", "今", " 日", "今日"},
		{"Japanese", "AI", "の", "AIの"},
		{"zh", "你", "好", "你好"},
		{"English", "good", "morning", "good morning"},
	} {
		var a, b, c = 0., .3, .6
		times := transcript{Language: test.lang, Words: []interval{
			{Word: test.first, Start: &a, End: &b},
			{Word: test.second, Start: &b, End: &c},
		}}
		result, err := times.normalize(2, "auto")
		if err != nil || !strings.Contains(string(result), `"text":"`+test.want+`"`) {
			t.Errorf("auto %s: %s %v", test.lang, result, err)
		}
	}
}

func TestTranscriptionValidation(t *testing.T) {
	for _, v := range []interval{{Word: ""}, {Text: "untimed"}} {
		var a, b = 0., .5
		v.Start, v.End = &a, &b
		if _, err := (transcript{Words: []interval{v}}).normalize(2, "ja"); !errors.Is(err, badResult) {
			t.Fatal("accepted missing word")
		}
	}
	for _, s := range []string{`{}`, `{"text":"untimed"}`, `{"words":[{"word":"時間","start":0}]}`, `{"segments":[{"text":"時間","start":1,"end":100}]}`, `{"words":[{"word":"a","start":1,"end":0}]}`, `{"words":[{"word":"a","start":0,"end":1,"probability":3}]}`} {
		var data transcript
		if err := json.Unmarshal([]byte(s), &data); err != nil {
			t.Fatal(err)
		}
		if _, err := data.normalize(2, "ja"); !errors.Is(err, badResult) {
			t.Fatal("accepted bad time", s)
		}
	}
	for _, s := range []string{`{"words":[]}`, `{"segments":[{"text":"青空","start":0.2,"end":2}]}`} {
		var data transcript
		if err := json.Unmarshal([]byte(s), &data); err != nil {
			t.Fatal(err)
		}
		if _, err := data.normalize(2, "ja"); err != nil {
			t.Fatal(err)
		}
	}
}
func TestBadVisionResponseAndSingleAttempt(t *testing.T) {
	for _, s := range []string{"not JSON", `{}`, `{"lines":[{"text":"x","score":5}]}`, `{"lines":[{"text":"x","score":0.8,"box":[0,0,8,1]}]}`, `{"lines":[{"text":"x"}]}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, s)
		}))
		external(t, "OCR", server.URL)
		r, p := router(t)
		_, err := r.Session(p).Infer(context.Background(), "locate", png, 0, nil)
		server.Close()
		var safe diagnostics.Failure
		if !errors.As(err, &safe) || safe.Kind != diagnostics.MLFormat {
			t.Error("bad vision response accepted")
		}
	}
}

func TestServiceProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "" || req.URL.Path != "/v1/transcribe" || req.Header.Get("X-Karasu-Model") != "builtin" {
			t.Error("wrong service request")
		}
		fmt.Fprintln(w, `{"progress":0.5}`)
		fmt.Fprintln(w, `{"result":{"segments":[],"windows":[]}}`)
	}))
	defer server.Close()
	b, err := backend("SPEECH", "cpu", 15)
	if err != nil {
		t.Fatal(err)
	}
	client := b.(*local).client
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || transport.DialContext == nil {
		t.Fatal("unexpected transport")
	}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	var progress float64
	msg, err := b.Infer(context.Background(), Request{"transcribe", audio(), config.Standard(), .4}, func(p float64) error { progress = p; return nil })
	if err != nil || progress != .5 || string(msg) != `{"segments":[],"windows":[]}` {
		t.Fatal(err, progress, string(msg))
	}
}
