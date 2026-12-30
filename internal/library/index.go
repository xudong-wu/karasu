package library

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"karasu/internal/private"
)

type indexTotals struct {
	items   int
	bytes   int64
	waiting int
	delayed int
}

type indexItem struct {
	entry      entry
	trash      bool
	lowerTitle string
}

// memIndex is the derived in-memory index rebuilt once on open from the
// authoritative meta.json files. All mutations occur under Store.mu.Lock(),
// leaving concurrent Page/Summary/Detail readers lock-free under Store.mu.RLock().
type memIndex struct {
	items  map[string]*indexItem
	totals [2]indexTotals
	sorted [2][]*indexItem
}

func newIndex() *memIndex {
	return &memIndex{items: map[string]*indexItem{}}
}

func bucket(trash bool) int {
	if trash {
		return 1
	}
	return 0
}

func compareIndexItems(a, b *indexItem) int {
	// ORDER BY created DESC, id DESC
	if c := cmp.Compare(b.entry.Created, a.entry.Created); c != 0 {
		return c
	}
	return cmp.Compare(b.entry.ID, a.entry.ID)
}

func (m *memIndex) adjustTotals(it *indexItem, delta int) {
	t := &m.totals[bucket(it.trash)]
	t.items += delta
	t.bytes += int64(delta) * it.entry.StoredBytes
	if it.entry.Phase == "queued" || it.entry.Phase == "retry" {
		t.waiting += delta
	}
	if it.entry.Phase == "retry" {
		t.delayed += delta
	}
}

func (m *memIndex) removeFromSorted(it *indexItem) {
	b := bucket(it.trash)
	s := m.sorted[b]
	idx, ok := slices.BinarySearchFunc(s, it, compareIndexItems)
	if ok {
		m.sorted[b] = slices.Delete(s, idx, idx+1)
		return
	}
	if i := slices.Index(s, it); i >= 0 {
		m.sorted[b] = slices.Delete(s, i, i+1)
	}
}

func (m *memIndex) insertIntoSorted(it *indexItem) {
	b := bucket(it.trash)
	s := m.sorted[b]
	idx, _ := slices.BinarySearchFunc(s, it, compareIndexItems)
	m.sorted[b] = slices.Insert(s, idx, it)
}

func (m *memIndex) upsert(e entry, trash bool) {
	if prev, ok := m.items[e.ID]; ok {
		m.adjustTotals(prev, -1)
		m.removeFromSorted(prev)
	}
	it := &indexItem{
		entry:      e,
		trash:      trash,
		lowerTitle: strings.ToLower(e.Title),
	}
	m.items[e.ID] = it
	m.adjustTotals(it, 1)
	m.insertIntoSorted(it)
}

func (m *memIndex) remove(id string) {
	prev, ok := m.items[id]
	if !ok {
		return
	}
	m.adjustTotals(prev, -1)
	m.removeFromSorted(prev)
	delete(m.items, id)
}

func (m *memIndex) get(id string, trash bool) (entry, bool) {
	it, ok := m.items[id]
	if !ok || it.trash != trash {
		return entry{}, false
	}
	return it.entry, true
}

func (m *memIndex) nextDue(nowMs int64) (string, int64, bool) {
	var best *indexItem
	var minRetry int64
	hasRetry := false
	for _, it := range m.sorted[0] {
		ph := it.entry.Phase
		if ph != "queued" && ph != "retry" {
			continue
		}
		if ph == "retry" && (!hasRetry || it.entry.NextAttempt < minRetry) {
			minRetry = it.entry.NextAttempt
			hasRetry = true
		}
		if it.entry.NextAttempt <= nowMs {
			if best == nil ||
				it.entry.QueuedAt < best.entry.QueuedAt ||
				(it.entry.QueuedAt == best.entry.QueuedAt && it.entry.ID < best.entry.ID) {
				best = it
			}
		}
	}
	if best != nil {
		return best.entry.ID, 0, true
	}
	return "", minRetry, hasRetry
}

// Upserts and reads are serialized with the matching file operations under
// Store.mu. Only recount asset sizes on changes to the files themselves.
func (s *Store) index(e entry, trash bool) error {
	return s.indexEntry(e, trash, true)
}

