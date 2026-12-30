package anki

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"karasu/internal/library"
	"karasu/internal/private"
	_ "modernc.org/sqlite"
)

// Shared, local-only schema. The add-on commits an ID before attempting the
// callback, so an interrupted reader can recover the event without an Anki scan.
const schema = `
PRAGMA busy_timeout=3000;
PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS desktop (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 pid INTEGER, born TEXT, profile TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS presence (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 pid INTEGER NOT NULL, profile TEXT NOT NULL, seen INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS lookups (
 token TEXT PRIMARY KEY, tab TEXT NOT NULL, profile TEXT NOT NULL,
 started INTEGER NOT NULL, until_ms INTEGER NOT NULL,
 surface TEXT NOT NULL, source TEXT NOT NULL,
 state TEXT NOT NULL DEFAULT 'open');
CREATE INDEX IF NOT EXISTS lookup_tab ON lookups(tab,state);
CREATE TABLE IF NOT EXISTS inbox (
 profile TEXT NOT NULL, nid INTEGER NOT NULL, nonce TEXT NOT NULL,
 due INTEGER NOT NULL, retries INTEGER NOT NULL DEFAULT 0,
 token TEXT, audio TEXT, outcome TEXT,
 PRIMARY KEY(profile,nid));
CREATE TABLE IF NOT EXISTS receipts (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, created INTEGER NOT NULL,
 tab TEXT NOT NULL, token TEXT NOT NULL, status TEXT NOT NULL,
 nid INTEGER NOT NULL, word TEXT NOT NULL);
`
const activeMS = 120000
const graceMS = 12000
const recoveryMS = 300000

type AudioSource interface {
	Audio(library.Source) ([]byte, error)
}
type Bridge struct {
	db          *sql.DB
	client      *Client
	audio       AudioSource
	mu          sync.Mutex
	changes     chan struct{}
	wake        chan struct{}
	cancel      context.CancelFunc
	done        chan struct{}
	lastCleanup int64
}

func checkLedgerFile(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return private.Problem("笔记队列路径或权限无效。")
	}
	return nil
}

