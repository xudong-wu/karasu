package study

import (
	"karasu/internal/caption"
	"strings"
	"testing"
)

func TestContextHonorsUnicodeOffsetsAndPrivacy(t *testing.T) {
	rows := []caption.Row{
		{Start: 0, End: 1, Text: "」「前の文。"},
		{Start: 1, End: 2, Text: "𠮷野さんも、休ん"},
		{Start: 2, End: 3, Text: "でから帰ろう。次の文。"},
		{Start: 7, End: 8, Text: "離れた文。"},
	}
	sel := Selection{Key: "private-secret", First: 1, Last: 2, Start: 6, End: 1, Lines: []string{rows[1].Text, rows[2].Text}}
	c, err := Anchor(rows, sel)
	if err != nil || c.Focus != "休んで" || c.Before != "𠮷野さんも、" || c.After != "から帰ろう。" || c.Previous != "" || c.Next != "" {
		t.Fatal(c, err)
	}
	ms, err := Messages(c, Conversation{Language: "zh-CN"})
	if err != nil || !strings.Contains(ms[0].Content, "简体中文") || strings.Contains(ms[1].Content, sel.Key) || strings.Contains(ms[1].Content, "次の文") {
		t.Fatal("prompt privacy or language")
	}
	sel.Nearby = true
	d, err := Anchor(rows, sel)
	if err != nil || !strings.HasSuffix(d.Previous, "前の文。") || d.Next != "次の文。" || c.Digest == d.Digest {
		t.Error("context bounds", d, err)
	}
	sel.Lines[0] = "changed"
	if _, err := Anchor(rows, sel); err == nil {
		t.Error("stale selection accepted")
	}
	sel.Lines[0] = rows[1].Text
	sel.End = 100
	if _, err := Anchor(rows, sel); err == nil {
		t.Error("invalid end offset accepted")
	}
}
func TestHistoryIsBoundedAndPinned(t *testing.T) {
	c := Context{Focus: "選択"}
	h := []Turn{{Answer: "original"}}
	for i := 0; i < 15; i++ {
		h = append(h, Turn{Question: "why", Answer: strings.Repeat("回", 500)})
	}
	h[len(h)-1].Answer = "last answer"
	q := Conversation{Language: "en", History: h, Question: "clarify"}
	ms, err := Messages(c, q)
	if err != nil || len(ms) > 14 || ms[2].Content != "original" || ms[len(ms)-2].Content != "last answer" || ms[len(ms)-1].Content != "clarify" || !strings.Contains(ms[0].Content, "English") {
		t.Fatal("incorrect history window", err)
	}
	for _, bad := range []Conversation{{Language: "xx"}, {Language: "en", Question: "no history"}, {Language: "ja", History: h}, {Language: "en", History: h, Question: strings.Repeat("字", 801)}} {
		if _, err := Messages(c, bad); err == nil {
			t.Error("invalid conversation accepted")
		}
	}
}
