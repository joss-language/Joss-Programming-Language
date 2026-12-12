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

// emitDarwinEnvLookup reads the envp supplied by LC_MAIN or the JIT trampoline.
func (b *MachineCodeBuilder) emitDarwinEnvLookup() {
	b.emitMovRAXData(dataOffProcessEnv)
	b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax (envp)
	b.emitBytes(0x4D, 0x85, 0xC9) // test r9, r9
	b.emitJeLabel(".env_try_map")
	b.emitBytes(0x48, 0x8B, 0x55, 0xF0) // mov rdx, [rbp - 16] (key)
	b.emitBytes(0x48, 0x85, 0xD2)       // test rdx, rdx
	b.emitJeLabel(".env_use_default")
	b.defineLabel(".env_darwin_entry")
	b.emitBytes(0x49, 0x8B, 0x09)       // mov rcx, [r9]
	b.emitBytes(0x49, 0x83, 0xC1, 0x08) // add r9, 8
	b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
	b.emitJeLabel(".env_try_map")
	b.emitBytes(0x45, 0x31, 0xC0) // xor r8d, r8d (index)
	b.defineLabel(".env_darwin_compare")
	b.emitBytes(0x42, 0x8A, 0x04, 0x02) // mov al, [rdx + r8]
	b.emitBytes(0x84, 0xC0)             // test al, al
	b.emitJeLabel(".env_darwin_equals")
	b.emitBytes(0x42, 0x3A, 0x04, 0x01) // cmp al, [rcx + r8]
	b.emitJneLabel(".env_darwin_entry")
	b.emitBytes(0x49, 0xFF, 0xC0) // inc r8
	b.emitJmpLabel(".env_darwin_compare")
	b.defineLabel(".env_darwin_equals")
	b.emitBytes(0x42, 0x80, 0x3C, 0x01, '=') // cmp byte ptr [rcx + r8], '='
	b.emitJneLabel(".env_darwin_entry")
	b.emitBytes(0x4A, 0x8D, 0x44, 0x01, 0x01) // lea rax, [rcx + r8 + 1]
	b.emitBytes(0x80, 0x38, 0x00)             // cmp byte ptr [rax], 0
	b.emitJeLabel(".env_try_map")
	b.emitJmpLabel(".env_have_val")
}

