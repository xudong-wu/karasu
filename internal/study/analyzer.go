package study

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"karasu/internal/private"
)

//go:embed morphology.py
var analyzerScript string

const (
	analyzerCacheLimit = 256
	analyzerIdleTTL    = 5 * time.Minute
)

type Form struct {
	Word string `json:"word"`
	Base string `json:"base"`
	Form string `json:"form"`
	Rule string `json:"-"`
}

type hints struct {
	Hints []string `json:"hints"`
	Forms []struct {
		Word string `json:"word"`
		Base string `json:"base"`
		Form string `json:"form"`
		Rule string `json:"rule"`
	} `json:"forms"`
}

type inFlightCall struct {
	done  chan struct{}
	info  hints
	found bool
}

type morphWorker struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	timer  *time.Timer
}

// Analyzer caches recent morphology analyses in memory and reuses a lazy,
// idle-reaped local Python worker so Janome loads its dictionary once instead
// of once per lookup. Failure of an optional dictionary never blocks a lesson,
// sends text elsewhere or triggers a remote fallback.
type Analyzer struct {
	python, modules string
	mu              sync.Mutex
	order           []string
	cache           map[string]hints
	inflight        map[string]*inFlightCall
	closed          bool
	closeCh         chan struct{}
	workerMu        sync.Mutex
	worker          *morphWorker
}

func NewAnalyzer(python, data string) *Analyzer {
	return &Analyzer{
		python:   python,
		modules:  filepath.Join(data, "tutor-libs"),
		cache:    map[string]hints{},
		inflight: map[string]*inFlightCall{},
		closeCh:  make(chan struct{}),
	}
}

func safeModulesDir(path string) string {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return ""
	}
	return path
}

func (a *Analyzer) Close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		if a.closeCh != nil {
			close(a.closeCh)
		}
	}
	a.mu.Unlock()
	a.workerMu.Lock()
	a.stopWorkerLocked()
	a.workerMu.Unlock()
}

func (a *Analyzer) killWorkerLocked() *morphWorker {
	w := a.worker
	if w == nil {
		return nil
	}
	a.worker = nil
	if w.timer != nil {
		w.timer.Stop()
	}
	_ = w.stdin.Close()
	if w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	return w
}

func (a *Analyzer) stopWorkerLocked() {
	if w := a.killWorkerLocked(); w != nil {
		_ = w.cmd.Wait()
	}
}

func (a *Analyzer) ensureWorkerLocked() (*morphWorker, error) {
	if a.worker != nil {
		return a.worker, nil
	}
	cmd := exec.Command(a.python, "-B", "-P", "-s", "-c", analyzerScript, "--serve")
	env := []string{"LANG=C.UTF-8", "PYTHONUTF8=1"}
	if mods := safeModulesDir(a.modules); mods != "" {
		env = append(env, "PYTHONPATH="+mods)
	}
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	w := &morphWorker{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 16<<10),
	}
	a.worker = w
	return w, nil
}

func (a *Analyzer) scheduleIdleLocked(w *morphWorker) {
	if w.timer != nil {
		w.timer.Stop()
	}
	w.timer = time.AfterFunc(analyzerIdleTTL, func() {
		a.workerMu.Lock()
		if a.worker == w {
			a.stopWorkerLocked()
		}
		a.workerMu.Unlock()
	})
}

func (a *Analyzer) Annotate(ctx context.Context, c *Context) {
	if a == nil || a.python == "" || ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	if info, ok := a.cache[c.Digest]; ok {
		a.touchLocked(c.Digest)
		a.mu.Unlock()
		applyHints(c, info)
		return
	}
	if call, ok := a.inflight[c.Digest]; ok {
		a.mu.Unlock()
		select {
		case <-call.done:
			if call.found {
				applyHints(c, call.info)
			}
		case <-ctx.Done():
		}
		return
	}
	call := &inFlightCall{done: make(chan struct{})}
	a.inflight[c.Digest] = call
	a.mu.Unlock()

	// Run the shared lookup in a detached goroutine so cancelling the first
	// caller's request never aborts a second caller awaiting the same digest.
	snap := *c
	go func() {
		info, found := a.runPython(&snap)
		a.mu.Lock()
		delete(a.inflight, snap.Digest)
		if found {
			if _, exists := a.cache[snap.Digest]; !exists {
				if len(a.order) >= analyzerCacheLimit {
					delete(a.cache, a.order[0])
					a.order = a.order[1:]
				}
				a.order = append(a.order, snap.Digest)
			} else {
				a.touchLocked(snap.Digest)
			}
			a.cache[snap.Digest] = info
		}
		a.mu.Unlock()
		call.info, call.found = info, found
		close(call.done)
	}()

	select {
	case <-call.done:
		if call.found {
			applyHints(c, call.info)
		}
	case <-ctx.Done():
	}
}

func (a *Analyzer) touchLocked(digest string) {
	if n := len(a.order); n > 0 && a.order[n-1] == digest {
		return
	}
	if idx := slices.Index(a.order, digest); idx >= 0 {
		copy(a.order[idx:], a.order[idx+1:])
		a.order[len(a.order)-1] = digest
	}
}

func applyHints(c *Context, info hints) {
	c.hints = slices.Clone(info.Hints)
	for _, f := range info.Forms {
		c.Forms = append(c.Forms, Form{Base: f.Base, Form: f.Form, Word: f.Word, Rule: f.Rule})
	}
}

func (a *Analyzer) runPython(c *Context) (hints, bool) {
	var info hints
	payload, err := json.Marshal([]string{private.Tail(c.Before, 36), c.Focus, private.Head(c.After, 36)})
	if err != nil {
		return info, false
	}
	payload = append(payload, '\n')

	a.workerMu.Lock()
	defer a.workerMu.Unlock()
	a.mu.Lock()
	closed := a.closed
	closeCh := a.closeCh
	a.mu.Unlock()
	if closed {
		return info, false
	}

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()

	// Try once on an existing worker; if the persistent worker exited between
	// calls, respawn once cleanly.
	for attempt := range 2 {
		reused := a.worker != nil
		w, err := a.ensureWorkerLocked()
		if err != nil {
			return info, false
		}
		if w.timer != nil {
			w.timer.Stop()
		}
		type result struct {
			line []byte
			err  error
		}
		done := make(chan result, 1)
		go func() {
			if _, werr := w.stdin.Write(payload); werr != nil {
				done <- result{err: werr}
				return
			}
			line, rerr := readBoundedLine(w.stdout, 256<<10)
			done <- result{line: line, err: rerr}
		}()

		select {
		case res := <-done:
			if res.err == nil && json.Unmarshal(res.line, &info) == nil {
				a.scheduleIdleLocked(w)
				return info, true
			}
			a.stopWorkerLocked()
			if !reused || attempt == 1 {
				return info, false
			}
		case <-timer.C:
			// Kill first, wait for pipe goroutine to finish, then cmd.Wait()
			// so os/exec never races Wait's pipe close against ReadSlice.
			killed := a.killWorkerLocked()
			<-done
			if killed != nil {
				_ = killed.cmd.Wait()
			}
			return info, false
		case <-closeCh:
			killed := a.killWorkerLocked()
			<-done
			if killed != nil {
				_ = killed.cmd.Wait()
			}
			return info, false
		}
	}
	return info, false
}

func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			return nil, io.ErrShortBuffer
		}
		buf = append(buf, frag...)
		if err != bufio.ErrBufferFull {
			return buf, err
		}
	}
}
