package native

import (
	"github.com/jossecurity/joss/pkg/ir"
)

const winOverlappedFile = 2

func usesFileCursorPermits(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) && programUsesAny(prog, "joss_file_ring_slot") ||
		usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "joss_stream_has_overlapped_cursor") ||
		usesDarwinFileAIO(target, prog)
}

func usesFileTransferOwner(target Target, prog *ir.Program) bool {
	return usesDarwinFileAIO(target, prog) ||
		usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "joss_stream_read", "joss_stream_write")
}

var streamOperations = [...]struct {
	name                   string
	windows                string
	linuxAMD64, linuxARM64 uint32
	darwin                 uint32
}{
	{"joss_stream_read", "ReadFile", 0, 63, 3},
	{"joss_stream_write", "WriteFile", 1, 64, 4},
	// Unix measures via SEEK_END. Windows queries the size without moving the cursor.
	{"joss_stream_extent", "GetFileSizeEx", 8, 62, 199},
	{"joss_stream_seek", "SetFilePointerEx", 8, 62, 199},
	{"joss_stream_close", "CloseHandle", 3, 57, 6},
	{"joss_stream_sync", "FlushFileBuffers", 74, 82, 95},
}

func (b *MachineCodeBuilder) emitKernel32Call(symbol string) {
	b.emitPlatformImportCall("KERNEL32.dll", symbol)
}

// Capability probes allow std/sys/os.joss to choose synchronous I/O.
// Reaching an actual operation on an inactive adapter is a runtime error.
func inactiveFileIO(symbols []string, needed func(...string) bool, label func(string), emitAbsentProbe, emitError func()) {
	var probes, operations []string
	for _, symbol := range symbols {
		if !needed(symbol) {
			continue
		}
		switch symbol {
		case "joss_file_ring_slot", "joss_file_ring_page_bytes", "joss_darwin_file_aio_supported", "joss_darwin_file_aio_active":
			probes = append(probes, symbol)
		default:
			operations = append(operations, symbol)
		}
	}
	for _, symbol := range probes {
		label(symbol)
	}
	if len(probes) > 0 {
		emitAbsentProbe()
	}
	for _, symbol := range operations {
		label(symbol)
	}
	if len(operations) > 0 {
		emitError()
	}
}

const inactiveFileIOError = "asynchronous file operation unavailable on this target or outside a cancellable task"

func (b *MachineCodeBuilder) emitInactiveFileIO(symbols []string) {
	inactiveFileIO(symbols, b.programUsesAny, b.defineLabel, func() {
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
	}, func() {
		b.emitLeaRCXString(inactiveFileIOError)
		b.emitJmpLabel("__joss_rt_throw")
	})
}

func (b *ARM64Builder) emitInactiveFileIO(symbols []string) {
	inactiveFileIO(symbols, b.programUsesAny, b.defineLabel, func() {
		b.emitMovReg(regX0, regXZR)
		b.emitRet(regX30)
	}, func() {
		b.emitLoadStringAddr(regX0, inactiveFileIOError)
		b.emitBranch("__joss_rt_throw")
	})
}

func (b *MachineCodeBuilder) emitNativeFileStreams() {
	b.emitLinuxFileRing()
	b.emitDarwinFileAIO()
	if b.programUsesAny("joss_stream_read_capacity") {
		b.defineLabel("joss_stream_read_capacity")
		b.emitMovRAXData(dataOffPageBytes)
		b.emitX64Form("Return")
	}
	if b.programUsesAny("joss_stream_has_overlapped_cursor") {
		b.defineLabel("joss_stream_has_overlapped_cursor")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		if usesWindowsIOCancellation(b.target, b.prog) {
			b.emitX64Form("TestByteRegister", x64RCX, uint32(winOverlappedFile))
			b.emitX64Form("SetNotEqual32", x64RAX)
		}
		b.emitX64Form("Return")
	}
	b.emitStreamOpen()
	for _, op := range streamOperations {
		if !b.programUsesAny(op.name) {
			continue
		}
		b.defineLabel(op.name)
		if b.target.OS == "windows" {
			b.emitWindowsStreamOperation(op.name, op.windows)
			continue
		}
		if b.usesAsync && isStreamTransfer(op.windows) {
			// The GC wait wrapper receives arguments in the internal ABI.
			b.emitX64Form("Mov", x64R8, x64RDX)
			b.emitX64Form("Mov", x64RDX, x64RSI)
			b.emitX64Form("Mov", x64RCX, x64RDI)
			b.emitNativeWaitSafepointArgs(op.name+"_wait", op.name+"_platform", 3)
			b.emitX64Form("Mov", x64RDI, x64RCX)
			b.emitX64Form("Mov", x64RSI, x64RDX)
			b.emitX64Form("Mov", x64RDX, x64R8)
		}
		b.emitX64Form("Decrement", x64RDI) // dec rdi (unpack fd)
		b.emitStreamSyscall(op.linuxAMD64, op.darwin)
		if isStreamTransfer(op.windows) {
			// Preserve the transferred count or return negative errno. XNU
			// signals errors with carry, whereas Linux already negates errno.
			if b.target.OS == "darwin" {
				b.emitJaeLabel(op.name + "_done")
				b.emitX64Form("Negate", x64RAX)
				b.defineLabel(op.name + "_done")
			}
			b.emitX64Form("Return")
			continue
		}
		b.emitStreamResultBranches(op.name)
	}
}

