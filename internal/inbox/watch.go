// Package inbox watches a private, flat drop directory. Polling works with
// atomic renames and bind mounts, without a platform-specific event daemon.
package inbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"karasu/internal/caption"
	"karasu/internal/diagnostics"
	"karasu/internal/library"
	"karasu/internal/private"
)

const (
	interval = 2 * time.Second
	settle   = 6 * time.Second
	changed  = private.Problem("文件仍在变化，稍后重新检查。")
)

type Item struct {
	Names   []string `json:"names"`
	Size    int64    `json:"size"`
	State   string   `json:"state"`
	Message string   `json:"message"`
}
type Status struct {
	Enabled bool   `json:"enabled"`
	Items   []Item `json:"items"`
	Message string `json:"message,omitempty"`
}
type observation struct {
	checkError string
	key        string
	since      time.Time
	failure    string
}
type sigCacheEntry struct {
	size  int64
	mtime int64
	ident string
	sig   string
}
type Watcher struct {
	logs     *diagnostics.Log
	lib      *library.Store
	dir      *os.Root
	lock     *os.File
	retry    chan struct{}
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.RWMutex
	status   Status
	seen     map[string]observation // one scanner owns this map
	sigCache map[string]sigCacheEntry
}

func Open(path string, lib *library.Store) (*Watcher, error) {
	return OpenWithLog(path, lib, nil)
}
func OpenWithLog(path string, lib *library.Store, logs *diagnostics.Log) (*Watcher, error) {
	if path == "" {
		return nil, nil
	}
	w, err := openDir(path, lib)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.logs = logs
	w.cancel = cancel
	go w.run(ctx)
	return w, nil
}

var orphanConsume = regexp.MustCompile(`^\.karasu-[0-9a-f]{32}$`)

func openDir(path string, lib *library.Store) (*Watcher, error) {
	if err := private.Directory(path); err != nil {
		return nil, err
	}
	lock, err := private.Lock(path)
	if err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		lock.Close()
		return nil, err
	}
	// Remove orphaned temp files left if a prior process crashed mid-consume.
	if d, derr := dir.Open("."); derr == nil {
		if names, rerr := d.Readdirnames(-1); rerr == nil {
			for _, name := range names {
				if orphanConsume.MatchString(name) {
					if st, serr := dir.Lstat(name); serr == nil && st.Mode().IsRegular() {
						_ = dir.Remove(name)
					}
				}
			}
		}
		_ = d.Close()
	}
	return &Watcher{lib: lib, dir: dir, lock: lock, retry: make(chan struct{}, 1), done: make(chan struct{}),
		status: Status{Enabled: true, Items: []Item{}}, seen: map[string]observation{}, sigCache: map[string]sigCacheEntry{}}, nil
}
func (w *Watcher) Close() {
	if w == nil {
		return
	}
	if w.cancel != nil {
		w.cancel()
		<-w.done
	}
	w.dir.Close()
	w.lock.Close()
}
func (w *Watcher) Status() Status {
	if w == nil {
		return Status{Items: []Item{}}
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.status
}
func (w *Watcher) Retry() error {
	if w == nil {
		return private.Problem("未启用收件箱。")
	}
	select {
	case w.retry <- struct{}{}:
	default:
	}
	return nil
}
func (w *Watcher) run(ctx context.Context) {
	defer close(w.done)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		retry := false
		select {
		case <-ctx.Done():
			return
		case <-w.retry:
			retry = true
		case <-timer.C:
		}
		w.scan(ctx, time.Now(), retry)
		timer.Reset(interval)
	}
}

type input struct {
	info           os.FileInfo
	name, ext, key string
	video          bool
}
type batch struct {
	title   string
	parts   []input
	waiting bool
}

func mediaStem(name string) (string, string, bool) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	ext = strings.ToLower(ext)
	return stem, ext, ext == ".srt" || ext == ".vtt" || library.VideoName("source"+ext)
}
func partial(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".part", ".crdownload", ".download", ".tmp", ".partial", ".aria2":
		return true
	}
	return false
}

func (w *Watcher) collect() ([]batch, error) { return w.groups("") }
func (w *Watcher) groups(only string) ([]batch, error) {
	// An os.Root stays pinned even if a mount disappears or a user replaces
	// the directory. Report that situation instead of watching an orphan.
	bound, err := w.dir.Stat(".")
	if err != nil {
		return nil, err
	}
	current, err := os.Lstat(w.dir.Name())
	if err != nil || !current.IsDir() || current.Mode().Perm()&0077 != 0 || !os.SameFile(bound, current) {
		return nil, private.Problem("收件箱已更改，请检查权限后重新启动服务。")
	}
	d, err := w.dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	// During the final pre-publication check only stat the relevant pair.
	if only != "" {
		names = slices.DeleteFunc(names, func(name string) bool { return !strings.HasPrefix(name, only+".") })
	}
	slices.Sort(names)
	indexes := map[string]int{}
	active := map[string]bool{}
	var groups []batch
	for _, name := range names {
		if strings.HasPrefix(name, ".") || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			continue
		}
		if partial(name) {
			base := strings.TrimSuffix(name, filepath.Ext(name))
			stem, _, known := mediaStem(base)
			if !known {
				stem = base
			}
			active[stem] = true
			continue
		}
		stem, ext, ok := mediaStem(name)
		if ok && partial(stem) {
			active[strings.TrimSuffix(stem, filepath.Ext(stem))] = true
			continue
		}
		if only != "" && stem != only {
			continue
		}
		trimmed := strings.TrimSpace(stem)
		if !ok || trimmed == "" || trimmed == "." || trimmed == ".." {
			continue
		}
		st, err := w.dir.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !regular(st) {
			continue
		}
		idx, ok := indexes[stem]
		if !ok {
			idx = len(groups)
			indexes[stem] = idx
			groups = append(groups, batch{title: stem})
		}
		g := &groups[idx]
		g.parts = append(g.parts, input{st, name, ext, w.cachedSignature(name, st), library.VideoName("source" + ext)})
	}
	if only == "" && len(w.sigCache) > len(names)+64 {
		present := make(map[string]struct{}, len(names))
		for _, n := range names {
			present[n] = struct{}{}
		}
		for k := range w.sigCache {
			if _, ok := present[k]; !ok {
				delete(w.sigCache, k)
			}
		}
	}
	for i := range groups {
		groups[i].waiting = active[groups[i].title]
	}
	return groups, nil
}

