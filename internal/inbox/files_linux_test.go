//go:build linux

package inbox

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPausedWriterAndLinks(t *testing.T) {
	f := setup(t, nil)
	f.put("private.data", subtitle)
	if err := os.Link(filepath.Join(f.dir, "private.data"), filepath.Join(f.dir, "link.srt")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.dir, "pipe.srt"), 0600); err != nil {
		t.Fatal(err)
	}
	f.put("pause.srt", subtitle)
	path := filepath.Join(f.dir, "pause.srt")
	probe, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = unix.FcntlInt(probe.Fd(), unix.F_SETLEASE, unix.F_RDLCK); err != nil {
		probe.Close()
		t.Skip("filesystem does not support file leases")
	}
	probe.Close()
	writer, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	f.tick(0)
	f.tick(2 * settle)
	if items := f.Status().Items; len(items) != 1 || items[0].Names[0] != "pause.srt" {
		t.Fatal(items)
	}
	f.list(0)
	if _, err = writer.WriteString("\n2\n00:00:01,000 --> 00:00:02,000\n大丈夫。\n"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	f.tick(settle)
	f.tick(settle)
	if got := f.list(1)[0].Count; got != 2 {
		t.Fatal("file consumed too early", got)
	}
}
