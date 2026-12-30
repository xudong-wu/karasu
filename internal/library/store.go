// Package library owns the local, versioned collection and its write lock.
// An import becomes visible only after the staged document is complete.
package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"karasu/internal/caption"
	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/private"
)

const (
	Missing = private.Problem("课程不存在。")
	Stale   = private.Problem("字幕版本已切换，请刷新页面。")
	Working = private.Problem("正在处理视频，请稍后再试。")
	closed  = private.Problem("课程库已关闭。")
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)
var trackPattern = regexp.MustCompile(`^[1-9][0-9]{0,6}$`)
var sourcePattern = regexp.MustCompile(`^(source\.(mp4|mkv|webm|mov|m4v|avi|ts|mpeg|mpg|ogv|flv)|play\.mp4)$`)

func VideoName(name string) bool { return sourcePattern.MatchString(name) && name != "play.mp4" }

type Track struct {
	Box     []float64 `json:"box,omitempty"`
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Count   int       `json:"count"`
	BasedOn string    `json:"basedOn,omitempty"`
}

type Summary struct {
	Phase       string      `json:"phase,omitempty"`
	JobID       string      `json:"jobId,omitempty"`
	Attempt     int         `json:"attempt,omitempty"`
	NextAttempt int64       `json:"nextAttempt,omitempty"`
	Regions     [][]float64 `json:"regions,omitempty"`
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	Channel     string      `json:"channel,omitempty"`
	Mode        string      `json:"mode"`
	Created     float64     `json:"created"`
	State       string      `json:"state"`
	Message     string      `json:"message"`
	Duration    float64     `json:"duration"`
	Audio       bool        `json:"audio"`
	Tracks      []Track     `json:"tracks"`
	Box         []float64   `json:"box,omitempty"`
	Bright      *bool       `json:"bright,omitempty"`
	Track       string      `json:"track"`
	Source      string      `json:"source"`
	Count       int         `json:"count"`
	Playable    bool        `json:"playable"`
	// Computed on request for the file manager only.
	StoredBytes int64  `json:"storedBytes,omitempty"`
	Original    string `json:"original,omitempty"`
}

// entry is only serialized to local storage. Direct video URLs can contain
// temporary signatures and are discarded once a download succeeds.
type entry struct {
	Rescan        *scanRequest        `json:"rescan,omitempty"`
	RegionSamples int                 `json:"regionSamples,omitempty"`
	RegionLimit   int                 `json:"regionLimit,omitempty"`
	QueuedAt      int64               `json:"queuedAt,omitempty"`
	Recognition   *config.Recognition `json:"recognition,omitempty"`
	Route         string              `json:"inferenceRoute,omitempty"`
	Summary
	URL    string `json:"url,omitempty"`
	File   string `json:"file,omitempty"`
	Loaded bool   `json:"loaded,omitempty"`
	// Receipts identify the exact inbox files accepted with this lesson.
	// They are never included in the public summary or in video jobs.
	Receipts []string `json:"receipts,omitempty"`
}
type Lesson struct {
	Summary
	Rows  []caption.Row `json:"rows"`
	Peaks []int         `json:"peaks"`
}

const (
	rowCacheLimit   = 16
	peaksCacheLimit = 16
)

type rowCacheKey struct {
	id, track string
}

type Store struct {
	logs       *diagnostics.Log
	root       string
	lock       *os.File
	received   map[string]bool
	revision   uint64
	mu         sync.RWMutex
	process    Processor
	idx        *memIndex
	cacheMu    sync.Mutex
	cacheGen   uint64
	rowCache   map[rowCacheKey][]caption.Row
	rowOrder   []rowCacheKey
	peaksCache map[string][]int
	peaksOrder []string
	options    *config.Processing
	limits     config.Limits
	active     map[string]*running
	wake       chan struct{}
	cancel     context.CancelFunc
	workers    sync.WaitGroup
	closed     bool
}

