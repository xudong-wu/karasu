//go:build linux

package inbox

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// Never ingest a hard link to a separate private file. Nonblocking open
// also prevents a last-moment replacement FIFO from stalling shutdown.
const readFlags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW

func regular(st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && st.Mode().IsRegular() && sys.Nlink == 1
}
func identity(st os.FileInfo) string {
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", sys.Ino, sys.Ctim.Sec, sys.Ctim.Nsec)
}

// A quiet download may still have its file open for writing. Probe with
// a read lease on Linux filesystems that support them. Release immediately
// so the watcher never holds a lease during a copy or a worker job.
func writerOpen(f *os.File) bool {
	_, err := unix.FcntlInt(f.Fd(), unix.F_SETLEASE, unix.F_RDLCK)
	if err == nil {
		_, _ = unix.FcntlInt(f.Fd(), unix.F_SETLEASE, unix.F_UNLCK)
	}
	return errors.Is(err, unix.EAGAIN)
}
