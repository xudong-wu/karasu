package library

import (
	"io"
	"math"
	"os"
	"path/filepath"

	"karasu/internal/private"
)

type Segment struct {
	Index int     `json:"i"`
	Track string  `json:"track"`
	Pre   float64 `json:"pre"`
	Post  float64 `json:"post"`
}
type Source struct {
	Text  string  `json:"text"`
	Key   string  `json:"key"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Whole bool    `json:"whole"`
	Mtime int64   `json:"mtime"`
}

func (s *Store) Segment(id string, p Segment) (Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result Source
	if s.closed {
		return result, closed
	}
	e, err := s.entryForRead(id)
	if err != nil {
		return result, err
	}
	if e.Track != p.Track {
		return result, Stale
	}
	rows, err := s.rows(e, p.Track)
	if err != nil {
		return result, err
	}
	if p.Index < 0 || p.Index >= len(rows) {
		return result, Missing
	}
	row := rows[p.Index]
	a := max(0, row.Start-min(2, max(0, p.Pre)))
	b := min(e.Duration, row.End+min(2, max(0, p.Post)))
	info, err := os.Lstat(filepath.Join(s.folder(id), "voice.mp3"))
	if !e.Audio || err != nil || !info.Mode().IsRegular() || !validClip(a, b) {
		return result, private.Problem("请确认音轨可用，并截取 0.08 至 90 秒的音频。")
	}
	whole := false
	for _, t := range e.Tracks {
		if t.ID == p.Track {
			whole = t.BasedOn != ""
		}
	}
	return Source{Text: row.Text, Key: id, Start: a, End: b, Whole: whole, Mtime: info.ModTime().UnixNano()}, nil
}

func validClip(a, b float64) bool {
	return a >= 0 && b-a >= .07999 && b-a <= 90.00001
}

// Audio reads complete, reservoir-free CBR frames prepared by the video
// worker. Saving a note never spawns a local encoder or sends audio remotely.
func (s *Store) Audio(src Source) ([]byte, error) {
	if !idPattern.MatchString(src.Key) || !validClip(src.Start, src.End) {
		return nil, Missing
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, closed
	}
	// A stricter import limit must not invalidate an existing lesson.
	e, err := s.entryForRead(src.Key)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	if !e.Audio || src.End > e.Duration+.001 {
		s.mu.RUnlock()
		return nil, Missing
	}
	f, actual, err := private.OpenRegular(filepath.Join(s.folder(src.Key), "voice.mp3"), -1, false)
	s.mu.RUnlock()
	if err != nil {
		return nil, Stale
	}
	defer f.Close()
	if actual.ModTime().UnixNano() != src.Mtime {
		return nil, Stale
	}
	first := int64(src.Start / .024)
	stop := min(int64(math.Ceil(src.End/.024)), actual.Size()/288)
	if stop <= first {
		return nil, private.Problem("已超出音轨范围。")
	}
	buf := make([]byte, (stop-first)*288)
	if _, err := io.ReadFull(io.NewSectionReader(f, first*288, int64(len(buf))), buf); err != nil {
		return nil, err
	}
	return buf, nil
}