func (s *Store) invalidateCache(id string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.cacheGen++
	for k := range s.rowCache {
		if k.id == id {
			delete(s.rowCache, k)
		}
	}
	s.rowOrder = slices.DeleteFunc(s.rowOrder, func(k rowCacheKey) bool { return k.id == id })
	if _, ok := s.peaksCache[id]; ok {
		delete(s.peaksCache, id)
		s.peaksOrder = slices.DeleteFunc(s.peaksOrder, func(k string) bool { return k == id })
	}
}

func (s *Store) currentCacheGen() uint64 {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return s.cacheGen
}

func (s *Store) cacheRows(id, track string, rows []caption.Row) {
	k := rowCacheKey{id, track}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.cacheGen++
	if _, exists := s.rowCache[k]; !exists {
		if len(s.rowOrder) >= rowCacheLimit {
			delete(s.rowCache, s.rowOrder[0])
			s.rowOrder = s.rowOrder[1:]
		}
		s.rowOrder = append(s.rowOrder, k)
	}
	s.rowCache[k] = caption.CloneRows(rows)
}

func (s *Store) cacheRowsIfGen(id, track string, rows []caption.Row, gen uint64) {
	k := rowCacheKey{id, track}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.cacheGen != gen {
		return
	}
	if _, exists := s.rowCache[k]; !exists {
		if len(s.rowOrder) >= rowCacheLimit {
			delete(s.rowCache, s.rowOrder[0])
			s.rowOrder = s.rowOrder[1:]
		}
		s.rowOrder = append(s.rowOrder, k)
	}
	s.rowCache[k] = caption.CloneRows(rows)
}

func (s *Store) cachedRows(id, track string) ([]caption.Row, bool) {
	k := rowCacheKey{id, track}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	rows, ok := s.rowCache[k]
	if !ok {
		return nil, false
	}
	return caption.CloneRows(rows), true
}

func (s *Store) cachePeaksIfGen(id string, peaks []int, gen uint64) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.cacheGen != gen {
		return
	}
	if _, exists := s.peaksCache[id]; !exists {
		if len(s.peaksOrder) >= peaksCacheLimit {
			delete(s.peaksCache, s.peaksOrder[0])
			s.peaksOrder = s.peaksOrder[1:]
		}
		s.peaksOrder = append(s.peaksOrder, id)
	}
	s.peaksCache[id] = slices.Clone(peaks)
}

func (s *Store) cachedPeaks(id string) ([]int, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	peaks, ok := s.peaksCache[id]
	if !ok {
		return nil, false
	}
	return slices.Clone(peaks), true
}

func New(data string, p Processor) (*Store, error) {
	return Open(filepath.Join(data, "library"), p)
}

// Open locks the processed directory independently of the private data
// directory, including when different instances use the same bind mount.
func Open(root string, p Processor) (*Store, error) {
	return OpenWithLog(root, p, nil)
}