func (w *Watcher) cachedSignature(name string, info os.FileInfo) string {
	size := info.Size()
	mtime := info.ModTime().UnixNano()
	ident := identity(info)
	if c, ok := w.sigCache[name]; ok && c.size == size && c.mtime == mtime && c.ident == ident {
		return c.sig
	}
	sig := signature(name, info)
	w.sigCache[name] = sigCacheEntry{size: size, mtime: mtime, ident: ident, sig: sig}
	return sig
}

// A receipt fingerprints a particular arrival, not its title or its bytes.
// Replacing the file or correcting the subtitle is a new arrival.
func signature(name string, info os.FileInfo) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d:%d:%s", name, info.Size(), info.ModTime().UnixNano(), identity(info))
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (w *Watcher) check(g batch) error {
	videos, subs := 0, 0
	for _, p := range g.parts {
		if w.lib.Received(p.key) {
			return library.AlreadyReceived
		}
		if p.video {
			videos++
			if p.info.Size() <= 0 || p.info.Size() > w.lib.Limits().Bytes() {
				return private.Problem("视频为空或超过导入上限。")
			}
		} else {
			subs++
			if p.info.Size() <= 0 || p.info.Size() > caption.MaxBytes {
				return private.Problem("字幕为空或大于 8 MB。")
			}
		}
	}
	if videos > 1 || subs > 1 {
		return private.Problem("同名文件过多。每个名称请只保留一个视频和一份字幕。")
	}
	if videos > 0 {
		if !w.lib.VideoAvailable() {
			return private.Problem("尚未配置视频处理方式。")
		}
		if w.lib.QueueFull() {
			return library.Working
		}
	}
	return nil
}

func itemsEqual(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Size != b[i].Size || a[i].State != b[i].State || a[i].Message != b[i].Message || !slices.Equal(a[i].Names, b[i].Names) {
			return false
		}
	}
	return true
}

func (w *Watcher) publish(items []Item, msg string) {
	visible := make([]Item, 0, len(items))
	for _, it := range items {
		if it.State != "done" {
			visible = append(visible, it)
		}
	}
	w.mu.Lock()
	if w.status.Message == msg && itemsEqual(w.status.Items, visible) {
		w.mu.Unlock()
		return
	}
	w.status = Status{Enabled: true, Items: visible, Message: msg}
	w.mu.Unlock()
}

func (w *Watcher) scan(ctx context.Context, now time.Time, retry bool) {
	groups, err := w.collect()
	if err != nil {
		if w.Status().Message == "" {
			w.logs.Record(diagnostics.InboxRead, "", time.Time{})
		}
		w.publish(nil, "收件箱无法读取或已更改，请检查目录和权限后重新启动服务。")
		w.seen = map[string]observation{}
		return
	}
	next := make(map[string]observation, len(groups))
	items := make([]Item, len(groups))
	var ready []int
	for i, g := range groups {
		item := &items[i]
		item.State, item.Message = "waiting", "等文件写入完成"
		var key strings.Builder
		for _, p := range g.parts {
			key.WriteString(p.key)
			item.Size += p.info.Size()
			item.Names = append(item.Names, p.name)
		}
		if g.waiting {
			continue
		}
		ob := w.seen[g.title]
		if ob.key != key.String() {
			ob = observation{key: key.String(), since: now}
		}
		if retry {
			ob.failure = ""
			ob.checkError = ""
		}
		prevCheck := ob.checkError
		ob.checkError = ""
		next[g.title] = ob
		if now.Sub(ob.since) < settle {
			continue
		}
		if err := w.check(g); err == library.Working {
			item.Message = "等待处理队列"
		} else if err != nil {
			item.State, item.Message = "error", private.Message(err)
			if prevCheck != item.Message {
				w.logs.Record(diagnostics.InboxFailed, "", time.Time{})
			}
			ob.checkError = item.Message
			next[g.title] = ob
		} else if ob.failure != "" {
			item.State, item.Message = "error", ob.failure
		} else {
			item.Message = "等待入库"
			ready = append(ready, i)
		}
	}
	w.seen = next
	w.publish(items, "")
	for _, i := range ready {
		if ctx.Err() != nil {
			return
		}
		g := groups[i]
		items[i].State, items[i].Message = "copying", "正在入库"
		// Only publish while copying a potentially large file. No store lock
		// is held during the copy, so playback and editing remain available.
		if items[i].Size > caption.MaxBytes {
			w.publish(items, "")
		}
		err := w.importGroup(ctx, g)
		switch err {
		case nil:
			delete(next, g.title)
			items[i].State = "done"
		case changed:
			delete(next, g.title)
			items[i].State, items[i].Message = "waiting", string(changed)
		case library.Working:
			items[i].State, items[i].Message = "waiting", "等待处理队列"
		default:
			w.logs.Record(diagnostics.InboxFailed, "", time.Time{})
			ob := next[g.title]
			ob.failure = private.Message(err)
			next[g.title] = ob
			items[i].State, items[i].Message = "error", ob.failure
		}
	}
	if len(ready) > 0 {
		w.publish(items, "")
	}
}
