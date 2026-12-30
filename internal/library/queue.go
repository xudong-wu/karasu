package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"karasu/internal/diagnostics"
	"karasu/internal/private"
)

type running struct {
	cancel  context.CancelFunc
	message string
}
type QueueInfo struct {
	Running  int `json:"running"`
	Waiting  int `json:"waiting"`
	Delayed  int `json:"delayed"`
	Workers  int `json:"workers"`
	Capacity int `json:"capacity"`
}

func (s *Store) queueInfo() QueueInfo {
	t := s.idx.totals[0]
	return QueueInfo{Workers: s.limits.Workers, Capacity: s.limits.Queue, Running: len(s.active), Waiting: t.waiting, Delayed: t.delayed}
}
func (s *Store) Queue() QueueInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.queueInfo()
}
func (s *Store) queueFull() bool {
	q := s.queueInfo()
	return s.closed || q.Waiting+q.Running >= q.Capacity+q.Workers
}

// Waiters capture the current channel under mu. Closing it wakes every
// sleeping worker, including those waiting on a delayed retry.
func (s *Store) signal() {
	close(s.wake)
	s.wake = make(chan struct{})
}
func (s *Store) enqueue(e *entry) {
	e.State = "working"
	e.Phase = "queued"
	e.JobID = private.Token(10)
	e.Message = "已加入队列"
	e.QueuedAt = time.Now().UnixNano()
	e.NextAttempt = 0
	e.Attempt = 0
	prefs := s.options.Current()
	e.Recognition = &prefs
	e.Route = s.limits.Route()
}
func endJob(e *entry) {
	e.Phase = ""
	e.JobID = ""
	e.QueuedAt = 0
	e.NextAttempt = 0
	e.Recognition = nil
	e.Route = ""
	e.Attempt = 0
}
func markCancelled(e *entry) {
	endJob(e)
	clearSignedURL(e)
	e.State = "cancelled"
	e.Message = "已取消处理。原件和已有字幕已保留。"
}

// Cancel targets one generation, so a stale tab cannot stop a newer run.
func (s *Store) Cancel(id, jobID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return closed
	}
	e, err := s.read(id)
	if err != nil {
		return err
	}
	if e.State != "working" || jobID == "" || e.JobID != jobID {
		return Changed
	}
	run := s.active[id]
	if run == nil {
		markCancelled(&e)
	} else {
		e.Phase = "cancelling"
		e.Message = "正在取消…"
	}
	if err = s.saveMeta(e, false); err != nil {
		return err
	}
	if run != nil {
		run.cancel()
	}
	s.logs.Record(diagnostics.Cancelled, id, time.Time{})
	s.signal()
	return nil
}