func OpenWithLog(root string, p Processor, logs *diagnostics.Log) (*Store, error) {
	return OpenConfigured(root, p, logs, nil)
}
func OpenConfigured(root string, p Processor, logs *diagnostics.Log, options *config.Processing) (*Store, error) {
	if err := private.Directory(root); err != nil {
		return nil, err
	}
	lock, err := private.Lock(root)
	if err != nil {
		return nil, err
	}
	l := config.Defaults()
	if options != nil {
		l = options.Snapshot().Limits
	}
	s := &Store{
		root:       root,
		lock:       lock,
		idx:        newIndex(),
		rowCache:   map[rowCacheKey][]caption.Row{},
		peaksCache: map[string][]int{},
		process:    p,
		logs:       logs,
		options:    options,
		limits:     l,
		received:   map[string]bool{},
		active:     map[string]*running{},
		wake:       make(chan struct{}),
	}
	if err = s.recover(); err != nil {
		lock.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	if p != nil {
		for range l.Workers {
			s.workers.Go(func() { s.worker(ctx) })
		}
	}
	return s, nil
}

func (s *Store) recover() error {
	if err := private.Directory(s.trash()); err != nil {
		return err
	}
	for _, root := range []string{s.root, s.trash()} {
		dirs, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		for _, d := range dirs {
			if (root == s.root && d.IsDir() && strings.HasPrefix(d.Name(), ".import-")) ||
				(root != s.root && d.IsDir() && strings.HasPrefix(d.Name(), ".purge-")) {
				// The exclusive store lock guarantees no live upload or purge owns this scratch dir.
				if err := os.RemoveAll(filepath.Join(root, d.Name())); err != nil {
					return err
				}
				continue
			}
			if !d.IsDir() || !idPattern.MatchString(d.Name()) {
				continue
			}
			// Remove any orphaned per-job scratch dirs left by a crash before or after commit.
			if err := removeScratchJobs(filepath.Join(root, d.Name())); err != nil {
				return err
			}
			e, err := readAt(root, d.Name())
			if err != nil {
				continue
			}
			for _, k := range e.Receipts {
				s.received[k] = true
			}
			dirty := false
			if !e.Loaded && e.URL != "" && hasSourceFile(filepath.Join(root, e.ID)) {
				e.URL = ""
				e.Loaded = true
				dirty = true
			}
			if root == s.root && e.State == "working" {
				dirty = true
				if e.Phase == "running" || e.Phase == "cancelling" {
					if e.Attempt > 0 {
						e.Attempt--
					}
				}
				if e.Phase == "cancelling" {
					markCancelled(&e)
				} else if e.Route != s.limits.Route() {
					e.State = "error"
					e.Message = "识别服务已变更。请先确认数据发送范围，再手动重试。"
					endJob(&e)
					clearSignedURL(&e)
					s.logs.Record(diagnostics.RouteChanged, e.ID, time.Time{})
				} else if s.process == nil || e.Mode == "subtitles" {
					e.State = "error"
					e.Message = "上次处理被中断，可以重试。"
					endJob(&e)
					clearSignedURL(&e)
				} else {
					if e.Phase == "" || e.JobID == "" {
						s.enqueue(&e)
					}
					if e.Phase != "retry" {
						e.Phase = "queued"
						e.Message = "重新启动，已恢复队列"
						e.NextAttempt = 0
					}
					if e.Recognition == nil {
						v := s.options.Current()
						e.Recognition = &v
					}
					s.logs.Record(diagnostics.Resumed, e.ID, time.Time{})
				}
			}
			if dirty {
				if err = private.Save(filepath.Join(root, e.ID, "meta.json"), e); err != nil {
					return err
				}
			}
			if err = s.index(e, root != s.root); err != nil {
				return err
			}
		}
	}
	return nil
}

var jobScratch = regexp.MustCompile(`^\.job-[0-9a-f]{20}-[0-9]{1,10}$`)

func removeScratchJobs(dir string) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, d := range files {
		if d.IsDir() && jobScratch.MatchString(d.Name()) {
			if err := os.RemoveAll(filepath.Join(dir, d.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasSourceFile(dir string) bool {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, f := range files {
		if f.Type().IsRegular() && VideoName(f.Name()) {
			return true
		}
	}
	return false
}

func clearSignedURL(e *entry) {
	if e.URL != "" && !strings.HasPrefix(e.URL, "https://www.youtube.com/watch?v=") {
		e.URL = ""
	}
}

func sanitizeTitle(raw, fallback string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < 32 || r == 127 {
			return ' '
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
	if cleaned == "" || cleaned == "." || cleaned == ".." || !utf8.ValidString(cleaned) {
		cleaned = fallback
	}
	return private.Head(cleaned, 200)
}

func (s *Store) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	s.workers.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lock.Close()
}
func (s *Store) Limits() config.Limits    { return s.limits }
func (s *Store) Scratch() (string, error) { return os.MkdirTemp(s.root, ".import-") }
func (s *Store) folder(id string) string  { return filepath.Join(s.root, id) }
func (s *Store) read(id string) (entry, error) {
	return readAt(s.root, id)
}
func readAt(root, id string) (entry, error) {
	var e entry
	if !idPattern.MatchString(id) {
		return e, Missing
	}
	if st, err := os.Lstat(root); err != nil || !st.IsDir() {
		return e, Missing
	}
	dir := filepath.Join(root, id)
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return e, Missing
	}
	if err = private.Load(filepath.Join(dir, "meta.json"), &e); err != nil || e.ID != id {
		return e, Missing
	}
	if e.File != "" && !sourcePattern.MatchString(e.File) {
		return e, Missing
	}
	if e.Tracks == nil {
		e.Tracks = []Track{}
	}
	for _, t := range e.Tracks {
		if !trackPattern.MatchString(t.ID) {
			return e, Missing
		}
	}
	e.Playable = e.File != ""
	return e, nil
}
func (s *Store) save(e entry) error {
	return s.saveMeta(e, true)
}
func (s *Store) saveMeta(e entry, recount bool) error {
	if err := private.Save(filepath.Join(s.folder(e.ID), "meta.json"), e); err != nil {
		return err
	}
	s.revision++
	if recount {
		s.invalidateCache(e.ID)
	}
	return s.indexEntry(e, false, recount)
}
func (s *Store) List() ([]Summary, error) {
	return s.listAt(s.root, false)
}
func (s *Store) trackFile(id, track string) string {
	return filepath.Join(s.folder(id), "track-"+track+".json")
}
func (s *Store) loadRows(id, track string, box []float64) ([]caption.Row, error) {
	if cached, ok := s.cachedRows(id, track); ok {
		return cached, nil
	}
	gen := s.currentCacheGen()
	rows := []caption.Row{}
	if err := private.Load(s.trackFile(id, track), &rows); err != nil {
		return nil, err
	}
	// Legacy and manually cropped tracks can have one shared proof area.
	// Keep row-specific regions when captions shift during a lesson.
	if ValidBox(box) {
		for i := range rows {
			if rows[i].Frame != nil && len(rows[i].Box) == 0 {
				rows[i].Box = slices.Clone(box)
			}
		}
	}
	s.cacheRowsIfGen(id, track, rows, gen)
	return rows, nil
}
func (s *Store) rows(e entry, track string) ([]caption.Row, error) {
	n := slices.IndexFunc(e.Tracks, func(t Track) bool { return t.ID == track })
	if track == "" || !trackPattern.MatchString(track) || n < 0 {
		return nil, Stale
	}
	return s.loadRows(e.ID, track, e.Tracks[n].Box)
}
func (s *Store) entryForRead(id string) (entry, error) {
	if !idPattern.MatchString(id) {
		return entry{}, Missing
	}
	if e, ok := s.idx.get(id, false); ok {
		return e, nil
	}
	return entry{}, Missing
}
func (s *Store) Transcript(id, track string) ([]caption.Row, error) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, closed
	}
	e, err := s.entryForRead(id)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	if e.Track != track {
		s.mu.RUnlock()
		return nil, Stale
	}
	n := slices.IndexFunc(e.Tracks, func(t Track) bool { return t.ID == track })
	if track == "" || !trackPattern.MatchString(track) || n < 0 {
		s.mu.RUnlock()
		return nil, Stale
	}
	box := slices.Clone(e.Tracks[n].Box)
	s.mu.RUnlock()
	return s.loadRows(e.ID, track, box)
}
func (s *Store) peaks(id string) []int {
	if cached, ok := s.cachedPeaks(id); ok {
		return cached
	}
	gen := s.currentCacheGen()
	peaks := []int{}
	if private.Load(filepath.Join(s.folder(id), "peaks.json"), &peaks) != nil {
		return []int{}
	}
	s.cachePeaksIfGen(id, peaks, gen)
	return peaks
}
func (s *Store) Detail(id string) (Lesson, error) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return Lesson{}, closed
	}
	e, err := s.entryForRead(id)
	if err != nil {
		s.mu.RUnlock()
		return Lesson{}, err
	}
	s.overlay(&e.Summary)
	summary := e.Summary
	track := e.Track
	var box []float64
	if track != "" {
		n := slices.IndexFunc(e.Tracks, func(t Track) bool { return t.ID == track })
		if !trackPattern.MatchString(track) || n < 0 {
			s.mu.RUnlock()
			return Lesson{}, Stale
		}
		box = slices.Clone(e.Tracks[n].Box)
	}
	s.mu.RUnlock()
	d := Lesson{Summary: summary, Rows: []caption.Row{}, Peaks: s.peaks(id)}
	if track != "" {
		d.Rows, err = s.loadRows(id, track, box)
	}
	return d, err
}
func (s *Store) Video(id string) (*os.File, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, closed
	}
	e, err := s.entryForRead(id)
	if err != nil || e.File == "" {
		return nil, Missing
	}
	f, _, err := private.OpenRegular(filepath.Join(s.folder(id), e.File), -1, false)
	if err != nil {
		return nil, Missing
	}
	return f, nil
}

