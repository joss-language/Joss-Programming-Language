package native

import (
	"os"
	"runtime"
	"unsafe"

	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
)

// Outside the range of both the POSIX wait status and Windows exit code.
const processWaitCancelledBits = ^uint64(2147483648)

func usesLinuxProcessCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) && programUsesAny(prog, "joss_process_run")
}

func usesDarwinProcessCancellation(target Target, prog *ir.Program) bool {
	return usesDarwinIOCancellation(target, prog) && programUsesAny(prog, "joss_process_run")
}

func usesLinkedProcessCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxProcessCancellation(target, prog) || usesDarwinProcessCancellation(target, prog)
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

// The mode tells the Joss wrapper how to quote the command line.
func processMode(target Target) uint32 {
	if target.OS == "windows" {
		return 1
	}
	return 0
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
	if !b.programUsesAny("joss_process_run", "joss_process_mode") {
		return
	}
	b.defineLabel("joss_process_mode")
	b.emitX64MoveInt(x64RAX, processMode(b.target)) // mov eax, mode
	b.emitX64Form("Return")
	b.defineLabel("joss_process_run")
	switch b.target.OS {
	case "windows":
		b.emitWindowsProcess()
	default:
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
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".process_unix_wait")
		b.emitWideConstant(x64RAX, processWaitCancelledBits)
		b.emitJmpLabel(".process_unix_done")
	}
	b.defineLabel(".process_unix_wait")
	b.emitX64Memory("Load", x64RDI, x64RSP, 40)    // mov rdi, pid
	b.emitX64Memory("Address", x64RSI, x64RSP, 48) // lea rsi, status
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitX64Pair32("Xor32", x64R10, x64R10) // options = 0, rusage = NULL
	b.emitStreamSyscall(61, 7)               // wait4
	if b.target.OS == "darwin" {
		b.emitJaeLabel(".process_unix_waited")
		b.emitX64Form("Compare64Imm8", x64RAX, 4) // EINTR
	} else {
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJgeLabel(".process_unix_waited")
		b.emitX64Form("Compare64Imm8", x64RAX, 252) // -EINTR
	}
	b.emitJeLabel(".process_unix_wait")
	b.emitJmpLabel(".process_unix_failure")
	b.defineLabel(".process_unix_waited")
	b.emitX64Form("ReadRegister32StackOffset8", x64RAX, x64RSP, 48) // return the POSIX wait status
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
	if cancellable {
		if b.target.OS == "darwin" {
			b.emitDarwinCancellableProcessWait()
		} else {
			b.emitLinuxCancellableProcessWait()
		}
	}
}

func (b *ARM64Builder) emitNativeProcess() {
	if b.usesProcessEnvironment() && b.programUsesAny("joss_process_envp") {
		b.defineLabel("joss_process_envp")
		b.emitLoadDataAddr(regX0, dataOffProcessEnv)
		b.emitLdr(regX0, regX0, 0)
		b.emitRet(regX30)
	}
	if !b.programUsesAny("joss_process_run", "joss_process_mode") {
		return
	}
	b.defineLabel("joss_process_mode")
	b.emitLoadImm64(regX0, uint64(processMode(b.target)))
	b.emitRet(regX30)
	b.defineLabel("joss_process_run")
	switch b.target.OS {
	case "windows":
		b.emitWindowsProcess()
	default:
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
	b.emitStr(regXZR, regSP, 64)
	cancellable := usesLinkedProcessCancellation(b.target, b.prog)
	if cancellable {
		b.emitCall("__joss_unix_wait_process")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".process_unix_wait")
		b.emitLoadImm64(regX0, processWaitCancelledBits)
		b.emitBranch(".process_unix_done")
	}
	b.defineLabel(".process_unix_wait")
	b.emitLdr(regX0, regSP, 56)
	b.emitAddImm(regX1, regSP, 64)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.emitStreamSyscall(260, 7) // wait4
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCC, ".process_unix_waited")
		b.emitCmpImm(regX0, 4) // EINTR
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condGE, ".process_unix_waited")
		b.emitLoadImm64(regX1, ^uint64(3))
		b.emitCmp(regX0, regX1) // -EINTR
	}
	b.emitBranchCond(condEQ, ".process_unix_wait")
	b.emitBranch(".process_unix_failure")
	b.defineLabel(".process_unix_waited")
	b.emitLdr(regX0, regSP, 64)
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
	if cancellable {
		if b.target.OS == "darwin" {
			b.emitDarwinCancellableProcessWait()
		} else {
			b.emitLinuxCancellableProcessWait()
		}
	}
}
