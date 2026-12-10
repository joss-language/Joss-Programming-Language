package native

import (
	"runtime"
	"syscall"
	"unsafe"
)

// Keep child notifications and Go's async-preemption signal off generated
// frames. Restore the original mask on this OS thread on return to Go.
func maskJITChildSignal() (uintptr, func(), error) {
	const signalBlock = 0
	const signalSetMask = 2
	runtime.LockOSThread()
	mask := (uint64(1) << (syscall.SIGCHLD - 1)) | (uint64(1) << (syscall.SIGURG - 1))
	var previous uint64
	_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGPROCMASK, signalBlock, uintptr(unsafe.Pointer(&mask)), uintptr(unsafe.Pointer(&previous)), 8, 0, 0)
	if errno != 0 {
		runtime.UnlockOSThread()
		return 0, nil, errno
	}
	return uintptr(previous), func() {
		_, _, _ = syscall.RawSyscall6(syscall.SYS_RT_SIGPROCMASK, signalSetMask, uintptr(unsafe.Pointer(&previous)), 0, 8, 0, 0)
		runtime.UnlockOSThread()
	}, nil
}