func addTrack(dir string, e *entry, rows []caption.Row, label, from string) error {
	if len(rows) == 0 {
		return private.Problem("没有找到可用的字幕。")
	}
	if len(e.Tracks) >= 512 {
		return private.Problem("此课程的字幕版本已达上限。")
	}
	id := strconv.Itoa(len(e.Tracks) + 1)
	if slices.ContainsFunc(e.Tracks, func(t Track) bool { return t.ID == id }) {
		return Stale
	}
	if err := private.Save(filepath.Join(dir, "track-"+id+".json"), rows); err != nil {
		return err
	}
	e.Tracks = append(e.Tracks, Track{ID: id, Name: label, Count: len(rows), BasedOn: from})
	e.Track = id
	e.Source = label
	e.Count = len(rows)
	return nil
}

type Import struct {
	Dir, Title, Mode, URL string
	Subtitles             []byte
	Receipts              []string
}

func (s *Store) Import(in Import) (string, error) {
	if filepath.Dir(in.Dir) != s.root || !strings.HasPrefix(filepath.Base(in.Dir), ".import-") {
		return "", errors.New("invalid import directory")
	}
	id := private.Token(6)
	fallbackTitle := "导入视频"
	if in.Mode == "subtitles" {
		fallbackTitle = "导入字幕"
	}
	e := entry{Summary: Summary{ID: id, Title: sanitizeTitle(in.Title, fallbackTitle), Mode: in.Mode, Created: float64(time.Now().UnixMilli()) / 1000,
		State: "ready", Tracks: []Track{}}, URL: in.URL, Receipts: in.Receipts}
	switch in.Mode {
	case "subtitles":
		rows, err := caption.Parse(in.Subtitles, 86400)
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			e.Duration = max(e.Duration, row.End)
		}
		e.Channel = "字幕精读"
		label := "手动导入"
		if len(in.Receipts) > 0 {
			label = "收件箱"
		}
		if err = addTrack(in.Dir, &e, rows, label, ""); err != nil {
			return "", err
		}
	case "auto", "ocr", "speech", "combined", "track":
		if s.process == nil {
			return "", private.Problem("视频处理尚未设置，请先配置处理方式。")
		}
		s.enqueue(&e)
	default:
		return "", private.Problem("请选择有效导入模式。")
	}
	if err := private.Save(filepath.Join(in.Dir, "meta.json"), e); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", closed
	}
	if e.State == "working" && s.queueFull() {
		return "", Working
	}
	for _, key := range in.Receipts {
		if s.received[key] {
			return "", AlreadyReceived
		}
	}
	if err := move(in.Dir, s.folder(id)); err != nil {
		return "", err
	}
	dir, syncErr := os.Open(s.root)
	if syncErr == nil {
		syncErr = dir.Sync()
		_ = dir.Close()
	}
	if err := s.index(e, false); err != nil {
		return "", err
	}
	for _, key := range in.Receipts {
		s.received[key] = true
	}
	s.revision++
	if syncErr != nil {
		// The directory rename already published the lesson; record the
		// durability warning and still wake workers so the job is not stranded.
		s.logs.Record(diagnostics.Storage, id, time.Time{})
	}
	if len(in.Receipts) > 0 {
		s.logs.Record(diagnostics.Inbox, id, time.Time{})
	}
	if e.State == "working" {
		s.logs.Record(diagnostics.Queued, id, time.Time{})
		s.signal()
	} else {
		s.logs.Record(diagnostics.Subtitle, id, time.Time{})
	}
	return id, nil
}

