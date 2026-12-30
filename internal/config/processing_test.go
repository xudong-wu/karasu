package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResourceLimits(t *testing.T) {
	l := Defaults()
	for _, field := range l.fields() {
		t.Run(field.name, func(t *testing.T) {
			for _, v := range []string{"-1", "9999999999", "oops"} {
				t.Setenv(field.name, v)
				if _, err := Resources(); err == nil {
					t.Fatal("accepted", v)
				}
			}
		})
	}
	t.Setenv("KARASU_WORKERS", "3")
	t.Setenv("KARASU_RETRIES", "0")
	t.Setenv("KARASU_MAX_VIDEO_MIB", "5120")
	t.Setenv("KARASU_TRANSFER_MINUTES", "45")
	v, err := Resources()
	if err != nil || v.Workers != 3 || v.Bytes() != 5<<30 || v.Retries != 0 || v.TransferTimeout() != 45*time.Minute {
		t.Fatal(v, err)
	}
	t.Setenv("KARASU_DEVICE", "arbitrary")
	if _, err = Resources(); err == nil {
		t.Fatal("unknown device")
	}
}
func TestMountedAdapterModels(t *testing.T) {
	root := t.TempDir()
	d := filepath.Join(root, "local-ct2")
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"model.bin", "config.json", "tokenizer.json", "vocabulary.txt"} {
		if len(discover(root, true, "cuda")) != 0 {
			t.Fatal("incomplete model offered")
		}
		if err := os.WriteFile(filepath.Join(d, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if len(discover(root, false, "cuda")) != 0 || len(discover(root, true, "cpu")) != 2 {
		t.Fatal("engine capabilities")
	}
	m := discover(root, true, "cuda")
	if len(m) != 1 || m[0].Provider != "faster-whisper" || m[0].ID != "local-ct2" {
		t.Fatal(m)
	}
	t.Setenv("KARASU_SPEECH_MODEL", "local-ct2")
	lim := Defaults()
	lim.Device = "cuda"
	if p, err := openProcessing(t.TempDir(), lim, root, true); err != nil || p.Current().Provider != "faster-whisper" {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(d, "config.json"), filepath.Join(d, "extra.json")); err != nil {
		t.Fatal(err)
	}
	if len(discover(root, true, "cuda")) != 0 {
		t.Fatal("linked model content offered")
	}
	if _, err := openProcessing(t.TempDir(), lim, root, true); err == nil {
		t.Fatal("invalid startup model")
	}
}
func TestRecognitionSettings(t *testing.T) {
	dir, models := t.TempDir(), t.TempDir()
	mdl := filepath.Join(models, "local.bin")
	if err := os.WriteFile(mdl, []byte("model"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mdl, filepath.Join(models, "link.bin")); err != nil {
		t.Fatal(err)
	}
	p, err := openProcessing(dir, Defaults(), models, false)
	if err != nil {
		t.Fatal(err)
	}
	def := p.Snapshot()
	if def.Default != Standard() || len(def.Available) != 2 {
		t.Fatal(def)
	}
	for _, name := range []string{"link.bin", "../test", "-h", "https://bad", "unknown.bin"} {
		r := def.Current
		r.Model = name
		if _, err = p.Save(r, def.Revision); err == nil {
			t.Fatal("unknown model", name)
		}
	}
	for _, modify := range []func(*Recognition){
		func(r *Recognition) { r.Provider = "shell" },
		func(r *Recognition) { r.Sensitivity = "unsafe" },
		func(r *Recognition) { r.Language = "-t" },
		func(r *Recognition) { r.Chunk = 2 },
		func(r *Recognition) { r.FPS = 99 },
		func(r *Recognition) { r.Regions = 0 },
		func(r *Recognition) { r.Threshold = 0 },
		func(r *Recognition) { r.Bottom = r.Top + 2 },
		func(r *Recognition) { r.Similarity = 2 },
	} {
		r := def.Current
		modify(&r)
		if _, err = p.Save(r, def.Revision); err == nil {
			t.Fatal("invalid settings")
		}
	}
	v := def.Current
	v.Model = "local.bin"
	v.FPS = 7
	if _, err = p.Save(v, def.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Save(def.Default, def.Revision); err == nil {
		t.Fatal("stale update saved")
	}
	p, err = openProcessing(dir, Defaults(), models, false)
	if err != nil || p.Current() != v {
		t.Fatal(err)
	}
	p, err = openProcessing(dir, Defaults(), t.TempDir(), false)
	v.Model = Standard().Model // Switching engines preserves the learner’s other preferences.
	if err != nil || !p.Snapshot().Reset || p.Current() != v {
		t.Fatal("missing model did not fall back", err)
	}
}