func Open(dir string, c *Client, audio AudioSource) (*Bridge, error) {
	path := filepath.Join(dir, "bridge.sqlite3")
	for _, candidate := range []string{path, path + "-wal", path + "-shm"} {
		if err := checkLedgerFile(candidate); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(path),
		RawQuery: "_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_txlock=immediate",
	}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{db: db, client: c, audio: audio, changes: make(chan struct{}), wake: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	go b.run(ctx)
	return b, nil
}
func (b *Bridge) Close() error { b.cancel(); <-b.done; return b.db.Close() }
func (b *Bridge) signal() {
	b.mu.Lock()
	close(b.changes)
	b.changes = make(chan struct{})
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func processKey(pid int) string {
	if pid <= 0 {
		return ""
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(raw)
	index := strings.LastIndexByte(s, ')')
	if index < 0 {
		return ""
	}
	cols := strings.Fields(s[index+1:])
	if len(cols) < 20 || cols[0] == "Z" {
		return ""
	}
	return cols[19]
}

type querier interface{ QueryRow(string, ...any) *sql.Row }

func current(db querier) string {
	var pid int
	var born, profile string
	if db.QueryRow("SELECT pid,coalesce(born,''),profile FROM desktop WHERE singleton=1").Scan(&pid, &born, &profile) != nil || pid <= 0 {
		return ""
	}
	if born != "" {
		if processKey(pid) == born {
			return profile
		}
		// On a native Linux host sharing the same PID namespace as Anki, a
		// mismatch means the process exited or its PID was reused.
		if os.Getenv("KARASU_CONTAINER") != "1" && processKey(os.Getpid()) != "" {
			return ""
		}
	}
	// A container has a separate PID namespace. Accept a fresh add-on
	// heartbeat without giving it access to host processes. Updates still
	// require an exact live collection, session, note and selection match.
	var seen int64
	if db.QueryRow("SELECT seen FROM presence WHERE singleton=1 AND pid=? AND profile=?", pid, profile).Scan(&seen) != nil {
		return ""
	}
	if elapsed := time.Now().UnixMilli() - seen; elapsed < -2000 || elapsed > 40000 {
		return ""
	}
	return profile
}
func (b *Bridge) Ready() bool { return current(b.db) != "" }

var tabRE = regexp.MustCompile(`^[A-Za-z0-9_-]{20,80}$`)

const badTab = private.Problem("请刷新精读页再取词。")

func (b *Bridge) Begin(tab, surface string, src library.Source) (object, error) {
	if !tabRE.MatchString(tab) {
		return nil, badTab
	}
	surface = clean(surface)
	if surface == "" || utf8.RuneCountInString(surface) > 60 || !strings.Contains(clean(src.Text), surface) {
		return nil, private.Problem("请在一行日文内取词。")
	}
	token := private.Token(24)
	encoded, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	tx, err := b.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	_, err = tx.Exec("UPDATE lookups SET until_ms=min(until_ms,?) WHERE tab=? AND state='open'", now+graceMS, tab)
	if err != nil {
		return nil, err
	}
	profile := current(tx)
	if profile == "" {
		return nil, private.Problem("请打开 Anki 加载制卡插件，也可使用「手动制卡」。")
	}
	_, err = tx.Exec(`INSERT INTO lookups(token,tab,profile,started,until_ms,surface,source) VALUES(?,?,?,?,?,?,?)`,
		token, tab, profile, now, now+activeMS, surface, string(encoded))
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	b.signal()
	return object{"token": token, "ttl": activeMS / 1000}, nil
}

func (b *Bridge) Cancel(tab, token string, release bool) error {
	if !tabRE.MatchString(tab) {
		return badTab
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if release {
		_, err = tx.Exec("UPDATE lookups SET until_ms=min(until_ms,?) WHERE tab=? AND token=? AND state='open'", time.Now().UnixMilli()+graceMS, tab, token)
	} else {
		_, err = tx.Exec("UPDATE lookups SET state='cancelled' WHERE tab=? AND state IN ('open','claimed')", tab)
		if err == nil {
			_, err = tx.Exec(`UPDATE inbox SET outcome='cancelled' WHERE outcome IS NULL AND token IN
   (SELECT token FROM lookups WHERE tab=? AND state='cancelled')`, tab)
		}
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	b.signal()
	return nil
}

func (b *Bridge) Added(id int64, auth string) string {
	if id <= 0 || !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	rows, err := b.db.Query("SELECT nonce, outcome IS NOT NULL FROM inbox WHERE nid=?", id)
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var nonce string
		var finished bool
		if rows.Scan(&nonce, &finished) == nil && nonce != "" && subtle.ConstantTimeCompare([]byte(auth), []byte("Bearer "+nonce)) == 1 {
			if finished {
				return "duplicate"
			}
			b.signal()
			return "queued"
		}
	}
	return ""
}

type receipt struct {
	Seq    int64  `json:"seq"`
	Token  string `json:"token"`
	Status string `json:"status"`
	ID     int64  `json:"nid"`
	Word   string `json:"word"`
}

func (b *Bridge) snapshot(ctx context.Context, tab string, after int64) ([]receipt, int64, bool, error) {
	tx, err := b.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, false, err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT seq,token,status,nid,word FROM receipts WHERE tab=? AND seq>? ORDER BY seq", tab, after)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	records := []receipt{}
	for rows.Next() {
		var r receipt
		if err = rows.Scan(&r.Seq, &r.Token, &r.Status, &r.ID, &r.Word); err != nil {
			return nil, 0, false, err
		}
		records = append(records, r)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, false, err
	}
	var until int64
	var work bool
	err = tx.QueryRow(`SELECT coalesce(MAX(until_ms),0),EXISTS(
 SELECT 1 FROM inbox i JOIN lookups l ON l.profile=i.profile
 WHERE l.tab=? AND i.outcome IS NULL AND ((i.token=l.token AND l.state='claimed') OR
 (i.token IS NULL AND l.state='open' AND l.started<i.nid AND i.nid<=l.until_ms)))
 FROM lookups WHERE tab=? AND state='open'`, tab, tab).Scan(&until, &work)
	return records, until, work, err
}

func (b *Bridge) Wait(ctx context.Context, tab string, after int64) (object, error) {
	if !tabRE.MatchString(tab) || after < 0 {
		return nil, badTab
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		b.mu.Lock()
		changes := b.changes
		b.mu.Unlock()
		records, until, work, err := b.snapshot(ctx, tab, after)
		if err != nil {
			return nil, err
		}
		active := time.Until(time.UnixMilli(until))
		pending := work || active > 0
		delay := time.Until(deadline)
		if !pending || len(records) > 0 || delay <= 0 {
			return object{"pending": pending, "receipts": records}, nil
		}
		if !work {
			delay = min(delay, active)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-b.done:
			return object{"pending": false, "receipts": records}, nil
		case <-changes:
		case <-time.After(delay):
		}
	}
}