func (s *Store) Track(id, pick string, group bool, sub []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return closed
	}
	e, err := s.read(id)
	if err != nil {
		return err
	}
	if e.State == "working" {
		return Working
	}
	dir := s.folder(id)
	if sub != nil {
		limit := e.Duration
		if limit <= 0 || e.Mode == "subtitles" {
			limit = 86400
		}
		rows, err := caption.Parse(sub, limit)
		if err != nil {
			return err
		}
		if e.Duration <= 0 || e.Mode == "subtitles" {
			for _, row := range rows {
				e.Duration = max(e.Duration, row.End)
			}
		}
		if err = addTrack(dir, &e, rows, "手动导入", ""); err != nil {
			return err
		}
		e.State = "ready"
		e.Message = ""
		return s.save(e)
	}
	if group && pick != e.Track {
		return Stale
	}
	for _, t := range e.Tracks {
		if group && t.ID == pick && t.BasedOn != "" {
			return nil
		}
		if (!group && t.ID == pick) || (group && t.BasedOn != "" && t.BasedOn == pick) {
			e.Track = t.ID
			e.Source = t.Name
			e.Count = t.Count
			return s.saveMeta(e, false)
		}
	}
	if !group {
		return Stale
	}
	source, err := s.rows(e, pick)
	if err != nil {
		return err
	}
	rows := caption.Sentences(source, e.Duration, s.peaks(id))
	if err = addTrack(dir, &e, rows, "整句精读", pick); err != nil {
		return err
	}
	return s.save(e)
}