// One directory has one Store lock. The durable phase is saved before
// dispatch. Recovery reconstructs the same queue even at a smaller capacity.
func (s *Store) claim(ctx context.Context) (Job, context.Context, <-chan struct{}, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := Job{}
	if ctx.Err() != nil || s.closed {
		return j, nil, s.wake, 0
	}
	id, minRetry, hasRetry := s.idx.nextDue(time.Now().UnixMilli())
	if id == "" {
		if hasRetry {
			return j, nil, s.wake, max(time.Millisecond, time.Until(time.UnixMilli(minRetry)))
		}
		return j, nil, s.wake, 0
	}
	e, err := s.read(id)
	if err != nil {
		// Skip an externally removed or unreadable entry without blocking the queue.
		s.idx.remove(id)
		s.logs.Record(diagnostics.Storage, id, time.Time{})
		return j, nil, s.wake, time.Millisecond
	}
	if e.State != "working" || (e.Phase != "queued" && e.Phase != "retry") {
		// Re-sync the derived index with the authoritative meta.json on disk.
		_ = s.indexEntry(e, false, false)
		return j, nil, s.wake, time.Millisecond
	}
	e.Phase = "running"
	e.Message = "正在准备处理"
	e.NextAttempt = 0
	e.Attempt++
	if err = s.saveMeta(e, false); err != nil {
		s.logs.Record(diagnostics.Storage, id, time.Time{})
		return j, nil, s.wake, 5 * time.Second
	}
	jobCtx, cancel := context.WithTimeout(ctx, time.Duration(s.limits.Timeout)*time.Minute)
	s.active[id] = &running{cancel: cancel}
	return s.job(e), jobCtx, nil, 0
}
func (s *Store) worker(ctx context.Context) {
	for ctx.Err() == nil {
		j, jobCtx, wake, delay := s.claim(ctx)
		if jobCtx != nil {
			s.run(jobCtx, j)
			continue
		}
		var timer <-chan time.Time
		if delay > 0 {
			timer = time.After(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-timer:
		}
	}
}
func (s *Store) progress(id string, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.active[id]; r != nil && r.message != msg {
		r.message = msg
		s.revision++
	}
}
func retryable(err error) bool {
	var f diagnostics.Failure
	if !errors.As(err, &f) {
		return false
	}
	switch f.Kind {
	case diagnostics.Reset, diagnostics.Timeout, diagnostics.DNS, diagnostics.Refused, diagnostics.Network, diagnostics.Limited, diagnostics.Worker:
		return true
	case diagnostics.HTTPError:
		return f.HTTP == 408 || f.HTTP >= 500 && f.HTTP <= 599
	}
	return false
}
func (s *Store) run(ctx context.Context, j Job) {
	start := time.Now()
	out, err := os.MkdirTemp(j.Dir, ".job-"+j.RunID+"-")
	fallback := diagnostics.Storage
	var r Result
	if err == nil {
		defer os.RemoveAll(out)
		r, err = s.process.Process(ctx, j, out, func(msg string) { s.progress(j.ID, msg) })
		if err != nil {
			fallback = diagnostics.VideoFailed
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { s.active[j.ID].cancel(); delete(s.active, j.ID); s.signal() }()
	e, readErr := s.read(j.ID)
	if readErr != nil || e.JobID != j.RunID || e.State != "working" {
		return
	}
	if !e.Loaded && e.URL != "" && hasSourceFile(j.Dir) {
		// Discard signed URLs immediately once the source video is saved locally.
		e.URL = ""
		e.Loaded = true
	}
	if e.Phase == "cancelling" {
		markCancelled(&e)
	} else if s.closed {
		// An unfinished job remains durable. Never convert shutdown into a
		// failed job or publish files from a cancelled process.
		if e.Loaded {
			_ = s.saveMeta(e, false)
		}
		return
	} else {
		if ctx.Err() != nil {
			err = diagnostics.Failure{Kind: diagnostics.JobTimeout}
		}
		if err == nil {
			err = s.commit(j, r)
			if err == nil {
				kind := diagnostics.Complete
				if r.NeedsReview || (!j.HasTracks && len(r.Tracks) == 0) {
					kind = diagnostics.Review
				}
				s.logs.Record(kind, j.ID, start)
				return
			}
		}
		s.logs.Failed(err, fallback, j.ID, start)
		if retryable(err) && e.Attempt > 0 && e.Attempt <= s.limits.Retries {
			delay := min(3600, s.limits.Delay<<(e.Attempt-1))
			e.Phase = "retry"
			e.NextAttempt = time.Now().Add(time.Duration(delay) * time.Second).UnixMilli()
			e.QueuedAt = time.Now().UnixNano()
			e.Message = fmt.Sprintf("临时错误，%d 秒后重试（%d/%d）", delay, e.Attempt, s.limits.Retries)
			s.logs.Record(diagnostics.Backoff, j.ID, time.Time{})
		} else {
			endJob(&e)
			clearSignedURL(&e)
			e.State = "error"
			e.Message = private.Message(err)
		}
	}
	if err := s.save(e); err != nil {
		s.logs.Record(diagnostics.Storage, j.ID, time.Time{})
	}
}
