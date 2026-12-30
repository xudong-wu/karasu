package study

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"karasu/internal/ai"
	"karasu/internal/caption"
	"karasu/internal/private"
)

type mockDoer struct {
	mu      sync.Mutex
	calls   int
	bodies  []string
	handler func(call int, body string) (*http.Response, error)
}

func (m *mockDoer) Do(req *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.bodies = append(m.bodies, string(b))
	h := m.handler
	m.mu.Unlock()
	return h(n, string(b))
}

func sseJSONResponse(content string) *http.Response {
	chunk, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"delta": map[string]any{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": 120, "completion_tokens": 30},
	})
	body := "data: " + string(chunk) + "\n\ndata: [DONE]\n"
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func testEndpoint(t *testing.T, base string) ai.Endpoint {
	t.Helper()
	dir := t.TempDir()
	store, err := ai.NewStore(dir, Languages, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := ""
	if strings.HasPrefix(base, "https://") {
		key = private.Token(24)
	}
	s, err := store.Change(ai.Change{
		Action: "save",
		Profile: ai.Profile{
			Name:     "test",
			Provider: "chat",
			Model:    "proofreader",
			Base:     base,
		},
		Key: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := store.Resolve(ai.Selection{ID: s.Profiles[0].ID, Version: s.Profiles[0].Version})
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func TestProofreadAppliesEditsPreservesMetadataAndRespectsChecked(t *testing.T) {
	ep := testEndpoint(t, "http://127.0.0.1:11434")
	frame0, frame1 := 1.5, 4.5
	score0 := 0.92
	rows := []caption.Row{
		{Start: 0.0, End: 3.0, Text: "今日はいい天気ですね。", Checked: true, Star: true, Frame: &frame0, Box: []float64{0.1, 0.8, 0.9, 0.95}, Score: &score0},
		{Start: 3.1, End: 6.0, Text: "東京え行きます。", Checked: false, Star: true, Frame: &frame1, Box: []float64{0.1, 0.8, 0.9, 0.95}},
		{Start: 6.1, End: 9.0, Text: "また明日会いましょう。", Checked: false},
	}
	screens := []ScreenHint{
		{Start: 3.0, End: 5.8, Lines: []string{"東京へ行きます。"}},
	}

	mock := &mockDoer{
		handler: func(call int, body string) (*http.Response, error) {
			if !strings.Contains(body, "東京へ行きます。") {
				t.Errorf("expected OCR hint in prompt body")
			}
			// Model tries to edit locked row 0 AND valid row 1; row 0 must be rejected.
			return sseJSONResponse("```json\n{\"edits\":[{\"i\":0,\"text\":\"勝手に書き換え\"},{\"i\":1,\"text\":\"東京へ行きます。\"}]}\n```"), nil
		},
	}

	var seenProgress []ProofreadProgress
	res, err := Proofread(context.Background(), ep, mock, rows, screens, ProofreadOptions{SkipChecked: true}, func(p ProofreadProgress) {
		seenProgress = append(seenProgress, p)
	})
	if err != nil {
		t.Fatalf("Proofread failed: %v", err)
	}
	if res.Changed != 1 || res.FailedChunks != 0 || res.TotalChunks != 1 {
		t.Fatalf("unexpected result summary: %+v", res)
	}
	if rows[1].Text != "東京え行きます。" {
		t.Fatalf("input rows slice was mutated")
	}
	if res.Rows[0].Text != "今日はいい天気ですね。" || !res.Rows[0].Checked || !res.Rows[0].Star {
		t.Fatalf("checked row was modified: %+v", res.Rows[0])
	}
	if res.Rows[1].Text != "東京へ行きます。" || res.Rows[1].Start != 3.1 || res.Rows[1].End != 6.0 || !res.Rows[1].Star || res.Rows[1].Frame == nil || *res.Rows[1].Frame != 4.5 {
		t.Fatalf("row 1 metadata not preserved: %+v", res.Rows[1])
	}
	if len(seenProgress) != 1 || seenProgress[0] != (ProofreadProgress{Done: 1, Total: 1, Changed: 1}) {
		t.Fatalf("unexpected progress: %+v", seenProgress)
	}
	if res.Usage["prompt_tokens"] != 120 || res.Usage["completion_tokens"] != 30 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}

	// Now include checked rows (SkipChecked: false) and verify row 0 can be edited.
	resAll, err := Proofread(context.Background(), ep, mock, rows, screens, ProofreadOptions{SkipChecked: false}, nil)
	if err != nil {
		t.Fatalf("Proofread all failed: %v", err)
	}
	if resAll.Changed != 2 || resAll.Rows[0].Text != "勝手に書き換え" {
		t.Fatalf("expected checked row to be editable when SkipChecked=false: %+v", resAll)
	}
}

func TestProofreadRejectsHallucinationsAndMetaChatter(t *testing.T) {
	rows := []caption.Row{
		{Start: 0, End: 2, Text: "これは日本語の字幕テストです。"},
		{Start: 2, End: 4, Text: "短い文です。"},
		{Start: 4, End: 6, Text: "普通のセリフです。"},
		{Start: 6, End: 8, Text: "もう一つのセリフです。"},
	}
	editable := map[int]struct{}{0: {}, 1: {}, 2: {}, 3: {}}
	raw := `{"edits":[
		{"i":0,"text":"短すぎ"},
		{"i":1,"text":"修正: 短い文です。"},
		{"i":2,"text":"普通のセリフです。\n勝手に改行"},
		{"i":3,"text":"もう一つのセリフです。これはモデルが勝手に長く書き足してしまった文章であり、原文の長さを大きく超えています。"},
		{"i":99,"text":"範囲外"}
	]}`
	edits, err := parseProofreadEdits(raw, editable, rows)
	if err != nil {
		t.Fatalf("parseProofreadEdits error: %v", err)
	}
	if len(edits) != 0 {
		t.Fatalf("expected all hallucinated edits to be rejected, got: %+v", edits)
	}
}

func TestProofreadRetriesMalformedJSONAndPreservesPartialSuccess(t *testing.T) {
	oldDelay := proofreadRetryDelay
	proofreadRetryDelay = time.Millisecond
	defer func() { proofreadRetryDelay = oldDelay }()

	ep := testEndpoint(t, "http://127.0.0.1:11434")
	// Build 40 rows so we get 2 chunks (35 + 5).
	rows := make([]caption.Row, 40)
	for i := range rows {
		rows[i] = caption.Row{Start: float64(i), End: float64(i) + 0.9, Text: "テストの文章です。"}
	}
	rows[1].Text = "テストの文しょうです。"

	mock := &mockDoer{
		handler: func(call int, body string) (*http.Response, error) {
			switch call {
			case 1:
				// Chunk 1 attempt 1: malformed output
				return sseJSONResponse("not valid json at all"), nil
			case 2:
				// Chunk 1 attempt 2: valid JSON after retry
				return sseJSONResponse(`{"edits":[{"i":1,"text":"テストの文章です。"}]}`), nil
			default:
				// Chunk 2 both attempts: malformed output -> kept as-is, failedChunks=1
				return sseJSONResponse("still broken"), nil
			}
		},
	}

	res, err := Proofread(context.Background(), ep, mock, rows, nil, ProofreadOptions{SkipChecked: true}, nil)
	if err != nil {
		t.Fatalf("expected partial success, got err: %v", err)
	}
	if res.TotalChunks != 2 || res.Changed != 1 || res.FailedChunks != 1 {
		t.Fatalf("unexpected partial result: %+v", res)
	}
	if res.Rows[1].Text != "テストの文章です。" {
		t.Fatalf("chunk 1 edit missing: %q", res.Rows[1].Text)
	}
}

func TestProofreadZeroEditsAndFastFailOnAuthError(t *testing.T) {
	ep := testEndpoint(t, "https://fixture.invalid")
	rows := []caption.Row{
		{Start: 0, End: 2, Text: "きれいな日本語です。"},
	}

	okMock := &mockDoer{
		handler: func(call int, body string) (*http.Response, error) {
			return sseJSONResponse(`{"edits":[]}`), nil
		},
	}
	res, err := Proofread(context.Background(), ep, okMock, rows, nil, ProofreadOptions{SkipChecked: true}, nil)
	if err != nil || res.Changed != 0 || res.FailedChunks != 0 {
		t.Fatalf("unexpected zero-edit result: %+v %v", res, err)
	}

	authMock := &mockDoer{
		handler: func(call int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(""))}, nil
		},
	}
	if _, err := Proofread(context.Background(), ep, authMock, rows, nil, ProofreadOptions{SkipChecked: true}, nil); err == nil {
		t.Fatal("expected auth error")
	}
	if authMock.calls != 1 {
		t.Fatalf("401 should not retry, got %d calls", authMock.calls)
	}
}

func TestProofreadCancellation(t *testing.T) {
	ep := testEndpoint(t, "http://127.0.0.1:11434")
	rows := []caption.Row{{Start: 0, End: 2, Text: "テストです。"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mock := &mockDoer{
		handler: func(call int, body string) (*http.Response, error) {
			t.Error("should not call model on cancelled context")
			return sseJSONResponse(`{"edits":[]}`), nil
		},
	}
	if _, err := Proofread(ctx, ep, mock, rows, nil, ProofreadOptions{SkipChecked: true}, nil); err == nil {
		t.Fatal("expected context canceled error")
	}
}

func TestProofreadAdaptiveSplitBudgetAndPreamble(t *testing.T) {
	ep := testEndpoint(t, "http://127.0.0.1:11434")
	// 40 rows where every 4th row is editable and kept rows are long: chunk
	// sizing must count kept rows so span never explodes past proofreadChunkMaxRows.
	rows := make([]caption.Row, 60)
	for i := range rows {
		rows[i] = caption.Row{
			Start:   float64(i),
			End:     float64(i) + 0.9,
			Text:    "これは確認済みの長い字幕の文章です。",
			Checked: i%4 != 0,
		}
	}
	chunks := planProofreadChunks(rows, indexScreens(nil), ProofreadOptions{SkipChecked: true})
	for i, ch := range chunks {
		if len(ch.payload.Lines) > proofreadChunkMaxRows {
			t.Fatalf("chunk %d exceeded max span rows: %d", i, len(ch.payload.Lines))
		}
	}

	// Verify adaptive halving on finish_reason=length and preamble brace handling.
	two := []caption.Row{
		{Start: 0, End: 2, Text: "東京え行きます。"},
		{Start: 2, End: 4, Text: "大阪え行きます。"},
	}
	clippedResp := func() *http.Response {
		b := `data: {"choices":[{"delta":{"content":"{\"edits\":["},"finish_reason":"length"}]}` + "\n\ndata: [DONE]\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(b))}
	}
	mock := &mockDoer{
		handler: func(call int, body string) (*http.Response, error) {
			if !strings.Contains(body, `"max_tokens":4096`) {
				t.Errorf("expected proofread max_tokens override, got: %s", body)
			}
			switch call {
			case 1:
				return clippedResp(), nil
			case 2:
				return sseJSONResponse(`修正案 {1}: {"edits":[{"i":0,"text":"東京へ行きます。"}]}`), nil
			default:
				return sseJSONResponse(`{"edits":[{"i":1,"text":"大阪へ行きます。"}]}`), nil
			}
		},
	}
	res, err := Proofread(context.Background(), ep, mock, two, nil, ProofreadOptions{SkipChecked: true}, nil)
	if err != nil {
		t.Fatalf("adaptive split failed: %v", err)
	}
	if res.Changed != 2 || res.Rows[0].Text != "東京へ行きます。" || res.Rows[1].Text != "大阪へ行きます。" {
		t.Fatalf("unexpected split result: %+v", res)
	}
	// Control characters and newly introduced replacement characters are rejected.
	if _, ok := acceptEdit("普通です。", "普通\x00です。"); ok {
		t.Fatal("control char accepted")
	}
	if _, ok := acceptEdit("普通です。", "普通\uFFFDです。"); ok {
		t.Fatal("replacement char accepted")
	}
}
