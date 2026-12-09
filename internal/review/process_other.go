//go:build !linux

package review

import "os/exec"

func configureCancellation(_ *exec.Cmd) {}
