//go:build unix

package native_test

import (
	"os/exec"
	"syscall"
)

// Give only this fixture its own process group. Killing the launcher alone
// leaves the native server listening and prevents Wait from draining stdout.
func prepareTestServer(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func terminateTestServer(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
