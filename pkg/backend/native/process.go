package native

import (
	"os"
	"runtime"
	"unsafe"

	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
)

func usesLinuxProcessCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) && programUsesAny(prog, "joss_process_run")
}

func usesDarwinProcessCancellation(target Target, prog *ir.Program) bool {
	return usesDarwinIOCancellation(target, prog) && programUsesAny(prog, "joss_process_run")
}

func usesLinkedProcessCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxProcessCancellation(target, prog) || usesDarwinProcessCancellation(target, prog)
}

func usesProcessEvents(target Target, prog *ir.Program) bool {
	return usesLinkedProcessCancellation(target, prog) ||
		usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "__joss_win_wait_process")
}

func callNativeEntry(entry uintptr, inheritProcessEnv bool) (uintptr, error) {
	originalMask, restoreMask, err := maskJITChildSignal()
	if err != nil {
		return 0, err
	}
	defer restoreMask()
	if !inheritProcessEnv {
		return jit.CallFunc0(entry)
	}
	entries := os.Environ()
	storage := make([][]byte, len(entries))
	envp := make([]uintptr, len(entries)+2)
	// The Linux child restores the caller's signal mask before execve.
	envp[0] = originalMask
	for i, entry := range entries {
		storage[i] = append([]byte(entry), 0)
		envp[i+1] = uintptr(unsafe.Pointer(&storage[i][0]))
	}
	result, err := jit.CallFunc1(entry, uintptr(unsafe.Pointer(&envp[1])))
	runtime.KeepAlive(storage)
	runtime.KeepAlive(envp)
	return result, err
}

func processShell(target Target) string {
	if target.OS == "android" {
		return "/system/bin/sh"
	}
	return "/bin/sh"
}

func (b *MachineCodeBuilder) emitNativeProcess() {
	if b.usesProcessEnvironment() && b.programUsesAny("joss_process_envp") {
		b.defineLabel("joss_process_envp")
		b.emitMovRAXData(dataOffProcessEnv)
		b.emitX64Form("Return")
	}
	if b.target.OS == "windows" {
		if b.programUsesAny("__joss_win_wait_process") {
			b.emitWindowsProcessWait()
		}
		return
	}
	if b.programUsesAny("joss_process_run") {
		b.defineLabel("joss_process_run")
		b.emitUnixProcess()
	}
}

