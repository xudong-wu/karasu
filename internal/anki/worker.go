package anki

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"karasu/internal/library"
	"karasu/internal/private"
)

type event struct {
	profile      string
	nid          int64
	retries      int
	token, audio string
}

func (b *Bridge) candidates(e event) ([]lookup, error) {
	var rows *sql.Rows
	var err error
	if e.token != "" {
		rows, err = b.db.Query(`SELECT token,tab,surface,source FROM lookups WHERE token=? AND profile=? AND state='claimed'`, e.token, e.profile)
	} else {
		rows, err = b.db.Query(`SELECT token,tab,surface,source FROM lookups WHERE profile=? AND started<? AND until_ms>=?
   AND state='open' ORDER BY started DESC,rowid DESC`, e.profile, e.nid, e.nid)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []lookup
	for rows.Next() {
		var l lookup
		var data string
		if err = rows.Scan(&l.token, &l.tab, &l.surface, &data); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(data), &l.source) != nil {
			continue
		}
		list = append(list, l)
	}
	return list, rows.Err()
}
func (b *Bridge) finish(e event, status string, items []lookup, word string) error {
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE inbox SET outcome=? WHERE profile=? AND nid=? AND outcome IS NULL", status, e.profile, e.nid)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err = tx.Exec("UPDATE lookups SET state='done' WHERE token=? AND state='claimed'", e.token); err != nil {
		return err
	}
	tabs := map[string]bool{}
	for _, l := range items {
		if tabs[l.tab] {
			continue
		}
		tabs[l.tab] = true
		_, err = tx.Exec("INSERT INTO receipts(created,tab,token,status,nid,word) VALUES (?,?,?,?,?,?)", time.Now().UnixMilli(), l.tab, l.token, status, e.nid, private.Head(word, 60))
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	b.signal()
	return nil
}
func (b *Bridge) retry(e event) error {
	delay := []int64{350, 1000, 2000, 4000, 8000, 15000}
	due := min(time.Now().UnixMilli()+delay[min(len(delay)-1, max(0, e.retries))], e.nid+recoveryMS)
	_, err := b.db.Exec("UPDATE inbox SET due=?, retries=retries+1 WHERE profile=? AND nid=? AND outcome IS NULL", due, e.profile, e.nid)
	return err
}
func (b *Bridge) claim(e *event, l lookup) (bool, error) {
	tx, err := b.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE lookups SET state='claimed' WHERE token=? AND profile=? AND state='open'", l.token, e.profile)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	res, err = tx.Exec("UPDATE inbox SET token=? WHERE profile=? AND nid=? AND outcome IS NULL", l.token, e.profile, e.nid)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	e.token = l.token
	return true, nil
}

func bestMatches(candidates []lookup, n note) []lookup {
	var matches []lookup
	best := 0
	for _, l := range candidates {
		rank := l.rank(n)
		if rank == 0 || rank < best {
			continue
		}
		if rank > best {
			matches = nil
			best = rank
		}
		matches = append(matches, l)
	}
	return matches
}

