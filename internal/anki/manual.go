package anki

import (
	"context"
	"encoding/base64"
	"slices"
	"sort"
	"strconv"
	"strings"

	"karasu/internal/private"
)

type manualNote struct {
	ID     int64  `json:"noteId"`
	Model  string `json:"modelName"`
	Fields map[string]struct {
		Value string `json:"value"`
		Order int    `json:"order"`
	} `json:"fields"`
}
type Description struct {
	ID       int64    `json:"id"`
	Model    string   `json:"model"`
	Word     string   `json:"word"`
	Sentence string   `json:"sentence"`
	Fields   []string `json:"fields"`
	Occupied []string `json:"occupied"`
}
type Manual struct {
	Action  string `json:"action"`
	Note    string `json:"note"`
	Field   string `json:"field"`
	Append  bool   `json:"append"`
	Deck    string `json:"deck"`
	Meaning string `json:"meaning"`
}

func describe(n manualNote) Description {
	field := func(names ...string) string {
		for _, k := range names {
			if f, ok := n.Fields[k]; ok {
				if v := private.Head(plain(f.Value), 100); v != "" {
					return v
				}
			}
		}
		return ""
	}
	d := Description{ID: n.ID, Model: n.Model, Occupied: []string{}, Fields: []string{},
		Word:     field("Expression", "Word", "単語", "Front", "Vocabulary", "词汇"),
		Sentence: field("Sentence", "Example", "例文", "例句")}
	for k, f := range n.Fields {
		if d.Word == "" && f.Order == 0 {
			d.Word = private.Head(plain(f.Value), 100)
		}
		switch strings.ToLower(strings.ReplaceAll(k, " ", "")) {
		case "sentenceaudio", "examplesentenceaudio", "sentence_audio", "句子音频", "例文音声", "文音声", "例句音频", "例句音聲", "音频", "audio", "back":
			d.Fields = append(d.Fields, k)
			if strings.TrimSpace(f.Value) != "" {
				d.Occupied = append(d.Occupied, k)
			}
		}
	}
	if d.Word == "" {
		d.Word = "无标题"
	}
	slices.Sort(d.Fields)
	score := func(s string) bool { return strings.EqualFold(strings.ReplaceAll(s, " ", ""), "sentenceaudio") }
	sort.SliceStable(d.Fields, func(i, j int) bool { return score(d.Fields[i]) && !score(d.Fields[j]) })
	return d
}

func (c *Client) Decks(ctx context.Context) ([]string, error) {
	var names []string
	err := c.call(ctx, false, "deckNames", nil, &names)
	return names, err
}
func (c *Client) recentIDs(ctx context.Context) ([]int64, error) {
	var ids []int64
	if err := c.call(ctx, false, "findNotes", object{"query": "added:2"}, &ids); err != nil {
		return nil, err
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	return ids[:min(20, len(ids))], nil
}
func (c *Client) Recent(ctx context.Context) ([]Description, error) {
	ids, err := c.recentIDs(ctx)
	result := []Description{}
	if err != nil || len(ids) == 0 {
		return result, err
	}
	var notes []manualNote
	if err = c.call(ctx, false, "notesInfo", object{"notes": ids}, &notes); err != nil {
		return nil, err
	}
	for _, n := range notes {
		if d := describe(n); len(d.Fields) > 0 {
			result = append(result, d)
		}
	}
	return result, nil
}

func (c *Client) Send(ctx context.Context, x Manual, text string, audio []byte) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, filename := base64.StdEncoding.EncodeToString(audio), clipName(audio)
	switch x.Action {
	case "create":
		decks, err := c.Decks(ctx)
		if err != nil {
			return 0, err
		}
		var names []string
		if !slices.Contains(decks, x.Deck) || c.call(ctx, false, "modelFieldNames", object{"modelName": "Basic"}, &names) != nil ||
			len(names) < 2 || names[0] != "Front" || names[1] != "Back" {
			return 0, private.Problem("请检查所选牌组和 Basic 模板。")
		}
		show := func(v string) string { return strings.ReplaceAll(quote(v), "\n", "<br>") }
		back := show(private.Head(x.Meaning, 2000))
		if back != "" {
			back += "<br>"
		}
		payload := object{"deckName": x.Deck, "modelName": "Basic", "fields": object{"Front": show(text), "Back": back},
			"tags": []string{"karasu"}, "options": object{"allowDuplicate": false},
			"audio": []object{{"filename": filename, "data": data, "fields": []string{"Back"}}}}
		var id int64
		if err := c.call(ctx, false, "addNote", object{"note": payload}, &id); err != nil {
			return 0, err
		}
		if id <= 0 {
			return 0, offline
		}
		return id, nil
	case "attach":
		id, err := strconv.ParseInt(x.Note, 10, 64)
		if err != nil || id <= 0 {
			return 0, private.Problem("请选择有效笔记。")
		}
		ids, err := c.recentIDs(ctx)
		if err != nil {
			return 0, err
		}
		if !slices.Contains(ids, id) {
			return 0, private.Problem("笔记已不在最近的列表中。请刷新后重试。")
		}
		get := func() (string, error) {
			var notes []manualNote
			if err := c.call(ctx, false, "notesInfo", object{"notes": []int64{id}}, &notes); err != nil {
				return "", err
			}
			if len(notes) != 1 || notes[0].ID != id || !slices.Contains(describe(notes[0]).Fields, x.Field) {
				return "", private.Problem("没有找到目标字段。")
			}
			return notes[0].Fields[x.Field].Value, nil
		}
		old, err := get()
		if err != nil {
			return 0, err
		}
		if strings.Contains(old, "[sound:"+filename+"]") {
			return 0, private.Problem("这条笔记已有此音频。")
		}
		if strings.TrimSpace(old) != "" && !x.Append {
			return 0, private.Problem("字段已有内容。请刷新后选择追加。")
		}
		var stored string
		if err = c.call(ctx, false, "storeMediaFile", object{"filename": filename, "data": data, "deleteExisting": false}, &stored); err != nil || !fileRE.MatchString(stored) {
			return 0, private.Problem("Anki 未确认保存音频。")
		}
		if v, e := get(); e != nil || v != old {
			return 0, private.Problem("笔记已变更，请刷新。")
		}
		next := old
		if strings.TrimSpace(old) != "" {
			next += "<br>"
		}
		next += "[sound:" + stored + "]"
		if err = c.call(ctx, false, "updateNoteFields", object{"note": object{"id": id, "fields": object{x.Field: next}}}, nil); err != nil {
			return 0, err
		}
		if v, e := get(); e != nil || v != next {
			return 0, private.Problem("请在 Anki 中确认保存结果。")
		}
		return id, nil
	}
	return 0, private.Problem("未知制卡方式。")
}