type ScreenHint = caption.ScreenHint

func (s *Store) ScreenHints(id string) []ScreenHint {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil
	}
	if _, err := s.entryForRead(id); err != nil {
		s.mu.RUnlock()
		return nil
	}
	path := filepath.Join(s.folder(id), "screens.json")
	s.mu.RUnlock()
	var hints []ScreenHint
	if private.Load(path, &hints) != nil {
		return nil
	}
	return hints
}

func (s *Store) SaveDerivedTrack(id, sourceTrack, label string, rows []caption.Row) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", closed
	}
	e, err := s.read(id)
	if err != nil {
		return "", err
	}
	if e.State == "working" {
		return "", Working
	}
	if sourceTrack == "" || e.Track != sourceTrack {
		return "", Stale
	}
	var srcBox []float64
	for _, t := range e.Tracks {
		if t.ID == sourceTrack && ValidBox(t.Box) {
			srcBox = slices.Clone(t.Box)
			break
		}
	}
	if err = addTrack(s.folder(id), &e, rows, label, ""); err != nil {
		return "", err
	}
	if len(srcBox) > 0 {
		e.Tracks[len(e.Tracks)-1].Box = srcBox
	}
	if err = s.save(e); err != nil {
		return "", err
	}
	return e.Track, nil
}

