package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMediaFolders(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "private")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KARASU_INBOX", "")
	t.Setenv("KARASU_PROCESSED", "")
	defaults, err := MediaDirs(data)
	if err != nil || defaults.Inbox != filepath.Join(data, "inbox") || defaults.Processed != filepath.Join(data, "library") {
		t.Fatal(defaults, err)
	}
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "library")
	t.Setenv("KARASU_INBOX", in)
	t.Setenv("KARASU_PROCESSED", out)
	if cfg, err := MediaDirs(data); err != nil || cfg.Inbox != in || cfg.Processed != out {
		t.Fatal(cfg, err)
	}
	for _, name := range []string{in, out} {
		if st, err := os.Stat(name); err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
			t.Fatal("not a private directory")
		}
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(out, alias); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{data, dir, ".", "relative", out, filepath.Join(out, "drop"), alias, filepath.Join(alias, "nested")} {
		t.Setenv("KARASU_INBOX", invalid)
		if _, err = MediaDirs(data); err == nil {
			t.Error("accepted overlapping or unsafe directory", invalid)
		}
	}
	t.Setenv("KARASU_INBOX", "off")
	if cfg, err := MediaDirs(data); err != nil || cfg.Inbox != "" {
		t.Error("cannot disable watcher")
	}
	if err = os.Chmod(out, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = MediaDirs(data); err == nil {
		t.Error("accepted exposed library")
	}
}
