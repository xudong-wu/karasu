//go:build windows

package private

import "os"

func openRegularNoFollow(name string) (*os.File, error) {
	return os.Open(name)
}

func isPrivatePerm(os.FileMode) bool {
	return true
}

func syncDir(string) error {
	return nil
}
