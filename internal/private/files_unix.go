//go:build !windows

package private

import (
	"os"
	"syscall"
)

func openRegularNoFollow(name string) (*os.File, error) {
	return os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func isPrivatePerm(mode os.FileMode) bool {
	return mode.Perm()&0077 == 0
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer d.Close()
	return d.Sync()
}
