//go:build linux

package media

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// A video job owns its entire subprocess group (including FFmpeg and the
// speech decoder). A cancelled pipe alone can leave them running for hours.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