func (b *MachineCodeBuilder) emitUnixProcess() {
	// argv = {"/bin/sh", "-c", command, NULL}, followed by envp, pid and status.
	b.emitX64Form("SubtractSmall", x64RSP, 56)   // sub rsp, 56
	b.emitX64Memory("Store", x64RDI, x64RSP, 16) // [rsp+16] = command
	b.emitMovRDXData(dataOffProcessEnv)
	b.emitX64Memory("Store", x64RDX, x64RSP, 32) // [rsp+32] = envp
	b.emitLeaRAXString(processShell(b.target))
	b.emitX64Memory("Store", x64RAX, x64RSP, 0) // [rsp] = shell
	b.emitLeaRAXString("-c")
	b.emitX64Memory("Store", x64RAX, x64RSP, 8) // [rsp+8] = -c
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 24)
	b.emitX64Form("Word32", 0) // argv terminator
	b.emitStreamSyscall(57, 2) // fork
	b.emitStreamErrorBranch(".process_unix_failure")
	if b.target.OS == "darwin" {
		b.emitX64Pair32("Test32", x64RDX, x64RDX) // test edx, XNU child flag
		b.emitJneLabel(".process_unix_child")
	} else {
		b.emitJeLabel(".process_unix_child")
	}
	b.emitX64Memory("Store", x64RAX, x64RSP, 40) // pid
	cancellable := usesLinkedProcessCancellation(b.target, b.prog)
	if cancellable {
		b.emitMovX64(1, 0)
		b.emitCallLabel("__joss_unix_wait_process")
		b.emitMovX64(8, 0) // detached reaper owns the child
	} else {
		b.emitX64Pair32("Xor32", x64R8, x64R8)
	}
	b.emitX64Memory("Load", x64RCX, x64RSP, 40)
	b.emitX64Memory("Address", x64RDX, x64RSP, 48)
	b.emitCallLabel("fn___joss_process_wait")
	b.emitJmpLabel(".process_unix_done")
	b.defineLabel(".process_unix_child")
	if b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.emitX64Memory("Load", x64RSI, x64RSP, 32) // mov rsi, envp
		b.emitX64Form("SubtractSmall", x64RSI, 8)   // sub rsi, 8 (mask)
		b.emitX64MoveInt(x64RDI, 2)                 // SIG_SETMASK
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64MoveInt(x64R10, 8) // old = NULL, mask size = 8
		b.emitStreamSyscall(14, 0)  // rt_sigprocmask
	}
	b.emitX64Memory("Load", x64RDI, x64RSP, 0)  // mov rdi, shell
	b.emitX64Form("Mov", x64RSI, x64RSP)        // mov rsi, rsp (argv)
	b.emitX64Memory("Load", x64RDX, x64RSP, 32) // mov rdx, envp
	b.emitStreamSyscall(59, 59)                 // execve
	b.emitX64MoveInt(x64RDI, 127)               // exit 127 if the shell cannot exec
	b.emitStreamSyscall(60, 1)
	b.emitX64Form("Trap") // ud2
	b.defineLabel(".process_unix_failure")
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.defineLabel(".process_unix_done")
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Form("Return")

	// wait4(pid, status, 0, NULL). Convert XNU carry+errno to the Linux
	// negative errno convention and publish roots around the blocking call.
	b.defineLabel("joss_process_wait_raw")
	if b.usesAsync {
		b.emitX64Form("Mov", x64RCX, x64RDI)
		b.emitX64Form("Mov", x64RDX, x64RSI)
		b.emitNativeWaitSafepointArgs(".process_wait_park", ".process_wait_platform", 2)
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX)
	}
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitX64Pair32("Xor32", x64R10, x64R10)
	b.emitStreamSyscall(61, 7)
	if b.target.OS == "darwin" {
		b.emitJaeLabel(".process_wait_return")
		b.emitX64Form("Negate", x64RAX)
		b.defineLabel(".process_wait_return")
	}
	b.emitX64Form("Return")
	if cancellable {
		b.emitUnixCancellableProcessWait()
	}
}

func (b *ARM64Builder) emitNativeProcess() {
	if b.usesProcessEnvironment() && b.programUsesAny("joss_process_envp") {
		b.defineLabel("joss_process_envp")
		b.emitLoadDataAddr(regX0, dataOffProcessEnv)
		b.emitLdr(regX0, regX0, 0)
		b.emitRet(regX30)
	}
	if b.target.OS == "windows" {
		if b.programUsesAny("__joss_win_wait_process") {
			b.emitWindowsProcessWait()
		}
		return
	}
	if b.programUsesAny("joss_process_run") {
		b.defineLabel("joss_process_run")
		b.emitUnixProcess()
	}
}

