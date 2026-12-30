package private

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func Lock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, ".karasu.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped)); err != nil {
		f.Close()
		return nil, Problem("无法锁定数据目录，请检查是否有其他 Karasu 实例正在使用。")
	}
	return f, nil
}
