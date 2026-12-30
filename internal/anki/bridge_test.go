package anki

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"karasu/internal/library"
	"karasu/internal/private"
)

func lapis() note {
	n := note{Tags: []string{"yomitan"}, Fields: map[string]string{
		"Expression": "休む", "ExpressionReading": "やすむ", "ExpressionAudio": "[sound:word.mp3]",
		"Sentence": "少し<b>休んで</b>。", "SentenceFurigana": "少し<ruby>休<rt>やす</rt></ruby>んで。", "SentenceAudio": "",
	}}
	n.Type.Name = "Lapis"
	return n
}
func TestMatchingAndPatch(t *testing.T) {
	n := lapis()
	l := lookup{surface: "休んで", source: library.Source{Text: "[sound:ignored.mp3]<b>「少し休んで。」", Whole: true}}
	if l.rank(n) == 0 {
		t.Fatal("failed to match inflection")
	}
	p := l.patch(n, "[sound:clip.mp3]")
	if len(p) != 3 || strings.Contains(p["Sentence"], "[sound:") || !strings.Contains(p["SentenceFurigana"], "<rt>やす</rt>") || p["ExpressionAudio"] != "" || !strings.Contains(p["Sentence"], "&lt;b&gt;") {
		t.Fatal("unsafe sentence expansion", p)
	}
	direct := lookup{surface: "休んで", source: library.Source{Text: "少し休んで。", Whole: true}}
	if matches := bestMatches([]lookup{l, direct}, n); len(matches) != 1 || matches[0] != direct {
		t.Error("whole match should win")
	}
	if clean("ﾔｽﾑ　") != "ヤスム" {
		t.Error("width normalization failed")
	}
	for _, mutate := range []func(*note){
		func(n *note) { n.Type.Name = "Other" }, func(n *note) { n.Tags = nil },
		func(n *note) { n.Fields["SentenceAudio"] = "existing" }, func(n *note) { n.Fields["Sentence"] = "休んで" },
		func(n *note) { n.Fields["Expression"] = "行く" },
	} {
		x := lapis()
		mutate(&x)
		if l.rank(x) != 0 {
			t.Error("unsafe match")
		}
	}
	// Compound suru/kuru verbs, irregular ii/yoi, katakana-hiragana, case-insensitive tag.
	for _, tc := range []struct{ expr, reading, surface string }{
		{"勉強する", "べんきょうする", "勉強した"},
		{"勉強する", "べんきょうする", "勉強して"},
		{"勉強する", "べんきょうする", "勉強される"},
		{"持ってくる", "もってくる", "持ってきた"},
		{"持って来る", "もってくる", "持って来た"},
		{"良い", "いい", "よかった"},
		{"休む", "やすむ", "ヤスンダ"},
	} {
		if !compatible(tc.expr, tc.reading, tc.surface) {
			t.Errorf("failed to match %s (%s) -> %s", tc.expr, tc.reading, tc.surface)
		}
	}
	upperTag := lapis()
	upperTag.Tags = []string{"Yomitan"}
	if l.rank(upperTag) == 0 {
		t.Error("case-insensitive yomitan tag should match")
	}
}

type sound []byte

func (s sound) Audio(library.Source) ([]byte, error) { return s, nil }

// Keep the session API in-process so synctest can control both the worker's
// retry timer and the simulated desktop clock. Real network I/O would prevent
// the test clock from advancing when the server is waiting for a connection.
type localRPC struct{ http.Handler }

func (rpc localRPC) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	rec := httptest.NewRecorder()
	rpc.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func TestBridgeRecoveryWithoutScanning(t *testing.T) {
	synctest.Test(t, checkBridgeRecovery)
}

