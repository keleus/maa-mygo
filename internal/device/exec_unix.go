//go:build unix

package device

import (
	"os"
	"os/exec"
	"syscall"
)

func isExecutableFile(info os.FileInfo) bool {
	return info.Mode().Perm()&0111 != 0
}

func detachCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func configureCommand(cmd *exec.Cmd) {
	detachCommand(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