func (b *ARM64Builder) emitNativeFileStreams() {
	b.emitLinuxFileRing()
	b.emitDarwinFileAIO()
	if b.programUsesAny("joss_stream_read_capacity") {
		b.defineLabel("joss_stream_read_capacity")
		b.emitLoadDataAddr(regX1, dataOffPageBytes)
		b.emitLdr(regX0, regX1, 0)
		b.emitRet(regX30)
	}
	if b.programUsesAny("joss_stream_has_overlapped_cursor") {
		b.defineLabel("joss_stream_has_overlapped_cursor")
		if usesWindowsIOCancellation(b.target, b.prog) {
			b.registers.write(&b.text, "arm64.TstMask0000000000000002", regX0) // tst x0,#2
			b.registers.write(&b.text, "arm64.CsetWNE", regX0)                 // cset w0, ne
		} else {
			b.emitMovReg(regX0, regXZR)
		}
		b.emitRet(regX30)
	}
	b.emitStreamOpen()
	for _, op := range streamOperations {
		if !b.programUsesAny(op.name) {
			continue
		}
		b.defineLabel(op.name)
		if b.target.OS == "windows" {
			b.emitWindowsStreamOperation(op.name, op.windows)
			continue
		}
		if b.usesAsync && isStreamTransfer(op.windows) {
			b.emitNativeWaitSafepointArgs(op.name+"_wait", op.name+"_platform", 3)
		}
		b.emitSubImm(regX0, regX0, 1) // unpack fd
		b.emitStreamSyscall(op.linuxARM64, op.darwin)
		if isStreamTransfer(op.windows) {
			if b.target.OS == "darwin" {
				b.emitBranchCond(condCC, op.name+"_done")
				b.emitSub(regX0, regXZR, regX0)
			}
			b.defineLabel(op.name + "_done")
			b.emitRet(regX30)
			continue
		}
		b.emitStreamErrorBranch(op.name + "_fail")
		b.defineLabel(op.name + "_done")
		b.emitRet(regX30)
		b.defineLabel(op.name + "_fail")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.emitRet(regX30)
	}
}

func isStreamTransfer(api string) bool {
	return api == "ReadFile" || api == "WriteFile"
}

func (b *ARM64Builder) emitStreamOpen() {
	if b.target.OS == "windows" {
		if b.programUsesAny("joss_stream_overlapped_available") {
			b.defineLabel("joss_stream_overlapped_available")
			if usesWindowsIOCancellation(b.target, b.prog) {
				b.emitLoadImm64(regX0, 1)
			} else {
				b.emitMovReg(regX0, regXZR)
			}
			b.emitRet(regX30)
		}
		return
	}
	if !b.programUsesAny("joss_stream_open_raw") {
		return
	}
	b.defineLabel("joss_stream_open_raw")
	b.emitMovReg(regX3, regX2)
	b.emitMovReg(regX2, regX1)
	b.emitMovReg(regX1, regX0)
	directory := ^uint64(99) // AT_FDCWD = -100 on Linux
	if b.target.OS == "darwin" {
		directory = ^uint64(1) // -2 on Darwin
	}
	b.emitLoadImm64(regX0, directory)
	b.emitStreamSyscall(56, 463) // openat
	b.emitStreamErrorBranch("joss_stream_open_raw_fail")
	b.emitRet(regX30)
	b.defineLabel("joss_stream_open_raw_fail")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitWindowsStreamOperation(name, api string) {
	if usesWindowsIOCancellation(b.target, b.prog) {
		b.registers.write(&b.text, "arm64.AndMask0000000000000003", regX3, regX0) // and x3,x0,#3 (handle tag)
		b.emitCmp(regX3, regXZR)
		b.emitBranchCond(condEQ, name+"_synchronous")
		b.registers.write(&b.text, "arm64.AndMaskFFFFFFFFFFFFFFFC", regX0, regX0) // and x0,x0,#-4 (real handle)
		if isStreamTransfer(api) {
			b.emitBranch(name + "_overlapped")
		}
		b.defineLabel(name + "_synchronous")
	}
	if b.usesAsync && isStreamTransfer(api) {
		b.emitNativeWaitSafepointArgs(name+"_wait", name+"_platform", 3)
	}
	b.emitProlog(32)
	switch api {
	case "ReadFile", "WriteFile":
		b.emitStr(regXZR, regSP, 16) // DWORD written into a zeroed word
		b.emitAddImm(regX3, regSP, 16)
		b.emitMovReg(regX4, regXZR)
	case "GetFileSizeEx":
		b.emitAddImm(regX1, regSP, 16)
	case "SetFilePointerEx":
		b.emitMovReg(regX3, regX2)
		b.emitAddImm(regX2, regSP, 16)
	}
	b.emitDynamicImportCall("KERNEL32.dll", api)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, name+"_fail")
	switch api {
	case "ReadFile", "WriteFile", "SetFilePointerEx", "GetFileSizeEx":
		b.emitLdr(regX0, regSP, 16)
	default:
		b.emitMovReg(regX0, regXZR)
	}
	b.emitBranch(name + "_done")
	b.defineLabel(name + "_fail")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.defineLabel(name + "_done")
	b.emitEpilog(32)
	if usesWindowsIOCancellation(b.target, b.prog) && isStreamTransfer(api) {
		b.emitWindowsOverlappedStreamOperation(name, api)
	}
}

