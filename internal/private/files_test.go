package private

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := Directory(dir); err != nil {
		t.Fatal(err)
	}
	f, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if g, err := Lock(dir); err == nil {
		g.Close()
		t.Fatal("parallel writes allowed")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	name := filepath.Join(dir, "key")
	if err := Write(name, []byte("sample")); err != nil {
		t.Fatal(err)
	}
	if v, err := ReadRegular(name, 6, true); err != nil || string(v) != "sample" {
		t.Fatal(err)
	}
	if _, err := ReadRegular(name, 5, true); err == nil {
		t.Fatal("oversized data accepted")
	}
	if err := os.Symlink(name, name+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRegular(name+".link", 6, false); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if Directory(dir) == nil {
		t.Error("insecure directory")
	}
	if Message(errors.New("private")) == "private" || Message(Problem("public")) != "public" {
		t.Error("unexpected error redaction")
	}
}
