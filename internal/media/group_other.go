//go:build !linux

package media

import "os/exec"

func ownGroup(cmd *exec.Cmd) {}
