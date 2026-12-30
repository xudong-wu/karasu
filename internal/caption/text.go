// Package caption implements the editable, timestamped text independent of video.
package caption

import (
	"fmt"
	"html"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
	"karasu/internal/private"
)

const MaxBytes = 8 << 20

type Row struct {
	Start     float64   `json:"start"`
	End       float64   `json:"end"`
	Text      string    `json:"text"`
	Recovered bool      `json:"recovered,omitempty"`
	Checked   bool      `json:"checked"`
	Star      bool      `json:"star"`
	Box       []float64 `json:"box,omitempty"`
	Frame     *float64  `json:"frame,omitempty"`
	Score     *float64  `json:"score,omitempty"`
}

// ScreenHint is a read-only on-screen OCR cue from screens.json used as
// auxiliary visual evidence when proofreading speech or auto-caption rows.
type ScreenHint struct {
	Start float64  `json:"start"`
	End   float64  `json:"end"`
	Lines []string `json:"lines"`
}

// CloneRows returns an independent deep copy of rows including Box/Frame/Score.
func CloneRows(rows []Row) []Row {
	if rows == nil {
		return nil
	}
	out := make([]Row, len(rows))
	for i, r := range rows {
		r.Box = slices.Clone(r.Box)
		if r.Frame != nil {
			v := *r.Frame
			r.Frame = &v
		}
		if r.Score != nil {
			v := *r.Score
			r.Score = &v
		}
		out[i] = r
	}
	return out
}

func Round(n float64) float64 { return math.Round(n*1000) / 1000 }

var (
	stamp     = regexp.MustCompile(`(?m)^[ \t]*((?:\d+:)?\d+:\d+[.,]\d+)[ \t]*-->[ \t]*((?:\d+:)?\d+:\d+[.,]\d+)[^\n]*\n`)
	blankLine = regexp.MustCompile(`\n[ \t]*\n`)
	cueIndex  = regexp.MustCompile(`^\d+$`)
	markup    = regexp.MustCompile(`<[^>]+>|\{\\[^}]*\}`)
	EndMark   = regexp.MustCompile(`[。！？!?]+[」』】”）]*`)
	newline   = regexp.MustCompile(`\s*\n\s*`)
)

func sec(s string) float64 {
	var total, part float64
	frac := 0.0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ':':
			total = total*60 + part
			part, frac = 0, 0
		case c == '.' || c == ',':
			frac = 0.1
		case c >= '0' && c <= '9':
			d := float64(c - '0')
			if frac > 0 {
				part += d * frac
				frac *= 0.1
			} else {
				part = part*10 + d
			}
		}
	}
	return Round(total*60 + part)
}

func endsSentence(s string) bool {
	for len(s) > 0 {
		r, n := utf8.DecodeLastRuneInString(s)
		switch r {
		case '」', '』', '】', '”', '）':
			s = s[:len(s)-n]
			continue
		case '。', '！', '？', '!', '?':
			return true
		default:
			return false
		}
	}
	return false
}

func Parse(raw []byte, duration float64) ([]Row, error) {
	invalid := private.Problem("请选择含有效时间码的 SRT 或 WebVTT 字幕。")
	if len(raw) == 0 || len(raw) > MaxBytes {
		return nil, private.Problem("字幕为空或大于 8 MB。")
	}
	if !utf8.Valid(raw) {
		var err error
		raw, err = japanese.ShiftJIS.NewDecoder().Bytes(raw)
		if err != nil {
			return nil, invalid
		}
	}
	text := strings.TrimPrefix(strings.ReplaceAll(string(raw), "\r", ""), "\ufeff")
	matches := stamp.FindAllStringSubmatchIndex(text, 50001)
	if len(matches) > 50000 {
		return nil, private.Problem("字幕超过五万行，请先分段。")
	}
	rows := make([]Row, 0, len(matches))
	var prev []string
	for i, idx := range matches {
		a, b := sec(text[idx[2]:idx[3]]), min(duration, sec(text[idx[4]:idx[5]]))
		if a >= b {
			continue
		}
		stop := len(text)
		if i+1 < len(matches) {
			stop = matches[i+1][0]
		}
		chunk := text[idx[1]:stop]
		if sep := blankLine.FindStringIndex(chunk); sep != nil {
			chunk = chunk[:sep[0]]
		} else if i+1 < len(matches) {
			// If a file omits blank lines between cues, strip a trailing
			// standalone SRT cue number immediately preceding the next stamp.
			trimmed := strings.TrimRight(chunk, " \t\n")
			if last := strings.LastIndexByte(trimmed, '\n'); last >= 0 && cueIndex.MatchString(strings.TrimSpace(trimmed[last+1:])) {
				chunk = trimmed[:last]
			}
		}
		var lines []string
		for _, line := range strings.Split(chunk, "\n") {
			s := line
			if strings.ContainsAny(s, "<{") {
				s = markup.ReplaceAllString(s, "")
			}
			if strings.IndexByte(s, '&') >= 0 {
				s = html.UnescapeString(s)
			}
			s = strings.TrimSpace(s)
			if s != "" {
				lines = append(lines, s)
			}
		}
		if len(lines) > 256 {
			return nil, invalid
		}
		fresh := lines
		if len(rows) > 0 && a >= rows[len(rows)-1].Start && a <= rows[len(rows)-1].End+.04 {
			for n := min(len(prev), len(lines)); n > 0; n-- {
				if slices.Equal(prev[len(prev)-n:], lines[:n]) {
					fresh = lines[n:]
					if len(fresh) == 0 {
						rows[len(rows)-1].End = max(b, rows[len(rows)-1].End)
					}
					break
				}
			}
		}
		prev = lines
		if len(fresh) > 0 {
			s := strings.Join(fresh, "\n")
			if utf8.RuneCountInString(s) > 4000 {
				return nil, private.Problem("单条字幕过长，请先分行。")
			}
			rows = append(rows, Row{Start: a, End: b, Text: s})
		}
	}
	if len(rows) == 0 {
		return nil, invalid
	}
	slices.SortStableFunc(rows, func(a, b Row) int {
		if a.Start < b.Start {
			return -1
		}
		if a.Start > b.Start {
			return 1
		}
		return 0
	})
	return rows, nil
}

