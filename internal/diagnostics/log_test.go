package diagnostics

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"karasu/internal/private"
)

func TestConcurrentRing(t *testing.T) {
	l := New(nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				l.Record(Ready, "", time.Time{})
				_ = l.Snapshot()
			}
		})
	}
	wg.Wait()
	rows := l.Snapshot()
	if len(rows) != Limit {
		t.Fatal(len(rows))
	}
	for i, e := range rows {
		if e.Seq != uint64(800-i) {
			t.Fatal(i, e)
		}
	}
	rows[0].Message = "mutated"
	if l.Snapshot()[0].Message == "mutated" {
		t.Fatal("snapshot aliases ring")
	}
}

func TestBoundaries(t *testing.T) {
	var out bytes.Buffer
	logs := New(&out)
	const id = "0123456789ab"
	const sensitive = "private-token"
	logs.Failed(errors.New(sensitive), VideoFailed, sensitive, time.Now())
	fault := Failure{Kind: Reset, Exit: 1, HTTP: 403}
	logs.Failed(fault, VideoFailed, id, time.Now())
	rows := logs.Snapshot()
	b, _ := json.Marshal(rows)
	if strings.Contains(out.String(), id) || strings.Contains(out.String(), sensitive) || bytes.Contains(b, []byte(sensitive)) {
		t.Fatal("leak")
	}
	if rows[0].Message != private.Message(fault) || rows[0].Lesson != id || rows[0].Exit != 1 || rows[0].HTTP != 403 || rows[0].Millis == 0 || rows[1].Code != "video.failed" {
		t.Fatal(rows)
	}
	if !strings.Contains(out.String(), "network.reset") {
		t.Fatal("missing docker event")
	}
}
