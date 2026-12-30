package library

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"karasu/internal/private"
)

const (
	trashDir        = ".trash"
	Changed         = private.Problem("课程已变更，请刷新课程库后再试。")
	AlreadyReceived = private.Problem("文件已入库，请核对后移出收件箱。")
)

func (s *Store) trash() string                 { return filepath.Join(s.root, trashDir) }
func (s *Store) TrashList() ([]Summary, error) { return s.listAt(s.trash(), true) }
func (s *Store) Files() ([]Summary, error)     { return s.listAt(s.root, true) }
func (s *Store) Revision() uint64              { s.mu.RLock(); defer s.mu.RUnlock(); return s.revision }

// All writers hold the store lock. Never replace even an empty or invalid
// lesson directory on a collision.
func move(from, to string) error {
	if _, err := os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
		return Changed
	}
	return os.Rename(from, to)
}

func (s *Store) Rename(id, title, expected string) (Summary, error) {
	title = strings.TrimSpace(title)
	if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > 200 ||
		strings.ContainsAny(title, "/\\") || strings.IndexFunc(title, unicode.IsControl) >= 0 || title == "." || title == ".." {
		return Summary{}, private.Problem("请输入 1 到 200 个字，不能含斜杠或控制字符。")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Summary{}, closed
	}
	e, err := manageEntry(s.root, id, expected)
	if err != nil {
		return Summary{}, err
	}
	e.Title = title
	return e.Summary, s.saveMeta(e, false)
}

func manageEntry(root, id, expected string) (entry, error) {
	e, err := readAt(root, id)
	if err != nil {
		return entry{}, err
	}
	if e.State == "working" {
		return entry{}, Working
	}
	if e.Title != expected {
		return entry{}, Changed
	}
	return e, nil
}

// MoveToTrash and Restore retain the same ID, original source, versions,
// bookmarks and audio. Only a separately confirmed purge can remove media.
func (s *Store) MoveToTrash(id, expected string) error {
	return s.relocate(s.root, s.trash(), id, expected)
}
func (s *Store) Restore(id, expected string) error {
	return s.relocate(s.trash(), s.root, id, expected)
}
func (s *Store) relocate(from, to, id, expected string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return closed
	}
	e, err := manageEntry(from, id, expected)
	if err != nil {
		return err
	}
	if st, err := os.Lstat(to); err != nil || !st.IsDir() {
		return Missing
	}
	if err = move(filepath.Join(from, id), filepath.Join(to, id)); err != nil {
		return err
	}
	if to == s.trash() && e.URL != "" {
		e.URL = ""
		_ = private.Save(filepath.Join(to, id, "meta.json"), e)
	}
	s.invalidateCache(id)
	s.revision++
	return s.indexEntry(e, to == s.trash(), false)
}
func (s *Store) Purge(id, expected string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return closed
	}
	e, err := manageEntry(s.trash(), id, expected)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	staging := filepath.Join(s.trash(), ".purge-"+private.Token(6))
	if err = os.Rename(filepath.Join(s.trash(), id), staging); err != nil {
		s.mu.Unlock()
		return err
	}
	for _, key := range e.Receipts {
		delete(s.received, key)
	}
	s.invalidateCache(id)
	s.revision++
	s.idx.remove(id)
	s.mu.Unlock()
	return os.RemoveAll(staging)
}

func isOriginalFile(name string, subtitle bool) bool {
	return (subtitle && (name == "sidecar.vtt" || name == "sidecar.srt")) || (!subtitle && VideoName(name))
}

// Count direct, regular lesson assets. Never descend into links, temporary
// workers or user directories. Only a known source extension leaves the server.
func footprint(dir string, subtitle bool) (int64, string) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return 0, ""
	}
	var size int64
	var ext string
	for _, f := range files {
		name := f.Name()
		if strings.HasPrefix(name, ".") || !f.Type().IsRegular() {
			continue
		}
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		size += info.Size()
		if isOriginalFile(name, subtitle) {
			ext = filepath.Ext(name)
		}
	}
	return size, ext
}

func originalExt(dir string, subtitle bool) string {
	files, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, f := range files {
		name := f.Name()
		if !strings.HasPrefix(name, ".") && f.Type().IsRegular() && isOriginalFile(name, subtitle) {
			return filepath.Ext(name)
		}
	}
	return ""
}

func (s *Store) Original(id string) (*os.File, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, "", closed
	}
	e, err := s.entryForRead(id)
	if err != nil {
		return nil, "", err
	}
	if e.State == "working" {
		return nil, "", Working
	}
	dir := s.folder(id)
	ext := e.Original
	if ext == "" {
		ext = originalExt(dir, e.Mode == "subtitles")
	}
	if ext == "" {
		return nil, "", Missing
	}
	base := "source"
	if e.Mode == "subtitles" {
		base = "sidecar"
	}
	f, _, err := private.OpenRegular(filepath.Join(dir, base+ext), -1, false)
	if err != nil {
		return nil, "", Missing
	}
	safe := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("/\\:*?\"<>|", r) {
			return '_'
		}
		return r
	}, e.Title)
	safe = strings.Trim(safe, " .")
	if safe == "" {
		safe = id
	}
	return f, private.Head(safe, 70) + ext, nil
}

func (s *Store) Received(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.received[key]
}

func (s *Store) VideoAvailable() bool { return s.process != nil }
func (s *Store) QueueFull() bool      { s.mu.RLock(); defer s.mu.RUnlock(); return s.queueFull() }

// ConfirmIntake runs the short source cleanup step only while the published
// lesson is still present. Files and metadata were synced before publication.
// Release the store lock before inbox filesystem I/O so readers/writers are not blocked.
func (s *Store) ConfirmIntake(id string, consume func() error) error {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return closed
	}
	_, err := s.read(id)
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	return consume()
}
