//go:build !windows

package private

import (
	"os"
	"syscall"
)

// Lock takes an advisory directory lock. This also protects the library
// when two independent processes use different ports or container networks.
func Lock(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, Problem("无法锁定数据目录，请检查是否有其他 Karasu 实例正在使用。")
	}
	return f, nil
}
