// Package study anchors model requests to a fresh transcript snapshot.
package study

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"karasu/internal/caption"
	"karasu/internal/private"
)

type Selection struct {
	Key    string   `json:"key"`
	Track  string   `json:"track"`
	First  int      `json:"first"`
	Last   int      `json:"last"`
	Start  int      `json:"start"`
	End    int      `json:"end"`
	Lines  []string `json:"lines"`
	Nearby bool     `json:"nearby"`
}
type Context struct {
	Before   string `json:"before"`
	Focus    string `json:"focus"`
	After    string `json:"after"`
	Previous string `json:"previous"`
	Next     string `json:"next"`
	First    int    `json:"first"`
	Last     int    `json:"last"`
	Digest   string `json:"digest"`
	Forms    []Form `json:"forms"`
	hints    []string
}

// Preserve the serialized order and separators used in existing local
// conversation IDs. No lesson title, path, video URL or internal ID enters AI.
func writeQuoted(buf *bytes.Buffer, s string) {
	start := buf.Len()
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	// json.Encoder.Encode appends a single trailing newline.
	if n := buf.Len(); n > start && buf.Bytes()[n-1] == '\n' {
		buf.Truncate(n - 1)
	}
}
func (c Context) fingerprint() string {
	var buf bytes.Buffer
	buf.Grow(len(c.Before) + len(c.Focus) + len(c.After) + len(c.Previous) + len(c.Next) + 128)
	buf.WriteString(`{"before": `)
	writeQuoted(&buf, c.Before)
	buf.WriteString(`, "focus": `)
	writeQuoted(&buf, c.Focus)
	buf.WriteString(`, "after": `)
	writeQuoted(&buf, c.After)
	buf.WriteString(`, "previous": `)
	writeQuoted(&buf, c.Previous)
	buf.WriteString(`, "next": `)
	writeQuoted(&buf, c.Next)
	fmt.Fprintf(&buf, `, "first": %d, "last": %d}`, c.First, c.Last)
	return fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
}

func Anchor(rows []caption.Row, s Selection) (Context, error) {
	var c Context
	if s.First < 0 || s.Last < s.First || s.Last >= len(rows) || s.Last-s.First >= 8 {
		return c, private.Problem("请在最多 8 行连续字幕内选择。")
	}
	lines := make([]string, 0, s.Last-s.First+1)
	for _, r := range rows[s.First : s.Last+1] {
		lines = append(lines, r.Text)
	}
	if !slices.Equal(s.Lines, lines) {
		return c, private.Problem("原文已变更，请重新选取。")
	}
	last := utf8.RuneCountInString(lines[len(lines)-1])
	if s.Start < 0 || s.Start >= utf8.RuneCountInString(lines[0]) || s.End < 1 || s.End > last || s.First == s.Last && s.End <= s.Start {
		return c, private.Problem("选区无效，请重新选择。")
	}
	all := []rune(strings.Join(lines, ""))
	end := len(all) - last + s.End
	selected := string(all[s.Start:end])
	if strings.TrimSpace(selected) == "" || end-s.Start > 1000 {
		return c, private.Problem("请选取 1 至 1000 字的正文。")
	}
	left, right := string(all[:s.Start]), string(all[end:])
	for i := s.First - 1; i >= max(0, s.First-5); i-- {
		if rows[i+1].Start-rows[i].End > 2.5 || utf8.RuneCountInString(left) > 1400 {
			break
		}
		left = rows[i].Text + left
	}
	for i := s.Last + 1; i < min(s.Last+6, len(rows)); i++ {
		if rows[i].Start-rows[i-1].End > 2.5 || utf8.RuneCountInString(right) > 1400 {
			break
		}
		right += rows[i].Text
	}
	a, prior := 0, 0
	for _, m := range caption.EndMark.FindAllStringIndex(left, -1) {
		prior, a = a, m[1]
	}
	b := 0
	trimmedSel := strings.TrimRight(selected, " \t　")
	ends := caption.EndMark.FindAllStringIndex(trimmedSel, -1)
	if len(ends) == 0 || ends[len(ends)-1][1] != len(trimmedSel) {
		b = len(right)
		if m := caption.EndMark.FindStringIndex(right); m != nil {
			b = m[1]
		}
	}
	c = Context{First: s.First, Last: s.Last, Focus: selected, Before: private.Tail(left[a:], 560), After: private.Head(right[:b], 560), Forms: []Form{}}
	if s.Nearby {
		c.Previous = private.Tail(left[prior:a], 220)
		next := right[b:]
		if m := caption.EndMark.FindStringIndex(next); m != nil {
			next = next[:m[1]]
		}
		c.Next = private.Head(next, 220)
	}
	c.Digest = c.fingerprint()
	return c, nil
}
