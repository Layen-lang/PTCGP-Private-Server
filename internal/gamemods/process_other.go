//go:build !windows

package gamemods

import "os/exec"

func hideWindow(*exec.Cmd) {}
