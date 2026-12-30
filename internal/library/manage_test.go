package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLessonManagement(t *testing.T) {
	s, id := sample(t)
	if other, err := Open(s.root, nil); err == nil {
		other.Close()
		t.Fatal("two services acquired the same media folder")
	}
	star := true
	if _, err := s.Edit(id, 1, Edit{Track: "1", Star: &star}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", " ", "..", "../other", "a\\b", "x\ny", strings.Repeat("あ", 201)} {
		if _, err := s.Rename(id, v, "day"); err == nil {
			t.Errorf("invalid title %q", v)
		}
	}
	const next = "第一話 · 雨"
	item, err := s.Rename(id, "  "+next+" ", "day")
	if err != nil || item.Title != next || item.ID != id {
		t.Fatal("rename", err)
	}
	if _, err := s.Rename(id, "stale", "day"); err != Changed {
		t.Fatal("stale rename", err)
	}
	if err = s.MoveToTrash(id, "day"); err != Changed {
		t.Fatal("stale delete", err)
	}
	if err = s.Purge(id, next); err != Missing {
		t.Fatal("purged active lesson")
	}
	if err = s.MoveToTrash(id, next); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Detail(id); err != Missing {
		t.Fatal("archived lesson visible")
	}
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatal("list", err)
	}
	if list, err := s.TrashList(); err != nil || len(list) != 1 || list[0].Title != next {
		t.Fatal("trash", err)
	}
	if err = os.Mkdir(s.folder(id), 0700); err != nil {
		t.Fatal(err)
	}
	if err = s.Restore(id, next); err != Changed {
		t.Fatal("overwrote existing folder")
	}
	if err = os.Remove(s.folder(id)); err != nil {
		t.Fatal(err)
	}
	if err = s.Restore(id, next); err != nil {
		t.Fatal(err)
	}
	if item, err := s.Detail(id); err != nil || !item.Rows[1].Star || item.Title != next {
		t.Fatal("restore lost data", err)
	}
	if err = s.MoveToTrash(id, next); err != nil {
		t.Fatal(err)
	}
	if err = s.Purge(id, "day"); err != Changed {
		t.Fatal("stale purge")
	}
	outside := t.TempDir()
	marker := filepath.Join(outside, "keep")
	if err = os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(s.trash(), id, "link")); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", "..", "../" + id, id + "/..", s.root} {
		if err = s.MoveToTrash(v, next); err != Missing {
			t.Fatal("invalid ID accepted")
		}
		if err = s.Purge(v, next); err != Missing {
			t.Fatal("invalid trash ID accepted")
		}
	}
	if err = s.Purge(id, next); err != nil {
		t.Fatal(err)
	}
	if err = s.Restore(id, next); err != Missing {
		t.Fatal("restored purged lesson")
	}
	if _, err = os.Stat(marker); err != nil {
		t.Fatal("followed symlink", err)
	}
	if list, err := s.TrashList(); err != nil || len(list) != 0 {
		t.Fatal("trash not empty", err)
	}
}
func TestTrashReplacement(t *testing.T) {
	s, id := sample(t)
	if err := os.Remove(s.trash()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.root, s.trash()); err != nil {
		t.Fatal(err)
	}
	if err := s.Purge(id, "day"); err != Missing {
		t.Fatal("accepted symlinked trash", err)
	}
	if _, err := s.Detail(id); err != nil {
		t.Fatal(err)
	}
}