func writeStamp(out *strings.Builder, t float64) {
	n := int64(math.Round(max(0, t) * 1e3))
	h := n / 3600000
	m := n / 60000 % 60
	s := n / 1000 % 60
	ms := n % 1000
	var buf [16]byte
	if h < 100 {
		buf[0] = byte('0' + h/10)
		buf[1] = byte('0' + h%10)
		buf[2] = ':'
		buf[3] = byte('0' + m/10)
		buf[4] = byte('0' + m%10)
		buf[5] = ':'
		buf[6] = byte('0' + s/10)
		buf[7] = byte('0' + s%10)
		buf[8] = ','
		buf[9] = byte('0' + ms/100)
		buf[10] = byte('0' + ms/10%10)
		buf[11] = byte('0' + ms%10)
		out.Write(buf[:12])
		return
	}
	fmt.Fprintf(out, "%02d:%02d:%02d,%03d", h, m, s, ms)
}

func Export(rows []Row, srt bool) string {
	var out strings.Builder
	size := len(rows)
	if srt {
		size += len(rows) * 38
	}
	for _, r := range rows {
		size += len(r.Text)
	}
	out.Grow(size)
	for i, r := range rows {
		if srt {
			out.WriteString(strconv.Itoa(i + 1))
			out.WriteByte('\n')
			writeStamp(&out, r.Start)
			out.WriteString(" --> ")
			writeStamp(&out, r.End)
			out.WriteByte('\n')
		}
		out.WriteString(r.Text)
		out.WriteByte('\n')
		if srt {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func cut(r Row) []Row {
	text := r.Text
	if strings.IndexByte(text, '\n') >= 0 {
		text = newline.ReplaceAllString(text, "")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	offset := 0
	var parts []string
	for _, idx := range EndMark.FindAllStringIndex(text, -1) {
		parts = append(parts, text[offset:idx[1]])
		offset = idx[1]
	}
	if offset < len(text) {
		parts = append(parts, text[offset:])
	}
	if len(parts) < 2 || r.End-r.Start < .15*float64(len(parts)) {
		parts = []string{text}
	}
	out := make([]Row, 0, len(parts))
	totalRunes := float64(utf8.RuneCountInString(text))
	from := r.Start
	cursor := 0
	for i, part := range parts {
		cursor += utf8.RuneCountInString(part)
		end := r.End
		if i < len(parts)-1 {
			fraction := float64(cursor) / totalRunes
			end = Round(max(from+.14, min(r.End-.14*float64(len(parts)-i-1), r.Start+(r.End-r.Start)*fraction)))
		}
		next := Row{Start: from, End: end, Text: strings.TrimSpace(part), Checked: r.Checked, Recovered: r.Recovered, Star: r.Star, Box: slices.Clone(r.Box)}
		if r.Score != nil {
			score := *r.Score
			next.Score = &score
		}
		if r.Frame != nil {
			frame := *r.Frame
			next.Frame = &frame
		} else {
			center := Round((from + end) / 2)
			next.Frame = &center
		}
		out = append(out, next)
		from = end
	}
	return out
}

// Sentences keeps original frames and boundaries wherever possible. Only
// internal splits need interpolation. Refine adjacent cuts using quiet gaps.
func Sentences(rows []Row, duration float64, peaks []int) []Row {
	out := make([]Row, 0, len(rows))
	prevRunes := 0
	for _, r := range rows {
		for _, part := range cut(r) {
			if part.Text == "" {
				continue
			}
			partRunes := utf8.RuneCountInString(part.Text)
			if len(out) > 0 {
				prev := &out[len(out)-1]
				gap := part.Start - prev.End
				if !endsSentence(prev.Text) && gap >= -.15 && gap < 1.15 && part.End > prev.End && part.End-prev.Start <= 40 && prevRunes+partRunes <= 260 {
					if prev.Text[len(prev.Text)-1] < 128 && part.Text[0] < 128 {
						prev.Text += " " + part.Text
						prevRunes += 1 + partRunes
					} else {
						prev.Text += part.Text
						prevRunes += partRunes
					}
					prev.End = part.End
					prev.Checked = prev.Checked && part.Checked
					prev.Recovered = prev.Recovered || part.Recovered
					prev.Star = prev.Star || part.Star
					continue
				}
			}
			out = append(out, part)
			prevRunes = partRunes
		}
	}
	if duration <= 0 || float64(len(peaks)) < duration*10 {
		return out
	}
	hz := float64(len(peaks)) / duration
	for i := 1; i < len(out); i++ {
		left, right := &out[i-1], &out[i]
		if math.Abs(right.Start-left.End) > .22 {
			continue
		}
		best, t := 36.0, right.Start
		for j := max(2, int((right.Start-.23)*hz)); j < min(len(peaks)-2, int((right.Start+.20)*hz)); j++ {
			when := float64(j) / hz
			score := 95 * math.Abs(when-right.Start)
			for _, p := range peaks[j-2 : j+3] {
				score += float64(min(60, p)) / 5
			}
			if score < best {
				best = score
				t = when
			}
		}
		if best < 36 && t > left.Start+.25 && t < right.End-.25 {
			left.End = Round(t)
			right.Start = left.End
		}
	}
	return out
}
