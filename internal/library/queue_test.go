package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"karasu/internal/caption"
	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/private"
)

type jobProbe struct {
	started chan Job
	result  chan error
}

func probe() jobProbe { return jobProbe{make(chan Job, 100), make(chan error, 100)} }
func (p jobProbe) Process(ctx context.Context, j Job, dir string, progress func(string)) (Result, error) {
	p.started <- j
	progress("progress")
	r := Result{Duration: 10, File: "source.mp4", Audio: true, Tracks: []ResultTrack{{Name: "mock", Rows: []caption.Row{{Text: "こんにちは", Start: 1, End: 2}}}}}
	select {
	case <-ctx.Done():
		// Deliberately return a successful job to exercise commit fences.
		return r, nil
	case err := <-p.result:
		return r, err
	}
}
func settings(t *testing.T, workers, queue int) *config.Processing {
	t.Helper()
	l := config.Defaults()
	l.Workers = workers
	l.Queue = queue
	l.Delay = 2
	p, err := config.NewProcessing(t.TempDir(), l)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func libraryFor(t *testing.T, root string, p jobProbe, c *config.Processing) *Store {
	t.Helper()
	s, err := OpenConfigured(filepath.Join(root, "lessons"), p, diagnostics.New(nil), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}
func upload(t *testing.T, s *Store, title string) (string, error) {
	t.Helper()
	dir, err := s.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	if err = private.Write(filepath.Join(dir, "source.mp4"), []byte("original")); err != nil {
		t.Fatal(err)
	}
	return s.Import(Import{Title: title, Mode: "auto", Dir: dir})
}
func mustUpload(t *testing.T, s *Store, title string) string {
	t.Helper()
	id, err := upload(t, s, title)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func TestQueueParallelLimitCancelAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := probe()
		s := libraryFor(t, t.TempDir(), p, settings(t, 2, 1))
		a := mustUpload(t, s, "a")
		b := mustUpload(t, s, "b")
		synctest.Wait()
		runs := map[string]Job{}
		for range 2 {
			j := <-p.started
			runs[j.ID] = j
		}
		if runs[a].RunID == "" || runs[b].RunID == "" {
			t.Fatal("parallel workers not started")
		}
		c := mustUpload(t, s, "c")
		if _, err := upload(t, s, "d"); !errors.Is(err, Working) {
			t.Fatal(err)
		}
		if q := s.Queue(); q.Running != 2 || q.Waiting != 1 || !s.QueueFull() {
			t.Fatal(q)
		}
		if err := s.Cancel(c, "stale"); !errors.Is(err, Changed) {
			t.Fatal(err)
		}
		cur, _ := s.Summary(c)
		if err := s.Cancel(c, cur.JobID); err != nil {
			t.Fatal(err)
		}
		if s.QueueFull() {
			t.Fatal("slot not released")
		}
		if err := s.Cancel(a, runs[a].RunID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, id := range []string{a, c} {
			d, err := s.Detail(id)
			if err != nil || d.State != "cancelled" || len(d.Tracks) > 0 {
				t.Fatal(d, err)
			}
			if data, err := os.ReadFile(filepath.Join(s.folder(id), "source.mp4")); err != nil || string(data) != "original" {
				t.Fatal(err)
			}
		}
		if err := s.Retry(a, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		again := <-p.started
		if again.ID != a || again.RunID == runs[a].RunID {
			t.Fatal("stale generation")
		}
		if err := s.Cancel(a, runs[a].RunID); err != Changed {
			t.Fatal("stale cancel", err)
		}
		p.result <- nil
		p.result <- nil
		synctest.Wait()
		if q := s.Queue(); q.Waiting != 0 || q.Running != 0 {
			t.Fatal(q)
		}
		d, _ := s.Detail(a)
		if d.State != "ready" || d.Track != "1" {
			t.Fatal(d)
		}
		if err := s.Retry(a, "speech", nil, nil); err != nil {
			t.Fatal(err)
		}
		run := <-p.started
		if err := s.Cancel(a, run.RunID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		d, _ = s.Detail(a)
		if d.Count != 1 || d.Track != "1" || d.State != "cancelled" || !d.Playable {
			t.Fatal(d)
		}
	})
}
func TestQueueRestartIncludesUploadsLinksAndExplicitReprocess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := probe()
		dir := t.TempDir()
		c := settings(t, 1, 6)
		s := libraryFor(t, dir, p, c)
		a := mustUpload(t, s, "first")
		<-p.started
		p.result <- nil
		synctest.Wait()
		if err := s.Retry(a, "speech", nil, nil); err != nil {
			t.Fatal(err)
		}
		first := <-p.started
		time.Sleep(time.Millisecond)
		b := mustUpload(t, s, "second")
		time.Sleep(time.Millisecond)
		u, _ := s.Scratch()
		url := "https://example.org/foo?token=do-not-include"
		id, err := s.Import(Import{Dir: u, URL: url, Mode: "auto"})
		if err != nil {
			t.Fatal(err)
		}
		page, _ := s.Page(Query{Limit: 10})
		data, _ := json.Marshal(page)
		if strings.Contains(string(data), "do-not-include") {
			t.Fatal("queue leaked signed URL")
		}
		s.Close()
		changed := c.Current()
		changed.FPS = 9
		if _, err = c.Save(changed, c.Snapshot().Revision); err != nil {
			t.Fatal(err)
		}
		s = libraryFor(t, dir, p, c)
		for _, target := range []string{a, b, id} {
			j := <-p.started
			if j.ID != target || j.Settings.FPS != 5 || j.ID == a && (!j.HasTracks || j.RunID != first.RunID || j.Mode != "speech") || j.ID == id && j.URL != url {
				t.Fatal("lost job details", target)
			}
			p.result <- nil
			synctest.Wait()
		}
		if d, _ := s.Detail(a); d.Count != 1 || len(d.Tracks) != 2 {
			t.Fatal(d)
		}
		if e, _ := s.read(id); e.URL != "" || e.Recognition != nil || e.JobID != "" {
			t.Fatal("completed job retained request data")
		}
		s.Close()
		s = libraryFor(t, dir, p, c)
		synctest.Wait()
		if len(p.started) != 0 {
			t.Fatal("completed work replayed")
		}
	})
}
func TestTransientBackoffRecoveryAndMaximum(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := probe()
		dir := t.TempDir()
		c := settings(t, 1, 4)
		s := libraryFor(t, dir, p, c)
		transient := diagnostics.Failure{Kind: diagnostics.HTTPError, HTTP: 503}
		id := mustUpload(t, s, "failure")
		<-p.started
		p.result <- transient
		synctest.Wait()
		if q := s.Queue(); q.Running != 0 || q.Delayed != 1 {
			t.Fatal(q)
		}
		other := mustUpload(t, s, "other")
		if j := <-p.started; j.ID != other {
			t.Fatal("delayed job blocked unrelated work")
		}
		p.result <- diagnostics.Failure{Kind: diagnostics.Denied, HTTP: 403}
		synctest.Wait()
		if d, _ := s.Detail(other); d.State != "error" {
			t.Fatal("permanent failure retried")
		}
		s.Close()
		s = libraryFor(t, dir, p, c)
		for _, delay := range []time.Duration{2 * time.Second, 4 * time.Second} {
			time.Sleep(delay - time.Millisecond)
			synctest.Wait()
			if len(p.started) != 0 {
				t.Fatal("backoff too short")
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if len(p.started) != 1 || (<-p.started).ID != id {
				t.Fatal("no retry")
			}
			p.result <- transient
			synctest.Wait()
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(p.started) != 0 {
			t.Fatal("retry loop")
		}
		if d, _ := s.Detail(id); d.State != "error" || d.JobID != "" {
			t.Fatal(d)
		}
	})
}
func TestIndexSearchPagesAndRebuild(t *testing.T) {
	s, id := sample(t)
	other, err := s.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Import(Import{Dir: other, Title: "A_% 日本語", Mode: "subtitles", Subtitles: []byte("1\n00:00:00,000 --> 00:00:01,000\n例です。")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Page(Query{Search: "a_%", Limit: 1, Active: id, Offset: 300})
	if err != nil || len(p.Items) != 1 || p.Items[0].ID != b || p.Active == nil || p.Active.ID != id || p.Total != 1 || p.Lessons != 2 || p.Bytes <= 0 || p.Offset != 0 {
		t.Fatal(p, err)
	}
	if _, err = s.Rename(b, "new", "A_% 日本語"); err != nil {
		t.Fatal(err)
	}
	if err = s.MoveToTrash(b, "new"); err != nil {
		t.Fatal(err)
	}
	p, err = s.Page(Query{Trash: true, Limit: 1, Search: "NEW"})
	if err != nil || p.Total != 1 || p.Lessons != 1 || p.Trash != 1 || p.Items[0].Title != "new" {
		t.Fatal(p, err)
	}
	if err = s.Restore(b, "new"); err != nil {
		t.Fatal(err)
	}
	root := s.root
	s.Close()
	reopened, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	p, err = reopened.Page(Query{Limit: 1})
	next, _ := reopened.Page(Query{Limit: 1, Offset: 1})
	if err != nil || len(p.Items) != 1 || len(next.Items) != 1 || p.Items[0].ID == next.Items[0].ID || next.Total != 2 {
		t.Fatal(err)
	}
	for _, q := range []Query{{Limit: 0}, {Limit: 101}, {Offset: -1, Limit: 2}, {Limit: 1, Active: "../"}} {
		if _, err := reopened.Page(q); err == nil {
			t.Fatal("invalid arguments accepted")
		}
	}
}
func BenchmarkShelf10K(b *testing.B) {
	s, err := New(b.TempDir(), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := range 10000 {
		id := fmt.Sprintf("%012x", i)
		e := entry{Summary: Summary{ID: id, Created: float64(i), Title: fmt.Sprintf("日本語の授業 %d", i), State: "ready"}}
		if err = s.index(e, false); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for b.Loop() {
		p, err := s.Page(Query{Limit: 30, Offset: 120})
		if err != nil || p.Total != 10000 || len(p.Items) != 30 {
			b.Fatal(err)
		}
	}
}

func TestRegionCacheIsLocalAndOptional(t *testing.T) {
	s, _ := sample(t)
	prefs := config.Standard()
	prefs.Top, prefs.Bottom = 9, 30
	e := entry{Summary: Summary{ID: "000000000001", Mode: "speech"}, Recognition: &prefs}
	auto := s.job(e)
	if auto.Box[1] != .09 || auto.Box[3] != .30 || auto.Regions != nil {
		t.Fatal(auto)
	}
	e.File = "source.mp4"
	e.Regions = [][]float64{{0, .07, 1, .21}, {0, .73, 1, .96}}
	e.RegionLimit, e.RegionSamples = prefs.Regions, prefs.MinSamples
	if j := s.job(e); len(j.Regions) != 2 {
		t.Fatal("missing cached regions", j)
	}
	prefs.Reuse = false
	if s.job(e).Regions != nil {
		t.Fatal("cache forced on")
	}
	prefs.Reuse = true
	prefs.MinSamples++
	if s.job(e).Regions != nil {
		t.Fatal("cache reused after sample setting changed")
	}
	prefs.MinSamples--
	prefs.Regions = 1
	if s.job(e).Regions != nil {
		t.Fatal("cache reused after limit changed")
	}
}

func TestManualRescanIsStagedAndKeepsEarlierProof(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := probe()
		c := settings(t, 1, 2)
		s := libraryFor(t, t.TempDir(), p, c)
		id := mustUpload(t, s, "rescan")
		<-p.started
		p.result <- nil
		synctest.Wait()
		// Simulate a previous release with one shared crop and no row boxes.
		old := []float64{0, .7, 1, .9}
		crop := []float64{0, .1, 1, .2}
		e, err := s.read(id)
		if err != nil {
			t.Fatal(err)
		}
		e.Box, e.Regions = old, [][]float64{old}
		e.RegionSamples, e.RegionLimit = c.Current().MinSamples, c.Current().Regions
		e.Tracks[0].Box = nil
		frame := 1.5
		if err = private.Save(s.trackFile(id, "1"), []caption.Row{{Text: "こんにちは", Start: 1, End: 2, Frame: &frame}}); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		err = s.save(e)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		bright := false
		if err = s.Retry(id, "", crop, &bright); err != nil {
			t.Fatal(err)
		}
		first := <-p.started
		if !slices.Equal(first.Box, crop) || first.Bright || first.Mode != "ocr" || first.Regions != nil {
			t.Fatal(first)
		}
		if err = s.Cancel(id, first.RunID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		d, err := s.Detail(id)
		if err != nil || !slices.Equal(d.Box, old) || d.Mode != "auto" || len(d.Regions) != 1 {
			t.Fatal(d, err)
		}
		if err = s.Retry(id, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		next := <-p.started
		if !slices.Equal(next.Box, crop) || next.Bright || next.Mode != "ocr" {
			t.Fatal(next)
		}
		p.result <- nil
		synctest.Wait()
		d, err = s.Detail(id)
		if err != nil || d.Mode != "ocr" || !slices.Equal(d.Box, crop) || d.Track != "2" {
			t.Fatal(d, err)
		}
		if err = s.Track(id, "1", false, nil); err != nil {
			t.Fatal(err)
		}
		d, err = s.Detail(id)
		if err != nil || len(d.Rows) != 1 || !slices.Equal(d.Rows[0].Box, old) {
			t.Fatal(d, err)
		}
		pref := c.Current()
		pref.Reuse, pref.Top, pref.Bottom = false, 25, 55
		if _, err = c.Save(pref, c.Snapshot().Revision); err != nil {
			t.Fatal(err)
		}
		if err = s.Retry(id, "speech", nil, nil); err != nil {
			t.Fatal(err)
		}
		fresh := <-p.started
		if fresh.Regions != nil || !slices.Equal(fresh.Box, []float64{0, .25, 1, .55}) {
			t.Fatal(fresh)
		}
		p.result <- nil
		synctest.Wait()
		e, err = s.read(id)
		if err != nil || e.Rescan != nil || !slices.Equal(e.Box, crop) || len(e.Regions) != 1 || e.Bright == nil || *e.Bright {
			t.Fatal("speech-only job changed OCR settings", err)
		}
		if err = s.Retry(id, "combined", nil, nil); err != nil {
			t.Fatal(err)
		}
		if j := <-p.started; j.Mode != "combined" || j.Regions != nil {
			t.Fatal(j)
		}
		p.result <- nil
		synctest.Wait()
		e, err = s.read(id)
		if err != nil || e.Rescan != nil || len(e.Regions) != 0 {
			t.Fatal("stale scan settings", err)
		}
	})
}

func TestQueueHoldsWorkWhenInferenceDestinationChanges(t *testing.T) {
	t.Setenv("KARASU_OCR_URL", "https://example.invalid/v1")
	t.Setenv("KARASU_OCR_MODEL", "test-vision-model")
	limits, err := config.Resources()
	if err != nil || limits.Route() == "" {
		t.Fatal(err)
	}
	external, err := config.NewProcessing(t.TempDir(), limits)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		p, dir := probe(), t.TempDir()
		s := libraryFor(t, dir, p, settings(t, 1, 3))
		first := mustUpload(t, s, "first")
		<-p.started
		second := mustUpload(t, s, "second")
		s.Close()
		s = libraryFor(t, dir, p, external)
		synctest.Wait()
		if len(p.started) != 0 {
			t.Fatal("sent offline uploads to a new external destination")
		}
		for _, id := range []string{first, second} {
			e, err := s.read(id)
			if err != nil || e.State != "error" || e.JobID != "" || !strings.Contains(e.Message, "识别服务") {
				t.Fatal(e.State, err)
			}
		}
		if err := s.Retry(first, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		if j := <-p.started; j.ID != first || j.Limits.OCRDevice != "remote" {
			t.Fatal("retry")
		}
		e, err := s.read(first)
		raw, _ := json.Marshal(e)
		if err != nil || e.Route != limits.Route() || strings.Contains(string(raw), "example.invalid") || strings.Contains(string(raw), "test-vision-model") {
			t.Fatal("unsafe queued metadata")
		}
		s.Close()
		s = libraryFor(t, dir, p, external)
		if j := <-p.started; j.ID != first {
			t.Fatal("same-route job lost on restart")
		}
		p.result <- nil
		synctest.Wait()
	})
}

func TestCleanupTargetsOnlyScratchJobs(t *testing.T) {
	s, id := sample(t)
	base := s.folder(id)
	target1 := ".job-" + private.Token(10) + "-1234"
	target2 := ".job-" + private.Token(10) + "-123"
	keep := []string{".job-" + private.Token(10) + "-draft", "source.mp4"}
	for _, name := range append(keep, target1, target2) {
		if err := os.Mkdir(filepath.Join(base, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeScratchJobs(base); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{target1, target2} {
		if _, err := os.Stat(filepath.Join(base, target)); !os.IsNotExist(err) {
			t.Fatal("stale scratch remains:", target)
		}
	}
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(base, name)); err != nil {
			t.Fatal(name, err)
		}
	}
}