// SaveProofreadTrack merges diff-only AI edits onto the latest version of
// sourceTrack under lock, preserving any stars, checked flags, or manual text
// edits the user saved while proofreading was in progress.
func (s *Store) SaveProofreadTrack(id, sourceTrack, label string, baseRows []caption.Row, edits map[int]string, skipChecked bool) (string, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", 0, closed
	}
	e, err := s.read(id)
	if err != nil {
		return "", 0, err
	}
	if e.State == "working" {
		return "", 0, Working
	}
	if sourceTrack == "" || e.Track != sourceTrack {
		return "", 0, Stale
	}
	current, err := s.rows(e, sourceTrack)
	if err != nil {
		return "", 0, err
	}
	if len(current) != len(baseRows) {
		return "", 0, Stale
	}
	merged := caption.CloneRows(current)
	applied := 0
	for i, text := range edits {
		if i < 0 || i >= len(merged) {
			continue
		}
		if skipChecked && merged[i].Checked {
			continue
		}
		if merged[i].Text != baseRows[i].Text {
			continue
		}
		if merged[i].Text == text {
			continue
		}
		merged[i].Text = text
		applied++
	}
	if applied == 0 {
		return sourceTrack, 0, nil
	}
	var srcBox []float64
	for _, t := range e.Tracks {
		if t.ID == sourceTrack && ValidBox(t.Box) {
			srcBox = slices.Clone(t.Box)
			break
		}
	}
	if err = addTrack(s.folder(id), &e, merged, label, ""); err != nil {
		return "", 0, err
	}
	if len(srcBox) > 0 {
		e.Tracks[len(e.Tracks)-1].Box = srcBox
	}
	if err = s.save(e); err != nil {
		return "", 0, err
	}
	return e.Track, applied, nil
}

type Edit struct {
	Track   string   `json:"track"`
	Text    *string  `json:"text"`
	Start   *float64 `json:"start"`
	End     *float64 `json:"end"`
	Checked *bool    `json:"checked"`
	Star    *bool    `json:"star"`
}

func (s *Store) Edit(id string, n int, x Edit) (caption.Row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var empty caption.Row
	if s.closed {
		return empty, closed
	}
	e, err := s.read(id)
	if err != nil {
		return empty, err
	}
	if x.Track != e.Track {
		return empty, Stale
	}
	rows, err := s.rows(e, x.Track)
	if err != nil {
		return empty, err
	}
	if n < 0 || n >= len(rows) {
		return empty, Missing
	}
	r := &rows[n]
	if x.Text != nil {
		line := strings.TrimSpace(*x.Text)
		if line == "" || utf8.RuneCountInString(line) > 1500 || x.Start == nil || x.End == nil {
			return empty, private.Problem("请输入 1 到 1500 字的正文和起止时间。")
		}
		a, b := caption.Round(*x.Start), caption.Round(*x.End)
		if a < 0 || b > e.Duration+.001 || b-a < .07999 || math.IsNaN(a+b) {
			return empty, private.Problem("请检查起止时间，至少保留 0.08 秒。")
		}
		if n > 0 && rows[n-1].Start >= a || n+1 < len(rows) && rows[n+1].Start <= a {
			return empty, private.Problem("起点需在相邻两行的起点之间。")
		}
		r.Text = line
		r.Start = a
		r.End = b
	}
	if x.Checked != nil {
		r.Checked = *x.Checked
	}
	if x.Star != nil {
		r.Star = *x.Star
	}
	trackPath := s.trackFile(id, x.Track)
	var oldSize int64
	if st, err := os.Lstat(trackPath); err == nil && st.Mode().IsRegular() {
		oldSize = st.Size()
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return empty, err
	}
	if err = private.Write(trackPath, raw); err != nil {
		return empty, err
	}
	s.cacheRows(id, x.Track, rows)
	s.revision++
	if prev, ok := s.idx.items[id]; ok {
		e.StoredBytes = max(0, prev.entry.StoredBytes-oldSize+int64(len(raw)))
		e.Original = prev.entry.Original
		e.Playable = e.File != ""
		if e.Tracks == nil {
			e.Tracks = []Track{}
		}
		s.idx.upsert(e, false)
		return *r, nil
	}
	return *r, s.index(e, false)
}

func (s *Store) Export(id, track, format string) (string, string, error) {
	if format != "txt" && format != "srt" {
		return "", "", Missing
	}
	rows, err := s.Transcript(id, track)
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("karasu-%s.%s", id, format), caption.Export(rows, format == "srt"), nil
}
