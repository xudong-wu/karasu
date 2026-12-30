// Package anki links a recent Yomitan selection to an explicitly observed
// note insertion. The automatic path never searches the collection.
package anki

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"karasu/internal/library"
)

var (
	rtRE          = regexp.MustCompile(`(?is)<rt(?:\s[^>]*)?>.*?</rt>`)
	htmlRE        = regexp.MustCompile(`(?s)<[^>]*>|\[sound:[^\]]+\]`)
	quoteReplacer = strings.NewReplacer("[", "&#91;", "]", "&#93;")
)

func plain(s string) string {
	if strings.ContainsAny(s, "<[") {
		s = htmlRE.ReplaceAllString(rtRE.ReplaceAllString(s, ""), "")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = html.UnescapeString(s)
	}
	return strings.TrimSpace(s)
}
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, norm.NFKC.String(s))
}
func quote(s string) string {
	return quoteReplacer.Replace(html.EscapeString(s))
}

type note struct {
	ID   string `json:"id"`
	Type struct {
		Name string `json:"name"`
	} `json:"noteType"`
	Tags   []string          `json:"tags"`
	Fields map[string]string `json:"fields"`
}
type lookup struct {
	token, tab, surface string
	source              library.Source
}

func toHiragana(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x30A1 && r <= 0x30F6 {
			return r - 0x60
		}
		return r
	}, s)
}

func compatible(expr, reading, surface string) bool {
	s := toHiragana(surface)
	for _, raw := range []string{expr, reading} {
		if raw == "" {
			continue
		}
		word := toHiragana(raw)
		if strings.HasPrefix(s, word) {
			return true
		}
		if word == "いい" || word == "良い" {
			for _, form := range []string{"よ", "い", "良"} {
				if strings.HasPrefix(s, form) {
					return true
				}
			}
		}
		if strings.HasSuffix(word, "する") {
			base := word[:len(word)-len("する")]
			if strings.HasPrefix(s, base) {
				rest := s[len(base):]
				if strings.HasPrefix(rest, "し") || strings.HasPrefix(rest, "さ") || strings.HasPrefix(rest, "せ") || strings.HasPrefix(rest, "す") {
					return true
				}
			}
		}
		if strings.HasSuffix(word, "くる") {
			base := word[:len(word)-len("くる")]
			if strings.HasPrefix(s, base) {
				rest := s[len(base):]
				if strings.HasPrefix(rest, "き") || strings.HasPrefix(rest, "こ") || strings.HasPrefix(rest, "く") {
					return true
				}
			}
		}
		if strings.HasSuffix(word, "来る") {
			base := word[:len(word)-len("来る")]
			if strings.HasPrefix(s, base) && strings.HasPrefix(s[len(base):], "来") {
				return true
			}
		}
		ending, n := utf8.DecodeLastRuneInString(word)
		stem := word[:len(word)-n]
		if strings.ContainsRune("うくぐすつぬぶむるい", ending) && stem != "" && strings.HasPrefix(s, stem) && len(s) > len(stem) {
			return true
		}
	}
	return false
}
func bounded(full, short string) bool {
	if utf8.RuneCountInString(short) < 4 {
		return false
	}
	const punctuation = "「」『』\"'。!?….〜~"
	for pos := 0; pos < len(full); {
		i := strings.Index(full[pos:], short)
		if i < 0 {
			break
		}
		i += pos
		end := i + len(short)
		left, _ := utf8.DecodeLastRuneInString(full[:i])
		right, _ := utf8.DecodeRuneInString(full[end:])
		if (i == 0 || strings.ContainsRune(punctuation, left)) && (end == len(full) || strings.ContainsRune(punctuation, right)) {
			return true
		}
		pos = i + 1
	}
	return false
}
func hasTag(tags []string, want string) bool {
	return slices.ContainsFunc(tags, func(t string) bool {
		return strings.EqualFold(t, want)
	})
}

func (l lookup) rank(n note) int {
	audio, ok := n.Fields["SentenceAudio"]
	if !ok || strings.TrimSpace(audio) != "" || n.Type.Name != "Lapis" || !hasTag(n.Tags, "yomitan") {
		return 0
	}
	sentence := clean(plain(n.Fields["Sentence"]))
	if utf8.RuneCountInString(sentence) < 2 || !strings.Contains(sentence, l.surface) {
		return 0
	}
	full := clean(l.source.Text)
	if sentence != full && !bounded(full, sentence) {
		return 0
	}
	expr, reading := clean(plain(n.Fields["Expression"])), clean(plain(n.Fields["ExpressionReading"]))
	if !compatible(expr, reading, l.surface) {
		return 0
	}
	score := 1
	if sentence == full {
		score += 2
	}
	if l.surface == expr || l.surface == reading {
		score++
	}
	return score
}

// Wrap only an unambiguous captured fragment, preserving the dictionary's
// original HTML, emphasis, ruby and separate word-pronunciation fields.
func (l lookup) patch(n note, audio string) map[string]string {
	fields := map[string]string{"SentenceAudio": audio}
	capture := plain(n.Fields["Sentence"])
	text := l.source.Text
	if !l.source.Whole || capture == "" || text == capture || strings.Count(text, capture) != 1 {
		return fields
	}
	left, right, _ := strings.Cut(text, capture)
	wrap := func(s string) string { return strings.ReplaceAll(quote(s), "\n", "<br>") }
	for _, key := range []string{"Sentence", "SentenceFurigana"} {
		if v := n.Fields[key]; v != "" && clean(plain(v)) == clean(capture) {
			fields[key] = wrap(left) + v + wrap(right)
		}
	}
	return fields
}
