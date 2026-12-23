//go:build !unix

package chezmoi

import "os/exec"

func detach(*exec.Cmd) {}
