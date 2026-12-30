package anki

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"karasu/internal/private"
)

const offline = private.Problem("请先打开 Anki，确认已启用 AnkiConnect。")

var changed = errors.New("note changed")
var fileRE = regexp.MustCompile(`^[A-Za-z0-9 _().-]+\.mp3$`)

type object = map[string]any
type Client struct {
	mu        sync.Mutex
	base, key string
	http      *http.Client
}

func NewClient(port int, key string) *Client {
	c := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 7 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{base: "http://127.0.0.1:" + strconv.Itoa(port), key: key, http: c}
}

func hash(b []byte) string     { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func clipName(b []byte) string { return "karasu-" + hash(b)[:20] + ".mp3" }

func (c *Client) call(ctx context.Context, rpc bool, action string, params object, out any) error {
	if params == nil {
		params = object{}
	}
	data := object{"action": action, "version": 6, "params": params}
	path := "/"
	if rpc {
		data = object{"jsonrpc": "2.0", "id": 1, "method": action, "params": params}
		path = "/api/v1"
	} else if c.key != "" {
		data["key"] = c.key
	}
	b, err := json.Marshal(data)
	if err != nil {
		return offline
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+path, bytes.NewReader(b))
	if err != nil {
		return offline
	}
	req.Header.Set("Content-Type", "application/json")
	if rpc && c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return offline
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
	}()
	if resp.StatusCode != 200 {
		return offline
	}
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&reply) != nil {
		return offline
	}
	if len(reply.Error) > 0 && string(reply.Error) != "null" {
		var e struct {
			Data struct {
				Type string `json:"type"`
			} `json:"data"`
		}
		if rpc && json.Unmarshal(reply.Error, &e) == nil && e.Data.Type == "notFound" && (action == "notes.get" || action == "notes.update") {
			return changed
		}
		if !rpc {
			return private.Problem("AnkiConnect 未完成此操作，请检查牌组、字段和重复卡片。")
		}
		return offline
	}
	if len(reply.Result) == 0 {
		return offline
	}
	if out != nil && json.Unmarshal(reply.Result, out) != nil {
		return offline
	}
	return nil
}

type collection struct {
	c       *Client
	Profile string          `json:"profile"`
	Session json.RawMessage `json:"session"`
}

func (c *Client) open(ctx context.Context) (collection, error) {
	col := collection{c: c}
	if c.call(ctx, true, "collection.get", nil, &col) != nil || len(col.Session) == 0 || string(col.Session) == "null" || col.Profile == "" {
		return col, offline
	}
	return col, nil
}
func (col collection) note(ctx context.Context, id int64) (note, error) {
	var n note
	s := strconv.FormatInt(id, 10)
	err := col.c.call(ctx, true, "notes.get", object{"session": col.Session, "id": s}, &n)
	if err == nil && (n.ID != s || n.Fields == nil) {
		return n, changed
	}
	return n, err
}

func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	ca, errA := json.Marshal(va)
	cb, errB := json.Marshal(vb)
	return errA == nil && errB == nil && bytes.Equal(ca, cb)
}

func (col collection) store(ctx context.Context, mp3 []byte) (string, error) {
	var job struct {
		Operation json.RawMessage `json:"operationId"`
	}
	digest := hash(mp3)
	params := object{"session": col.Session, "filename": "karasu-" + digest[:20] + ".mp3", "source": object{"data": base64.StdEncoding.EncodeToString(mp3)}, "collision": "rename"}
	if col.c.call(ctx, true, "media.store", params, &job) != nil || len(job.Operation) == 0 {
		return "", offline
	}
	for _, delay := range []int{0, 60, 150, 350, 800, 1600} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return "", offline
			case <-time.After(time.Duration(delay) * time.Millisecond):
			}
		}
		var receipt struct {
			Session json.RawMessage `json:"session"`
			State   string          `json:"state"`
			Result  struct {
				SHA  string `json:"sha256"`
				File string `json:"filename"`
			} `json:"result"`
		}
		if col.c.call(ctx, true, "operations.get", object{"operationId": job.Operation}, &receipt) != nil || !sameJSON(receipt.Session, col.Session) {
			return "", offline
		}
		if receipt.State == "succeeded" {
			if receipt.Result.SHA != digest || !fileRE.MatchString(receipt.Result.File) {
				return "", changed
			}
			return "[sound:" + receipt.Result.File + "]", nil
		}
		if receipt.State != "queued" && receipt.State != "running" {
			break
		}
	}
	return "", offline
}
func (col collection) update(ctx context.Context, id int64, fields map[string]string) error {
	s := strconv.FormatInt(id, 10)
	var n note
	if err := col.c.call(ctx, true, "notes.update", object{"session": col.Session, "id": s, "patch": object{"fields": fields}}, &n); err != nil {
		return err
	}
	if n.ID != s {
		return offline
	}
	for name, value := range fields {
		if n.Fields[name] != value {
			return offline
		}
	}
	return nil
}
