package media

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"karasu/internal/config"
	"karasu/internal/inference"
	"karasu/internal/library"
)

type emptyImageBackend struct{}

func (emptyImageBackend) Infer(context.Context, inference.Request, inference.Progress) (json.RawMessage, error) {
	return json.RawMessage(`{"lines":[]}`), nil
}

func TestBridgeRefusesUnselectedInput(t *testing.T) {
	for _, op := range []string{"transcribe", "read", "locate", "gate", "line", "custom"} {
		b := inferenceBridge{speech: op != "transcribe", ocr: op == "transcribe"}
		input := strings.NewReader("private")
		if err := b.exchange(input, event{Infer: op, Size: 7}); err == nil || input.Len() != 7 {
			t.Fatal("accepted unrelated media", op)
		}
	}
}

func TestValidateSource(t *testing.T) {
	good := "https://www.youtube.com/watch?v=AbCde-1_234"
	for _, s := range []string{good + "&t=1", "https://youtu.be/AbCde-1_234", "https://youtube.com/shorts/AbCde-1_234"} {
		if v, e := Validate(s); v != good || e != nil {
			t.Fatalf("canonicalization %q %v", v, e)
		}
	}
	for _, s := range []string{"file:///tmp/a", "https://user@example.org/movie", "https://youtu.be/too-short", "http://127.0.0.1/a", "https://example.org:4444/m"} {
		if _, e := Validate(s); e == nil {
			t.Fatalf("allowed %q", s)
		}
	}
}
func TestVideoPipeline(t *testing.T) {
	python := os.Getenv("KARASU_TEST_PYTHON")
	if python == "" {
		t.Skip("optional isolated video worker test")
	}
	dir, out := t.TempDir(), t.TempDir()
	t.Setenv("PYTHONDONTWRITEBYTECODE", "1")
	ff, err := exec.Command(python, "-c", "import imageio_ffmpeg;print(imageio_ffmpeg.get_ffmpeg_exe())").Output()
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(dir, "source.mkv")
	cmd := exec.Command(strings.TrimSpace(string(ff)), "-v", "error", "-f", "lavfi", "-i", "color=size=320x200:rate=10:d=3",
		"-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono:d=3", "-c:v", "mpeg4", "-c:a", "pcm_s16le", "-shortest", in)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(b), err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sidecar.srt"), []byte("1\n00:00:00,500 --> 00:00:02,500\n喫茶店で休もう。\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	j := library.Job{ID: "123456abcdef", Dir: dir, Mode: "ocr", Box: []float64{.02, .72, .98, .96}, Bright: true}
	p := Processor{Workers: []config.Worker{{Python: python, OCR: true}}, Inference: &inference.Router{OCR: emptyImageBackend{}}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := p.Process(ctx, j, out, func(v string) { t.Log(v) })
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Tracks) != 1 || r.Tracks[0].Rows[0].Text != "喫茶店で休もう。" || !r.Audio || r.File != "play.mp4" || !r.NeedsReview || len(r.Assets) != 4 {
		t.Fatalf("unexpected assets %v", r)
	}
	for _, name := range []string{"voice.mp3", "screens.json", "play.mp4", "peaks.json"} {
		if _, err := os.Stat(r.Assets[name]); err != nil {
			t.Fatal(name, err)
		}
	}
}
