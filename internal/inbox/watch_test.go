package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"karasu/internal/caption"
	"karasu/internal/library"
	"karasu/internal/private"
)

const subtitle = "1\n00:00:00,000 --> 00:00:01,000\n元気です。\n"

type fixture struct {
	dir, out string
	*Watcher
	t   *testing.T
	now time.Time
}

func setup(t *testing.T, proc library.Processor) *fixture {
	t.Helper()
	dir, out := filepath.Join(t.TempDir(), "inbox"), filepath.Join(t.TempDir(), "processed")
	s, err := library.Open(out, proc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	w, err := openDir(dir, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return &fixture{dir, out, w, t, time.Now()}
}
func (f *fixture) put(name, data string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(data), 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) tick(d time.Duration) {
	f.now = f.now.Add(d)
	f.scan(context.Background(), f.now, false)
}
func (f *fixture) list(n int) []library.Summary {
	f.t.Helper()
	items, err := f.lib.List()
	if err != nil || len(items) != n {
		f.t.Fatalf("want %d lessons, got %d, err=%v, inbox=%+v", n, len(items), err, f.Status())
	}
	return items
}

func TestStabilityIsolationAndSource(t *testing.T) {
	f := setup(t, nil)
	if w, err := Open(f.dir, f.lib); err == nil {
		w.Close()
		t.Fatal("duplicate watcher")
	}
	f.put(".hidden.srt", subtitle)
	f.put("video.mp4.part", "")
	f.put("partial.tmp.vtt", subtitle)
	f.put("untouched.json", subtitle)
	if err := os.Mkdir(filepath.Join(f.dir, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}
	f.put("subdir/ignored.vtt", subtitle)
	if err := os.Symlink(filepath.Join(f.dir, "untouched.json"), filepath.Join(f.dir, "ignored.srt")); err != nil {
		t.Fatal(err)
	}
	f.put("散歩.SRT", subtitle)
	f.tick(0)
	if s := f.Status(); len(s.Items) != 1 || s.Items[0].State != "waiting" {
		t.Fatal(s)
	}
	f.tick(settle - time.Millisecond)
	f.list(0)
	f.put("散歩.SRT", subtitle+"\n")
	f.tick(time.Second)
	f.list(0)
	f.tick(settle)
	item := f.list(1)[0]
	if item.Title != "散歩" || item.State != "ready" || item.Count != 1 {
		t.Fatal(item)
	}
	if data, err := os.ReadFile(filepath.Join(f.out, item.ID, "sidecar.srt")); err != nil || string(data) != subtitle+"\n" {
		t.Fatal("original lost", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "散歩.SRT")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("not consumed")
	}
	f.tick(settle)
	f.list(1)
	data, _ := json.Marshal(item)
	if strings.Contains(string(data), "receipts") || strings.Contains(string(data), f.dir) {
		t.Fatal("private marker exposed")
	}
}

func TestInvalidAndConflictingGroups(t *testing.T) {
	f := setup(t, nil)
	f.put("bad.vtt", "invalid")
	f.put("pair.mkv", "clip")
	f.put("pair.srt", subtitle)
	f.put("duplicate.srt", subtitle)
	f.put("duplicate.vtt", subtitle)
	f.put("late.srt", subtitle)
	f.put("late.mp4.crdownload", "busy")
	f.put("empty.srt", "")
	f.tick(0)
	f.tick(settle)
	f.list(0)
	if len(f.Status().Items) != 5 {
		t.Fatal(f.Status())
	}
	errorsSeen := 0
	for _, item := range f.Status().Items {
		if item.State == "error" {
			errorsSeen++
		}
		for _, name := range item.Names {
			if _, err := os.Stat(filepath.Join(f.dir, name)); err != nil {
				t.Fatal("original missing")
			}
		}
	}
	if errorsSeen != 4 {
		t.Fatal(f.Status())
	}
	f.put("bad.vtt", subtitle)
	if err := os.Remove(filepath.Join(f.dir, "duplicate.srt")); err != nil {
		t.Fatal(err)
	}
	f.tick(settle)
	f.list(0)
	f.tick(settle)
	f.list(2)
	if dirs, _ := filepath.Glob(filepath.Join(f.out, ".import-*")); len(dirs) != 0 {
		t.Fatal("scratch not cleaned up")
	}
}

func TestChangedAfterScan(t *testing.T) {
	f := setup(t, nil)
	f.put("travel.srt", subtitle)
	groups, err := f.collect()
	if err != nil || len(groups) != 1 {
		t.Fatal(err)
	}
	p := groups[0].parts[0]
	f.put("replacement.tmp", strings.ReplaceAll(subtitle, "元気", "天気"))
	if err = os.Chtimes(filepath.Join(f.dir, "replacement.tmp"), p.info.ModTime(), p.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(f.dir, "replacement.tmp"), filepath.Join(f.dir, p.name)); err != nil {
		t.Fatal(err)
	}
	if err = f.importGroup(context.Background(), groups[0]); err != changed {
		t.Fatal("copied replacement", err)
	}
	if err = f.consume(p); err != changed {
		t.Fatal("removed replacement", err)
	}
	if _, err = os.Stat(filepath.Join(f.dir, p.name)); err != nil {
		t.Fatal(err)
	}
	f.list(0)
}

func TestRestartBetweenPublishAndCleanup(t *testing.T) {
	f := setup(t, nil)
	f.put("study.srt", subtitle)
	groups, _ := f.collect()
	in := library.Import{Title: "study", Mode: "subtitles", Subtitles: []byte(subtitle), Receipts: []string{groups[0].parts[0].key}}
	dir, err := f.lib.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	in.Dir = dir
	id, err := f.lib.Import(in)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.lib.MoveToTrash(id, "study"); err != nil {
		t.Fatal(err)
	}
	f.Watcher.Close()
	f.lib.Close()
	lib, err := library.Open(f.out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	w, err := openDir(f.dir, lib)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.scan(context.Background(), f.now, false)
	w.scan(context.Background(), f.now.Add(settle), true)
	if got := w.Status().Items; len(got) != 1 || got[0].Message != string(library.AlreadyReceived) {
		t.Fatal(got)
	}
	if active, _ := lib.List(); len(active) != 0 {
		t.Fatal("duplicate after restart")
	}
	if err = lib.Restore(id, "study"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(f.dir, "study.srt")); err != nil {
		t.Fatal("residual original should be preserved")
	}
}

type processor struct {
	started chan library.Job
	finish  chan bool
}

func (p processor) Process(ctx context.Context, j library.Job, out string, report func(string)) (library.Result, error) {
	select {
	case p.started <- j:
	case <-ctx.Done():
		return library.Result{}, ctx.Err()
	}
	select {
	case ok := <-p.finish:
		if !ok {
			return library.Result{}, private.Problem("fixture error")
		}
	case <-ctx.Done():
		return library.Result{}, ctx.Err()
	}
	return library.Result{File: "source.mp4", Duration: 1, Tracks: []library.ResultTrack{{Name: "fixture", Rows: []caption.Row{{Text: "元気です。", End: 1}}}}}, nil
}

func TestVideoPairAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := processor{make(chan library.Job, 1), make(chan bool)}
		f := setup(t, p)
		f.put("daily.MP4", "original")
		f.tick(0)
		f.put("daily.vtt", subtitle)
		f.tick(settle)
		f.list(0)
		f.tick(settle)
		j := <-p.started
		if j.Mode != "auto" || j.URL != "" {
			t.Fatal("wrong worker mode")
		}
		if items := f.list(1); items[0].State != "working" {
			t.Fatal(items)
		}
		if err := f.lib.MoveToTrash(j.ID, "daily"); err != library.Working {
			t.Fatal("moved busy lesson", err)
		}
		if _, err := f.lib.Rename(j.ID, "bad", "daily"); err != library.Working {
			t.Fatal("renamed busy lesson", err)
		}
		for name, want := range map[string]string{"source.mp4": "original", "sidecar.vtt": subtitle} {
			if b, err := os.ReadFile(filepath.Join(j.Dir, name)); err != nil || string(b) != want {
				t.Fatal("missing original", name)
			}
		}
		if files, _ := os.ReadDir(f.dir); len(files) != 0 {
			t.Fatal("not consumed as pair")
		}
		p.finish <- false
		synctest.Wait()
		if items := f.list(1); items[0].State != "error" {
			t.Fatal("failure not visible")
		}
		if err := f.lib.Retry(j.ID, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		if j2 := <-p.started; j2.ID != j.ID {
			t.Fatal("new lesson created")
		}
		p.finish <- true
		synctest.Wait()
		if items := f.list(1); items[0].State != "ready" || items[0].Count != 1 {
			t.Fatal(items)
		}
	})
}

func TestBackgroundLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := library.New(t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		dir := filepath.Join(t.TempDir(), "inbox")
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "lesson.srt"), []byte(subtitle), 0600); err != nil {
			t.Fatal(err)
		}
		w, err := Open(dir, s)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		time.Sleep(settle + interval)
		synctest.Wait()
		if items, _ := s.List(); len(items) != 1 {
			t.Fatal("startup scan failed", w.Status())
		}
		if err = os.WriteFile(filepath.Join(dir, "lesson.srt"), []byte(subtitle), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(settle + 2*interval)
		synctest.Wait()
		if items, _ := s.List(); len(items) != 2 {
			t.Fatal("continuous scan failed", w.Status())
		}
	})
}

func TestInterruptedIntakeResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := processor{make(chan library.Job, 1), make(chan bool)}
		f := setup(t, p)
		f.put("restart.mp4", "original")
		f.tick(0)
		f.tick(settle)
		id := (<-p.started).ID
		f.Watcher.Close()
		f.lib.Close()
		reopened, err := library.Open(f.out, p)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		synctest.Wait()
		select {
		case j := <-p.started:
			if j.ID != id {
				t.Fatal("changed id on restart")
			}
		default:
			t.Fatal("job not resumed")
		}
		p.finish <- true
		synctest.Wait()
		if got, err := reopened.Detail(id); err != nil || got.State != "ready" {
			t.Fatal("resume failed", err)
		}
	})
}
