//go:build unix

package update

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// uv, Python, Ninja and Clang all inherit this private process group.
func cancelProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
