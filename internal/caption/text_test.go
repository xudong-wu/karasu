package caption

import (
	"golang.org/x/text/encoding/japanese"
	"reflect"
	"strings"
	"testing"
)

func TestWebVTTAndSRTRoundTrip(t *testing.T) {
	vtt := "\ufeffWEBVTT\r\n\r\n00:00.100 --> 00:02.000 align:center\r\n<c>駅へ</c>\r\n\r\n00:02.000 --> 00:03.200\r\n駅へ\r\n行こう。&amp;\r\n\r\n00:03.200 --> 00:04.000\r\n行こう。&amp;\r\n"
	rows, err := Parse([]byte(vtt), 3.6)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{{Start: .1, End: 2, Text: "駅へ"}, {Start: 2, End: 3.6, Text: "行こう。&"}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rolling cues: %+v", rows)
	}
	raw := Export(rows, true)
	if !strings.Contains(raw, "00:00:00,100 --> 00:00:02,000") || Export(rows, false) != "駅へ\n行こう。&\n" {
		t.Error("export")
	}
	sj, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(sj, 5)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Error("Shift-JIS import", got, err)
	}
	for _, s := range []string{"", "missing time", "00:04.000 --> 00:02.000\n逆", "00:04.000 --> 00:09.000\n外", "00:00.000 --> 00:01.000\n" + strings.Repeat("字", 4001)} {
		if _, err := Parse([]byte(s), 3); err == nil {
			t.Error("invalid captions accepted")
		}
	}
}
func TestSentenceMerging(t *testing.T) {
	frame := .2
	src := []Row{{Text: "駅まで", Start: 0, End: 1, Checked: true, Frame: &frame}, {Text: "行こう。次は？", Start: 1.1, End: 4, Star: true}, {Text: "別の場面", Start: 7, End: 8}}
	got := Sentences(src, 8, nil)
	if len(got) != 3 || got[0].Text != "駅まで行こう。" || got[1].Text != "次は？" || got[2].Text != "別の場面" {
		t.Fatalf("%+v", got)
	}
	if got[0].Checked || !got[0].Star || got[0].Frame == nil || *got[0].Frame != frame || got[0].End != got[1].Start || src[0].Text != "駅まで" {
		t.Error("lost review flags or boundaries")
	}
}

func TestWhitespaceBlankLinesAndOutOfOrderCues(t *testing.T) {
	srt := "1\n00:00:03,000 --> 00:00:05,000\nはい\n \n2\n00:00:01,000 --> 00:00:02,000\nはい\n3\n00:00:06,000 --> 00:00:07,000\n次へ\n"
	rows, err := Parse([]byte(srt), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Start != 1 || rows[1].Start != 3 || rows[1].Text != "はい" || rows[2].Text != "次へ" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	if !strings.Contains(Export([]Row{{Start: -2, End: 1, Text: "a"}}, true), "00:00:00,000 --> 00:00:01,000") {
		t.Error("negative timestamp was not clamped")
	}
}
