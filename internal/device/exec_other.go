//go:build !unix

package device

import (
	"os"
	"os/exec"
)

func isExecutableFile(info os.FileInfo) bool {
	return info.Mode().IsRegular()
}

func configureCommand(*exec.Cmd) {}

func detachCommand(*exec.Cmd) {}
