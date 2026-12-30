//go:build !unix

package update

import "os/exec"

func cancelProcessGroup(*exec.Cmd) {}