func (s *Store) indexEntry(e entry, trash, recount bool) error {
	root := s.root
	if trash {
		root = s.trash()
	}
	e.Playable = e.File != ""
	if !recount {
		if prev, ok := s.idx.items[e.ID]; ok {
			e.StoredBytes = prev.entry.StoredBytes
			e.Original = prev.entry.Original
		} else {
			recount = true
		}
	}
	if recount {
		e.StoredBytes, e.Original = footprint(filepath.Join(root, e.ID), e.Mode == "subtitles")
	}
	if e.Tracks == nil {
		e.Tracks = []Track{}
	}
	s.idx.upsert(e, trash)
	return nil
}

func (s *Store) summary(id string) (Summary, error) {
	e, ok := s.idx.get(id, false)
	if !ok {
		return Summary{}, Missing
	}
	v := e.Summary
	s.overlay(&v)
	return v, nil
}
func (s *Store) overlay(v *Summary) {
	if run := s.active[v.ID]; run != nil && v.Phase == "running" && run.message != "" {
		v.Message = run.message
	}
}

// A lightweight lookup avoids reloading waveforms and the full transcript
// on every progress tick.
func (s *Store) Summary(id string) (Summary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Summary{}, closed
	}
	return s.summary(id)
}

type Query struct {
	Trash         bool
	Search        string
	Offset, Limit int
	Active        string
}
type Page struct {
	Items    []Summary `json:"items"`
	Total    int       `json:"total"`
	Lessons  int       `json:"lessons"`
	Trash    int       `json:"trash"`
	Bytes    int64     `json:"bytes"`
	Active   *Summary  `json:"active,omitempty"`
	Offset   int       `json:"offset"`
	Revision uint64    `json:"revision"`
	Queue    QueueInfo `json:"queue"`
}

func (s *Store) Page(q Query) (Page, error) {
	if q.Offset < 0 || q.Limit < 1 || q.Limit > 100 || !utf8.ValidString(q.Search) || len(q.Search) > 1024 || q.Active != "" && !idPattern.MatchString(q.Active) {
		return Page{}, private.Problem("课程分页或搜索参数无效。")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Page{}, closed
	}
	b := bucket(q.Trash)
	p := Page{
		Offset:   q.Offset,
		Revision: s.revision,
		Lessons:  s.idx.totals[0].items,
		Trash:    s.idx.totals[1].items,
		Bytes:    s.idx.totals[b].bytes,
		Queue:    s.queueInfo(),
	}
	if q.Active != "" {
		if a, err := s.summary(q.Active); err == nil {
			p.Active = &a
		}
	}
	list := s.idx.sorted[b]
	search := strings.ToLower(strings.TrimSpace(q.Search))
	if search != "" {
		var matched []*indexItem
		var bytesSum int64
		for _, it := range list {
			if strings.Contains(it.lowerTitle, search) {
				matched = append(matched, it)
				bytesSum += it.entry.StoredBytes
			}
		}
		list = matched
		p.Bytes = bytesSum
	}
	p.Total = len(list)
	if p.Offset >= p.Total {
		p.Offset = max(0, p.Total-1) / q.Limit * q.Limit
	}
	end := min(p.Total, p.Offset+q.Limit)
	items := make([]Summary, 0, max(0, end-p.Offset))
	for _, it := range list[p.Offset:end] {
		v := it.entry.Summary
		s.overlay(&v)
		items = append(items, v)
	}
	p.Items = items
	return p, nil
}

// Keep the original API available to existing integrations. The reader
// always requests a bounded page or a single summary.
func (s *Store) listAt(root string, storage bool) ([]Summary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, closed
	}
	if st, err := os.Lstat(root); err != nil || !st.IsDir() {
		return nil, Missing
	}
	list := s.idx.sorted[bucket(root == s.trash())]
	items := make([]Summary, 0, len(list))
	for _, it := range list {
		v := it.entry.Summary
		if !storage {
			v.StoredBytes = 0
			v.Original = ""
		}
		s.overlay(&v)
		items = append(items, v)
	}
	return items, nil
}
