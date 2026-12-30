package config

import (
	"karasu/internal/private"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://unintended:8900")
	for _, v := range []string{"", "http://localhost:8080", "http://proxy:3128", "http://[::1]:1234"} {
		t.Setenv("KARASU_YOUTUBE_PROXY", v)
		if s, err := YouTubeProxy(); s != v || err != nil {
			t.Fatal(v, err)
		}
	}
	for _, v := range []string{"http://token@host:12", "http://127.0.0.1:80/foo", "http://missing-port.invalid", "https://bad:1", "http://x:0", "http://x:88888", "http://x:8?key", "http://x:8#key", "http://x:9\n"} {
		t.Setenv("KARASU_YOUTUBE_PROXY", v)
		if s, err := YouTubeProxy(); s != "" || err == nil || strings.Contains(err.Error(), v) {
			t.Error("proxy check", v)
		}
	}
}

func TestOperatorTargets(t *testing.T) {
	for _, w := range []Worker{{Host: "-oX", Python: "bin/python"}, {Host: "study", Python: "../python"}, {Host: "study", Python: "/bin/python"}, {Host: "study", Python: "bin/python;pwd"}, {Host: "study name", Python: "python"}, {Python: "relative/path"}} {
		if (Runtime{Video: []Worker{w}}).Validate() == nil {
			t.Error("accepted unsafe worker", w)
		}
	}
	for _, addr := range []string{"a:0", "bad name:33", "-a:22", "invalid", "a:99999"} {
		if (Runtime{SSH: map[string]Target{addr: {}}}).Validate() == nil {
			t.Error("accepted invalid target", addr)
		}
	}
	good := Runtime{Video: []Worker{{Host: "study", Python: ".venv/bin/python"}, {Python: "/bin/python"}}, SSH: map[string]Target{"study:8080": {Command: []string{"bin/llama-server", "-m", "models/test.gguf"}, LibraryPath: []string{"lib"}}}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
}
func TestRuntimeDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KARASU_INTEGRATED", "")
	if r, err := Read(dir); err != nil || len(r.Video) != 0 || r.Morphology != "" {
		t.Fatal("unexpected execution enabled", err)
	}
	t.Setenv("KARASU_INTEGRATED", "1")
	if r, err := Read(dir); err != nil || len(r.Video) != 1 || !r.Video[0].OCR || r.Morphology == "" {
		t.Fatal("integrated worker missing", err)
	}
	file := filepath.Join(dir, "runtime.json")
	if err := private.Save(file, Runtime{}); err != nil {
		t.Fatal(err)
	}
	if r, err := Read(dir); err != nil || len(r.Video) != 0 {
		t.Fatal("failed to override built-in workers")
	}
	for _, s := range []string{`{"executable":"bad"}`, `{} {}`, `{"morphology":"../path"}`} {
		if err := private.Write(file, []byte(s)); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(dir); err == nil {
			t.Error("accepted invalid settings")
		}
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Error("loose permissions")
	}
}