// emitLookupProcessEnv reads the initial envp without copying its values.
// fn_env falls through to the file lookup when a key is missing or empty.
func (b *ARM64Builder) emitLookupProcessEnv() {
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_use_default")
	b.emitLoadDataAddr(regX2, dataOffProcessEnv)
	b.emitLdr(regX2, regX2, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_lookup_file")

	b.defineLabel(".arm64_env_next_entry")
	b.emitLdr(regX3, regX2, 0)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_lookup_file")
	b.emitAddImm(regX2, regX2, 8)
	b.emitMovReg(regX4, regX0)

	b.defineLabel(".arm64_env_compare_key")
	b.emitLdrb(regX5, regX4, 0)
	b.emitLdrb(regX6, regX3, 0)
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_check_equals")
	b.emitCmp(regX5, regX6)
	b.emitBranchCond(condNE, ".arm64_env_next_entry")
	b.emitAddImm(regX3, regX3, 1)
	b.emitAddImm(regX4, regX4, 1)
	b.emitBranch(".arm64_env_compare_key")

	b.defineLabel(".arm64_env_check_equals")
	b.emitCmpImm(regX6, '=')
	b.emitBranchCond(condNE, ".arm64_env_next_entry")
	b.emitLdrb(regX5, regX3, 1)
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_lookup_file")
	b.emitAddImm(regX0, regX3, 1)
	b.emitEpilog(32)
	b.defineLabel(".arm64_env_lookup_file")
}

func (b *MachineCodeBuilder) emitNativeProcess() {
	if !b.programUsesAny("joss_process_run", "joss_process_mode", "joss_process_copy") {
		return
	}
	b.defineLabel("joss_process_mode")
	b.emitBytes(0xB8) // mov eax, mode
	b.emitU32(processMode(b.target))
	b.emitBytes(0xC3)
	b.defineLabel("joss_process_copy")
	b.emitJmpLabel("joss_raw_copy")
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
	b.emitBytes(0x48, 0x83, 0xEC, 56)       // sub rsp, 56
	b.emitBytes(0x48, 0x89, 0x7C, 0x24, 16) // [rsp+16] = command
	b.emitMovRDXData(dataOffProcessEnv)
	b.emitBytes(0x48, 0x89, 0x54, 0x24, 32) // [rsp+32] = envp
	b.emitLeaRAXString(processShell(b.target))
	b.emitBytes(0x48, 0x89, 0x04, 0x24) // [rsp] = shell
	b.emitLeaRAXString("-c")
	b.emitBytes(0x48, 0x89, 0x44, 0x24, 8)              // [rsp+8] = -c
	b.emitBytes(0x48, 0xC7, 0x44, 0x24, 24, 0, 0, 0, 0) // argv terminator
	b.emitStreamSyscall(57, 2)                          // fork
	b.emitStreamErrorBranch(".process_unix_failure")
	if b.target.OS == "darwin" {
		b.emitBytes(0x85, 0xD2) // test edx, XNU child flag
		b.emitJneLabel(".process_unix_child")
	} else {
		b.emitJeLabel(".process_unix_child")
	}
	b.emitBytes(0x48, 0x89, 0x44, 0x24, 40) // pid
	cancellable := usesLinkedProcessCancellation(b.target, b.prog)
	if cancellable {
		b.emitMovX64(1, 0)
		b.emitCallLabel("__joss_unix_wait_process")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".process_unix_wait")
		b.emitBytes(0x48, 0xB8)
		b.emitU64(processWaitCancelledBits)
		b.emitJmpLabel(".process_unix_done")
	}
	b.defineLabel(".process_unix_wait")
	b.emitBytes(0x48, 0x8B, 0x7C, 0x24, 40)   // mov rdi, pid
	b.emitBytes(0x48, 0x8D, 0x74, 0x24, 48)   // lea rsi, status
	b.emitBytes(0x31, 0xD2, 0x45, 0x31, 0xD2) // options = 0, rusage = NULL
	b.emitStreamSyscall(61, 7)                // wait4
	if b.target.OS == "darwin" {
		b.emitJaeLabel(".process_unix_waited")
		b.emitBytes(0x48, 0x83, 0xF8, 4) // EINTR
	} else {
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJgeLabel(".process_unix_waited")
		b.emitBytes(0x48, 0x83, 0xF8, 0xFC) // -EINTR
	}
	b.emitJeLabel(".process_unix_wait")
	b.emitJmpLabel(".process_unix_failure")
	b.defineLabel(".process_unix_waited")
	b.emitBytes(0x8B, 0x44, 0x24, 48) // return the POSIX wait status
	b.emitJmpLabel(".process_unix_done")
	b.defineLabel(".process_unix_child")
	if b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.emitBytes(0x48, 0x8B, 0x74, 0x24, 32)         // mov rsi, envp
		b.emitBytes(0x48, 0x83, 0xEE, 8)                // sub rsi, 8 (mask)
		b.emitBytes(0xBF, 2, 0, 0, 0)                   // SIG_SETMASK
		b.emitBytes(0x31, 0xD2, 0x41, 0xBA, 8, 0, 0, 0) // old = NULL, mask size = 8
		b.emitStreamSyscall(14, 0)                      // rt_sigprocmask
	}
	b.emitBytes(0x48, 0x8B, 0x3C, 0x24)     // mov rdi, shell
	b.emitBytes(0x48, 0x89, 0xE6)           // mov rsi, rsp (argv)
	b.emitBytes(0x48, 0x8B, 0x54, 0x24, 32) // mov rdx, envp
	b.emitStreamSyscall(59, 59)             // execve
	b.emitBytes(0xBF, 127, 0, 0, 0)         // exit 127 if the shell cannot exec
	b.emitStreamSyscall(60, 1)
	b.emitBytes(0x0F, 0x0B) // ud2
	b.defineLabel(".process_unix_failure")
	b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF)
	b.defineLabel(".process_unix_done")
	b.emitBytes(0x48, 0x83, 0xC4, 56, 0xC3)
	if cancellable {
		if b.target.OS == "darwin" {
			b.emitDarwinCancellableProcessWait()
		} else {
			b.emitLinuxCancellableProcessWait()
		}
	}
}

func (b *ARM64Builder) emitNativeProcess() {
	if !programUsesAny(b.prog, "joss_process_run", "joss_process_mode", "joss_process_copy") {
		return
	}
	b.defineLabel("joss_process_mode")
	b.emitLoadImm64(regX0, uint64(processMode(b.target)))
	b.emitRet(regX30)
	b.defineLabel("joss_process_copy")
	b.emitBranch("joss_raw_copy")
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
	b.emitStreamSyscall(93, 1) // exit
	b.emitInst(0xD4200000)     // brk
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