func (b *ARM64Builder) emitStreamSyscall(linux, darwin uint32) {
	if b.target.OS == "darwin" {
		b.emitLoadImm64(regX16, uint64(darwin))
	} else {
		b.emitLoadImm64(regX8, uint64(linux))
	}
	b.emitSyscall()
}

func (b *ARM64Builder) emitStreamErrorBranch(fail string) {
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, fail)
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, fail)
	}
}

func (b *MachineCodeBuilder) emitStreamOpen() {
	if b.target.OS == "windows" {
		if b.programUsesAny("joss_stream_overlapped_available") {
			b.defineLabel("joss_stream_overlapped_available")
			if usesWindowsIOCancellation(b.target, b.prog) {
				b.emitX64MoveInt(x64RAX, 1)
			} else {
				b.emitX64Pair32("Xor32", x64RAX, x64RAX)
			}
			b.emitX64Form("Return")
		}
		return
	}
	if !b.programUsesAny("joss_stream_open_raw") {
		return
	}
	b.defineLabel("joss_stream_open_raw")
	b.emitStreamSyscall(2, 5) // open
	b.emitStreamResultBranches("joss_stream_open_raw")
}

func (b *MachineCodeBuilder) emitWindowsStreamOperation(name, api string) {
	if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitMovX64(9, 1)
		b.emitX64Form("And32ExtImm8", x64R9, 3) // tagged mode
		b.emitJeLabel(name + "_synchronous")
		b.emitX64Form("And64Imm8", x64RCX, 252)
		if isStreamTransfer(api) {
			b.emitJmpLabel(name + "_overlapped")
		}
		b.defineLabel(name + "_synchronous")
	}
	if b.usesAsync && isStreamTransfer(api) {
		b.emitNativeWaitSafepointArgs(name+"_wait", name+"_platform", 3)
	}
	b.emitX64Form("SubtractSmall", x64RSP, 56) // sub rsp, 56
	switch api {
	case "ReadFile", "WriteFile":
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
		b.emitX64Form("Word32", 0)                    // lpOverlapped = NULL
		b.emitX64Memory("Address", x64R9, x64RSP, 40) // r9 = &transferred
	case "GetFileSizeEx":
		b.emitX64Memory("Address", x64RDX, x64RSP, 40)
	case "SetFilePointerEx":
		b.emitX64Form("Mov", x64R9, x64R8)            // mov r9, r8 (whence)
		b.emitX64Memory("Address", x64R8, x64RSP, 40) // r8 = &position
	}
	b.emitKernel32Call(api)
	b.emitX64Pair32("Test32", x64RAX, x64RAX) // test eax, eax
	b.emitJeLabel(name + "_fail")
	switch api {
	case "ReadFile", "WriteFile":
		b.emitX64Form("ReadRegister32StackOffset8", x64RAX, x64RSP, 40) // mov eax, transferred (DWORD)
	case "SetFilePointerEx", "GetFileSizeEx":
		b.emitX64Memory("Load", x64RAX, x64RSP, 40) // mov rax, position
	default:
		b.emitX64Pair32("Xor32", x64RAX, x64RAX) // CloseHandle success -> zero
	}
	b.emitJmpLabel(name + "_done")
	b.defineLabel(name + "_fail")
	b.emitX64Form("Set64", x64RAX, 0xffffffff) // mov rax, -1
	b.defineLabel(name + "_done")
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Form("Return")
	if usesWindowsIOCancellation(b.target, b.prog) && isStreamTransfer(api) {
		b.emitWindowsOverlappedStreamOperation(name, api)
	}
}

func (b *MachineCodeBuilder) emitStreamSyscall(linux, darwin uint32) {
	if b.target.OS == "darwin" {
		linux = 0x2000000 | darwin
	}
	b.emitX64MoveInt(x64RAX, linux) // mov eax, SYS_*
	b.emitX64Form("Syscall")        // syscall
}

func (b *MachineCodeBuilder) emitStreamErrorBranch(fail string) {
	if b.target.OS == "darwin" {
		b.emitJbLabel(fail)
	} else {
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJlLabel(fail)
	}
}

func (b *MachineCodeBuilder) emitStreamResultBranches(name string) {
	b.emitStreamErrorBranch(name + "_fail")
	b.defineLabel(name + "_done")
	b.emitX64Form("Return")
	b.defineLabel(name + "_fail")
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.emitX64Form("Return")
}
