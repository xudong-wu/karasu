package library

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"karasu/internal/caption"
	"karasu/internal/private"
)

func sample(t *testing.T) (*Store, string) {
	t.Helper()
	s, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	scratch, err := s.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	sub := "1\n00:00:00,000 --> 00:00:01,000\n今日は\n\n2\n00:00:01,050 --> 00:00:03,000\n晴れだ。\n"
	id, err := s.Import(Import{Dir: scratch, Mode: "subtitles", Title: "day", Subtitles: []byte(sub)})
	if err != nil {
		t.Fatal(err)
	}
	return s, id
}
func TestTracksAreIndependent(t *testing.T) {
	s, id := sample(t)
	if err := s.Track(id, "1", true, nil); err != nil {
		t.Fatal(err)
	}
	d, err := s.Detail(id)
	if err != nil || d.Track != "2" || d.Count != 1 || d.Rows[0].Text != "今日は晴れだ。" {
		t.Fatal("grouping", err)
	}
	text := "今日は晴れです。"
	a, b := .15, 2.9
	if _, err = s.Edit(id, 0, Edit{Track: "1", Text: &text, Start: &a, End: &b}); err != Stale {
		t.Error("wrong track updated")
	}
	if _, err = s.Edit(id, 0, Edit{Track: "2", Text: &text, Start: &a, End: &b}); err != nil {
		t.Fatal(err)
	}
	if err := s.Track(id, "1", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, v, err := s.Export(id, "1", "txt"); err != nil || v != "今日は\n晴れだ。\n" {
		t.Fatal("source overwritten", err)
	}
	if err := s.Track(id, "1", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, v, err := s.Export(id, "2", "srt"); err != nil || !strings.Contains(v, text) {
		t.Fatal("sentence edits lost", err)
	}
	if _, err := s.Segment(id, Segment{Track: "2"}); err == nil {
		t.Error("clip possible in transcript-only mode")
	}
	for _, invalid := range []string{"", id + "/..", "../" + id, strings.Repeat("a", 13)} {
		if _, err := s.Detail(invalid); err != Missing {
			t.Error("invalid id accepted")
		}
	}
}
func TestAudioUsesOnlyOriginalFrames(t *testing.T) {
	s, id := sample(t)
	e, err := s.read(id)
	if err != nil {
		t.Fatal(err)
	}
	e.Audio = true
	if err := s.save(e); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.folder(id), "voice.mp3")
	raw := make([]byte, 288*125)
	for i := range raw {
		raw[i] = byte(i / 288)
	}
	if err := private.Write(path, raw); err != nil {
		t.Fatal(err)
	}
	src, err := s.Segment(id, Segment{Track: "1", Index: 1, Pre: .09, Post: 2})
	if err != nil {
		t.Fatal(err)
	}
	if src.Start != .96 && (src.Start < .959 || src.Start > .961) || src.End != 3 {
		t.Error("invalid crop", src)
	}
	got, err := s.Audio(src)
	if err != nil || !bytes.Equal(got, raw[288*40:]) {
		t.Fatal("incorrect CBR frames", len(got), err)
	}
	src.Mtime--
	if _, err := s.Audio(src); err != Stale {
		t.Error("accepted replacement audio")
	}
}
func TestInterruptedJobCanBeRetried(t *testing.T) {
	dir := t.TempDir()
	id := "aaaabbbbcccc"
	folder := filepath.Join(dir, "library", id)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := private.Save(filepath.Join(folder, "meta.json"), entry{Summary: Summary{ID: id, State: "working", Mode: "auto"}}); err != nil {
		t.Fatal(err)
	}
	s, err := New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err := s.Detail(id)
	if err != nil || d.State != "error" || d.Message == "" {
		t.Error("job remained stuck after restart")
	}
}

func TestAudioAfterFourHours(t *testing.T) {
	const start = 5 * 3600
	if !validClip(start, start+4) || validClip(start, start+91) || validClip(-1, 1) {
		t.Fatal("clip length must be independent of position")
	}
	s, id := sample(t)
	e, err := s.read(id)
	if err != nil {
		t.Fatal(err)
	}
	e.Audio = true
	e.Duration = start + 4
	if err = s.save(e); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.folder(id), "voice.mp3")
	// Sparse test file positions the last few frames without encoding a film.
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(int64(start+4) * 12000); err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	src := Source{Key: id, Mtime: st.ModTime().UnixNano(), Start: start, End: start + 2}
	if data, err := s.Audio(src); err != nil || len(data) != 84*288 {
		t.Fatalf("late clip %d %v", len(data), err)
	}
	src.End = start + 5
	if _, err := s.Audio(src); err != Missing {
		t.Fatal("beyond lesson duration", err)
	}
}