func (b *Bridge) handle(ctx context.Context, e event) error {
	rows, err := b.candidates(e)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return b.finish(e, "unmatched", nil, "")
	}
	if time.Now().UnixMilli() >= e.nid+recoveryMS {
		return b.finish(e, "expired", rows, "")
	}
	if current(b.db) != e.profile {
		return b.retry(e)
	}
	b.client.mu.Lock()
	locked := true
	unlock := func() {
		if locked {
			b.client.mu.Unlock()
			locked = false
		}
	}
	defer unlock()
	col, err := b.client.open(ctx)
	if err != nil || hash([]byte(col.Profile)) != e.profile {
		return b.retry(e)
	}
	word := ""
	failed := func(err error) error {
		if errors.Is(err, offline) {
			return b.retry(e)
		}
		if errors.Is(err, changed) || errors.Is(err, library.Stale) {
			return b.finish(e, "changed", rows, word)
		}
		return b.finish(e, "failed", rows, word)
	}
	n, err := col.note(ctx, e.nid)
	if err != nil {
		return failed(err)
	}
	word = plain(n.Fields["Expression"])
	if e.token != "" {
		// Anki may have committed the previous update before the client lost its
		// response. Read back first to avoid duplicate writes and duplicate media.
		if e.audio != "" && n.Fields["SentenceAudio"] == e.audio {
			return b.finish(e, "attached", rows, word)
		}
		if rows[0].rank(n) == 0 {
			return b.finish(e, "changed", rows, word)
		}
	} else {
		rows = bestMatches(rows, n)
		if len(rows) == 0 {
			return b.finish(e, "unmatched", nil, "")
		}
		for _, l := range rows[1:] {
			if l.source != rows[0].source {
				return b.finish(e, "ambiguous", rows, word)
			}
		}
		rows = rows[:1]
		ok, err := b.claim(&e, rows[0])
		if err != nil {
			return err
		}
		if !ok {
			return b.finish(e, "cancelled", nil, "")
		}
	}
	l := rows[0]
	if e.audio == "" {
		// Extract the local clip without holding the AnkiConnect RPC mutex.
		unlock()
		clip, err := b.audio.Audio(l.source)
		if err != nil {
			return failed(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.client.mu.Lock()
		locked = true
		e.audio, err = col.store(ctx, clip)
		if err != nil {
			return failed(err)
		}
		res, err := b.db.Exec("UPDATE inbox SET audio=? WHERE profile=? AND nid=? AND outcome IS NULL", e.audio, e.profile, e.nid)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
	}
	fresh, err := col.note(ctx, e.nid)
	if err != nil {
		return failed(err)
	}
	if l.rank(fresh) == 0 {
		return b.finish(e, "changed", rows, word)
	}
	for _, name := range []string{"Expression", "Sentence", "SentenceFurigana", "ExpressionReading", "SentenceAudio"} {
		if n.Fields[name] != fresh.Fields[name] {
			return b.finish(e, "changed", rows, word)
		}
	}
	if items, err := b.candidates(e); err != nil {
		return err
	} else if len(items) == 0 {
		return b.finish(e, "cancelled", nil, "")
	}
	if current(b.db) != e.profile {
		return b.retry(e)
	}
	if time.Now().UnixMilli() >= e.nid+recoveryMS {
		return b.finish(e, "expired", rows, word)
	}
	if err = col.update(ctx, e.nid, l.patch(fresh, e.audio)); err != nil {
		return failed(err)
	}
	return b.finish(e, "attached", rows, word)
}

func (b *Bridge) cleanup(now int64) error {
	cutoff := now - recoveryMS
	for _, q := range []string{
		"DELETE FROM inbox WHERE nid<? AND outcome IS NOT NULL",
		"DELETE FROM receipts WHERE created<?",
		"DELETE FROM lookups WHERE until_ms<? AND token NOT IN (SELECT token FROM inbox WHERE outcome IS NULL AND token IS NOT NULL)",
	} {
		if _, err := b.db.Exec(q, cutoff); err != nil {
			return err
		}
	}
	b.lastCleanup = now
	return nil
}

// Anki is contacted only for a specific pending ID. This safety sweep is a
// local SQLite read, used to recover missed callbacks and expired registrations.
func (b *Bridge) step(ctx context.Context) (time.Duration, error) {
	now := time.Now().UnixMilli()
	if now-b.lastCleanup >= 60_000 {
		if err := b.cleanup(now); err != nil {
			return 0, err
		}
	}
	var e event
	err := b.db.QueryRow(`SELECT profile,nid,retries,coalesce(token,''),coalesce(audio,'') FROM inbox
  WHERE outcome IS NULL AND due<=? ORDER BY due,nid LIMIT 1`, now).Scan(&e.profile, &e.nid, &e.retries, &e.token, &e.audio)
	if err == nil {
		return 0, b.handle(ctx, e)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err := b.cleanup(now); err != nil {
		return 0, err
	}
	var due int64
	var active bool
	err = b.db.QueryRow(`SELECT coalesce(MIN(due),0),EXISTS(SELECT 1 FROM lookups WHERE state='open'
  AND until_ms>=?) FROM inbox WHERE outcome IS NULL`, now-30000).Scan(&due, &active)
	if err != nil {
		return 0, err
	}
	delay := time.Minute
	if active {
		delay = 3 * time.Second
	}
	if due > 0 {
		delay = min(delay, max(0, time.Until(time.UnixMilli(due))))
	}
	return delay, nil
}
func (b *Bridge) run(ctx context.Context) {
	defer close(b.done)
	for ctx.Err() == nil {
		delay, err := b.step(ctx)
		if err != nil {
			delay = 3 * time.Second
		}
		if delay == 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		case <-time.After(delay):
		}
	}
}