func (b *ARM64Builder) emitUnixProcess() {
	// argv at sp+16, envp at sp+48, pid at sp+56, and wait status at sp+64.
	b.emitProlog(80)
	b.emitStr(regX0, regSP, 32)
	b.emitLoadDataAddr(regX1, dataOffProcessEnv)
	b.emitLdr(regX1, regX1, 0)
	b.emitStr(regX1, regSP, 48)
	b.emitLoadStringAddr(regX0, processShell(b.target))
	b.emitStr(regX0, regSP, 16)
	b.emitLoadStringAddr(regX0, "-c")
	b.emitStr(regX0, regSP, 24)
	b.emitStr(regXZR, regSP, 40)
	if b.target.OS == "darwin" {
		b.emitStreamSyscall(0, 2) // fork
		b.emitStreamErrorBranch(".process_unix_failure")
		b.emitCmp(regX1, regXZR) // XNU child flag
		b.emitBranchCond(condNE, ".process_unix_child")
	} else {
		b.emitLoadImm64(regX0, 17) // SIGCHLD, with fork semantics
		b.emitMovReg(regX1, regXZR)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitMovReg(regX4, regXZR)
		b.emitStreamSyscall(220, 0) // clone
		b.emitStreamErrorBranch(".process_unix_failure")
		b.emitBranchCond(condEQ, ".process_unix_child")
	}
	b.emitStr(regX0, regSP, 56)
	cancellable := usesLinkedProcessCancellation(b.target, b.prog)
	if cancellable {
		b.emitCall("__joss_unix_wait_process")
		b.emitMovReg(regX2, regX0)
	} else {
		b.emitMovReg(regX2, regXZR)
	}
	b.emitLdr(regX0, regSP, 56)
	b.emitAddImm(regX1, regSP, 64)
	b.emitCall("fn___joss_process_wait")
	b.emitBranch(".process_unix_done")
	b.defineLabel(".process_unix_child")
	if b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.emitLdr(regX1, regSP, 48) // envp
		b.emitSubImm(regX1, regX1, 8)
		b.emitLoadImm64(regX0, 2) // SIG_SETMASK
		b.emitMovReg(regX2, regXZR)
		b.emitLoadImm64(regX3, 8)
		b.emitStreamSyscall(135, 0) // rt_sigprocmask
	}
	b.emitLdr(regX0, regSP, 16)
	b.emitAddImm(regX1, regSP, 16)
	b.emitLdr(regX2, regSP, 48)
	b.emitStreamSyscall(221, 59) // execve
	b.emitLoadImm64(regX0, 127)
	b.emitStreamSyscall(93, 1)                 // exit
	b.registers.write(&b.text, "arm64.Brk", 0) // brk
	b.defineLabel(".process_unix_failure")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.defineLabel(".process_unix_done")
	b.emitEpilog(80)

	b.emitNativeWaitSafepointArgs("joss_process_wait_raw", ".arm_process_wait_platform", 2)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.emitStreamSyscall(260, 7)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCC, ".arm_process_wait_return")
		b.emitSub(regX0, regXZR, regX0)
		b.defineLabel(".arm_process_wait_return")
	}
	b.emitRet(regX30)
	if cancellable {
		b.emitUnixCancellableProcessWait()
	}
}

// Publish or withdraw a live worker's I/O token under the Future lock.
// The same C boundary serves process events and file completion events.
// Return 2 when a foreground Windows caller has no worker registration,
// 0 if cancellation won the race, and 1 for a successful update.
func (b *MachineCodeBuilder) emitFileProcessRegistration() {
	if _, emitted := b.labels[".file_process_register_entry"]; emitted {
		b.emitJmpLabel(".file_process_register_entry")
		return
	}
	b.defineLabel(".file_process_register_entry")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	if b.target.OS == "windows" {
		b.emitX64Memory("Store", x64RCX, x64RSP, 32)
	} else {
		b.emitX64Memory("Store", x64RDI, x64RSP, 32)
	}
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitMovX64(1, 0)
	if b.target.OS == "windows" {
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitX64MoveInt(x64RAX, 2)
		b.emitJeLabel(".file_process_register_done")
	}
	b.emitFutureCancelLock(".file_process_register")
	b.emitX64Memory("Load", x64RDX, x64RSP, 32)
	b.emitCallLabel("fn___joss_future_io_update")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.defineLabel(".file_process_register_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitFileProcessRegistration() {
	if _, emitted := b.labels[".arm_file_process_register_entry"]; emitted {
		b.emitBranch(".arm_file_process_register_entry")
		return
	}
	b.defineLabel(".arm_file_process_register_entry")
	b.emitProlog(16)
	b.emitMovReg(regX4, regX0)
	b.emitLoadDataAddr(regX5, dataOffGCWorkerFuture)
	b.emitLdr(regX5, regX5, 0)
	if b.target.OS == "windows" {
		b.emitLoadImm64(regX0, 2)
		b.emitCmp(regX5, regXZR)
		b.emitBranchCond(condEQ, ".arm_file_process_register_done")
	}
	b.emitFutureCancelLock(".arm_file_process_register")
	b.emitMovReg(regX3, regX4)
	b.emitIOWaitUpdate(regX5, "")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.defineLabel(".arm_file_process_register_done")
	b.emitEpilog(16)
}
