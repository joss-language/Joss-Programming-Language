package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

// Linux ties Pdeathsig to the launching thread. Keep it alive through Wait
// so normal Go thread retirement cannot terminate a running application.
func bindNativeChildLifetime(cmd *exec.Cmd) func() {
	runtime.LockOSThread()
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return runtime.UnlockOSThread
}