func TestTrackImportOnFailedZeroDurationLessonAndScratchCleanup(t *testing.T) {
	dir := t.TempDir()
	libRoot := filepath.Join(dir, "library")
	id := "ddddeeeeffff"
	folder := filepath.Join(libRoot, id)
	if err := os.MkdirAll(filepath.Join(folder, ".job-0123456789abcdef0123-123"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(libRoot, ".import-stale"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := private.Save(filepath.Join(folder, "meta.json"), entry{Summary: Summary{ID: id, Title: "Failed", State: "error", Mode: "auto"}}); err != nil {
		t.Fatal(err)
	}
	s, err := New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(filepath.Join(libRoot, ".import-stale")); !os.IsNotExist(err) {
		t.Error("orphaned .import-* dir not cleaned on recovery")
	}
	if _, err := os.Stat(filepath.Join(folder, ".job-0123456789abcdef0123-123")); !os.IsNotExist(err) {
		t.Error("orphaned .job-* dir not cleaned on recovery")
	}
	sub := []byte("1\n00:00:01,000 --> 00:00:04,500\nテストです。\n")
	if err := s.Track(id, "", false, sub); err != nil {
		t.Fatalf("failed to import manual subtitles into failed lesson: %v", err)
	}
	d, err := s.Detail(id)
	if err != nil || d.State != "ready" || d.Duration != 4.5 || len(d.Rows) != 1 {
		t.Fatalf("unexpected lesson after manual subtitle import: %+v %v", d, err)
	}
}

func TestSaveDerivedTrackAndScreenHints(t *testing.T) {
	s, id := sample(t)
	screens := []ScreenHint{{Start: 0, End: 1.5, Lines: []string{"今日は晴れだ。"}}}
	if err := private.Save(filepath.Join(s.folder(id), "screens.json"), screens); err != nil {
		t.Fatal(err)
	}
	gotHints := s.ScreenHints(id)
	if len(gotHints) != 1 || len(gotHints[0].Lines) != 1 || gotHints[0].Lines[0] != "今日は晴れだ。" {
		t.Fatalf("unexpected screen hints: %+v", gotHints)
	}

	orig, err := s.Transcript(id, "1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveDerivedTrack(id, "99", "AI 校对", orig); err != Stale {
		t.Fatalf("expected Stale for wrong source track, got %v", err)
	}
	edited := append([]caption.Row(nil), orig...)
	edited[1].Text = "晴れです。"
	newID, err := s.SaveDerivedTrack(id, "1", "AI 校对", edited)
	if err != nil || newID != "2" {
		t.Fatalf("SaveDerivedTrack failed: %q %v", newID, err)
	}
	d, err := s.Detail(id)
	if err != nil || d.Track != "2" || d.Source != "AI 校对" || d.Rows[1].Text != "晴れです。" {
		t.Fatalf("unexpected detail after derived track: %+v %v", d, err)
	}
	// Derived track stays independent of sentence grouping: grouping track 2 creates track 3.
	if err := s.Track(id, "2", true, nil); err != nil {
		t.Fatalf("sentence grouping on derived track failed: %v", err)
	}
	d, err = s.Detail(id)
	if err != nil || d.Track != "3" || len(d.Rows) != 1 || d.Rows[0].Text != "今日は晴れです。" {
		t.Fatalf("unexpected sentence-grouped derived track: %+v %v", d, err)
	}
	// Original track 1 remains untouched.
	if err := s.Track(id, "1", false, nil); err != nil {
		t.Fatal(err)
	}
	rows1, err := s.Transcript(id, "1")
	if err != nil || rows1[1].Text != "晴れだ。" {
		t.Fatalf("original track mutated: %+v %v", rows1, err)
	}
}