func checkBridgeRecovery(t *testing.T) {
	dir := t.TempDir()
	key, tab, nonce := private.Token(16), private.Token(16), private.Token(16)
	profile := hash([]byte("demo"))
	clip := sound("test audio")
	var saves, stores atomic.Int32
	var committed atomic.Bool
	mock := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("unexpected Anki request")
			w.WriteHeader(401)
			return
		}
		var q struct {
			Method string
			Params struct {
				ID    string
				Patch struct{ Fields map[string]string }
			}
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			t.Error("invalid RPC")
			return
		}
		var result any
		switch q.Method {
		case "collection.get":
			result = object{"profile": "demo", "session": "a"}
		case "notes.get":
			n := lapis()
			n.ID = q.Params.ID
			if committed.Load() {
				n.Fields["SentenceAudio"] = "[sound:clip.mp3]"
			}
			result = n
		case "media.store":
			stores.Add(1)
			result = object{"operationId": "op"}
		case "operations.get":
			result = object{"session": "a", "state": "succeeded", "result": object{"sha256": hash(clip), "filename": "clip.mp3"}}
		case "notes.update":
			if len(q.Params.Patch.Fields) != 1 || q.Params.Patch.Fields["SentenceAudio"] != "[sound:clip.mp3]" {
				t.Error("unexpected patch")
			}
			saves.Add(1)
			committed.Store(true)
			w.WriteHeader(503) // lost acknowledgement after the note was saved
			return
		default:
			t.Error("unexpected method", q.Method)
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(object{"result": result})
	})
	c := NewClient(0, key)
	c.http.Transport = localRPC{mock}
	b, err := Open(dir, c, clip)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	now := time.Now().UnixMilli()
	exec := func(q string, v ...any) {
		t.Helper()
		if _, err := b.db.Exec(q, v...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO desktop VALUES(1,1,NULL,?)", profile)
	exec("INSERT INTO presence VALUES(1,1,?,?)", profile, now-41000)
	if b.Ready() {
		t.Fatal("accepted stale desktop heartbeat")
	}
	exec("UPDATE presence SET seen=?", now)
	if !b.Ready() {
		t.Fatal("desktop unavailable")
	}
	src := library.Source{Text: "少し休んで。", Whole: true}
	lookup, err := b.Begin(tab, "休んで", src)
	if err != nil {
		t.Fatal(err)
	}
	nid := time.Now().UnixMilli() + 1
	exec("INSERT INTO inbox(profile,nid,nonce,due) VALUES(?,?,?,?)", profile, nid, nonce, now)
	if b.Added(nid, "Bearer fake") != "" || b.Added(nid, "Bearer "+nonce) == "" {
		t.Fatal("callback auth failure")
	}
	synctest.Wait()
	if !committed.Load() || stores.Load() != 1 || saves.Load() != 1 {
		t.Fatal("missing initial write")
	}
	// An apparently future heartbeat, e.g. after a wall-clock correction,
	// must suspend recovery until the desktop reports a fresh timestamp.
	exec("UPDATE presence SET seen=?", now+38000)
	time.Sleep(400 * time.Millisecond)
	synctest.Wait()
	receipts, _, pending, err := b.snapshot(t.Context(), tab, 0)
	if err != nil || b.Ready() || !pending || len(receipts) != 0 {
		t.Fatal("accepted a future heartbeat or lost the pending event", err)
	}
	exec("UPDATE presence SET seen=?", time.Now().UnixMilli())
	time.Sleep(time.Second)
	synctest.Wait()
	receipts, _, pending, err = b.snapshot(t.Context(), tab, 0)
	if err != nil || pending || len(receipts) != 1 {
		t.Fatal("event not recovered", err)
	}
	r := receipts[0]
	if r.Status != "attached" || r.Token != lookup["token"] || r.ID != nid || r.Word != "休む" || saves.Load() != 1 || stores.Load() != 1 {
		t.Fatal("unexpected receipt or duplicate write", r)
	}
	if b.Added(nid, "Bearer "+nonce) != "duplicate" {
		t.Error("replay accepted")
	}
}
