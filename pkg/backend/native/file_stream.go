package native

import (
	"fmt"

	"github.com/jossecurity/joss/pkg/ir"
)

const (
	winOverlappedDevice = 1
	winOverlappedFile   = 2
	winOverlappedAppend = 3
)

func usesFileCursorPermits(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) && programUsesAny(prog, "joss_file_ring_slot") ||
		usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "joss_stream_has_overlapped_cursor") ||
		usesDarwinFileAIO(target, prog)
}

type streamOpenMode struct {
	linux, darwin, permissions uint32
	windowsAccess, disposition uint32
}

// Mode indices match std/sys/os.joss. Append uses O_APPEND or FILE_APPEND_DATA
// so concurrent writers append at the current end of the file.
var streamOpenModes = [...]streamOpenMode{
	{0, 0, 0, 0x80000000, 3},            // read, OPEN_EXISTING
	{0x241, 0x601, 0666, 0x40000000, 2}, // write, CREATE_ALWAYS
	{0x441, 0x209, 0666, 4, 4},          // append, OPEN_ALWAYS
	{2, 2, 0, 0xC0000000, 3},            // read/write, OPEN_EXISTING
	{0xC1, 0xA01, 0600, 0x40000000, 1},  // exclusive write, CREATE_NEW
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
	if b.programUsesAny("joss_stream_open") {
		b.emitStreamOpen()
	}
	if b.programUsesAny("joss_file_install_new") {
		b.emitFileInstallNew()
	}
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
		b.defineLabel(op.name + "_call")
		b.emitStreamSyscall(op.linuxAMD64, op.darwin)
		if isStreamTransfer(op.windows) {
			// EINTR leaves the transfer untouched. Retry before returning to Joss.
			if b.target.OS == "darwin" {
				b.emitJaeLabel(op.name + "_done")
				b.emitX64Form("Compare64Imm8", x64RAX, 4) // cmp rax, EINTR
			} else {
				b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
				b.emitJgeLabel(op.name + "_done")
				b.emitX64Form("Compare64Imm8", x64RAX, 252) // cmp rax, -EINTR
			}
			b.emitJeLabel(op.name + "_call")
			b.emitJmpLabel(op.name + "_fail")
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
	if b.programUsesAny("joss_stream_open") {
		b.emitStreamOpen()
	}
	if b.programUsesAny("joss_file_install_new") {
		b.emitFileInstallNew()
	}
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
		if isStreamTransfer(op.windows) {
			b.emitMovReg(regX9, regX0)
		}
		b.defineLabel(op.name + "_call")
		b.emitStreamSyscall(op.linuxARM64, op.darwin)
		if isStreamTransfer(op.windows) {
			if b.target.OS == "darwin" {
				b.emitBranchCond(condCC, op.name+"_done")
				b.emitCmpImm(regX0, 4) // EINTR
			} else {
				b.emitCmp(regX0, regXZR)
				b.emitBranchCond(condGE, op.name+"_done")
				b.emitLoadImm64(regX3, ^uint64(3)) // -EINTR
				b.emitCmp(regX0, regX3)
			}
			// x0 now holds the errno. Restore the fd before retrying.
			b.emitBranchCond(condEQ, op.name+"_retry")
			b.emitBranch(op.name + "_fail")
		} else {
			b.emitStreamErrorBranch(op.name + "_fail")
		}
		b.defineLabel(op.name + "_done")
		b.emitRet(regX30)
		b.defineLabel(op.name + "_fail")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.emitRet(regX30)
		if isStreamTransfer(op.windows) {
			b.defineLabel(op.name + "_retry")
			b.emitMovReg(regX0, regX9)
			b.emitBranch(op.name + "_call")
		}
	}
}

func isStreamTransfer(api string) bool {
	return api == "ReadFile" || api == "WriteFile"
}

func (b *ARM64Builder) emitStreamOpen() {
	const name = "joss_stream_open"
	b.defineLabel(name)
	windows := b.target.OS == "windows"
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if windows {
		b.emitProlog(32)
		b.emitStr(regX1, regSP, 16) // original mode
	}
	for index, mode := range streamOpenModes {
		miss := fmt.Sprintf(".stream_open_mode_%d", index)
		b.emitCmpImm(regX1, uint32(index))
		b.emitBranchCond(condNE, miss)
		if windows {
			b.emitLoadImm64(regX1, uint64(mode.windowsAccess))
			b.emitLoadImm64(regX4, uint64(mode.disposition))
		} else {
			flags := mode.linux | 0x80000 // O_CLOEXEC
			if b.target.OS == "darwin" {
				flags = mode.darwin | 0x1000000
			}
			b.emitLoadImm64(regX2, uint64(flags))
			b.emitLoadImm64(regX3, uint64(mode.permissions))
		}
		b.emitBranch(".stream_open_call")
		b.defineLabel(miss)
	}
	b.emitBranch(name + "_fail")
	b.defineLabel(".stream_open_call")
	if windows {
		b.emitLoadImm64(regX2, 7) // share read/write/delete
		b.emitMovReg(regX3, regXZR)
		b.emitLoadImm64(regX5, 128) // FILE_ATTRIBUTE_NORMAL
		if cancellable {
			b.emitLoadImm64(regX5, 0x40000080) // FILE_FLAG_OVERLAPPED | FILE_ATTRIBUTE_NORMAL
		}
		b.emitMovReg(regX6, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "CreateFileA")
		b.emitLoadImm64(regX1, ^uint64(0))
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condEQ, name+"_fail")
		if cancellable {
			b.emitStr(regX0, regSP, 24)
			b.emitDynamicImportCall("KERNEL32.dll", "GetFileType")
			b.emitCmpImm(regX0, 1) // FILE_TYPE_DISK
			b.emitLdr(regX0, regSP, 24)
			b.emitBranchCond(condNE, name+"_tag_device")
			b.emitLdr(regX1, regSP, 16)
			b.emitCmpImm(regX1, 2) // append mode
			b.emitBranchCond(condEQ, name+"_tag_append")
			b.emitAddImm(regX0, regX0, winOverlappedFile)
			b.emitBranch(name + "_done")
			b.defineLabel(name + "_tag_append")
			b.emitAddImm(regX0, regX0, winOverlappedAppend)
			b.emitBranch(name + "_done")
			b.defineLabel(name + "_tag_device")
			b.emitAddImm(regX0, regX0, winOverlappedDevice)
		}
		b.emitBranch(name + "_done")
	} else {
		b.emitMovReg(regX1, regX0)
		directory := ^uint64(99) // AT_FDCWD = -100 on Linux
		if b.target.OS == "darwin" {
			directory = ^uint64(1) // -2 on Darwin
		}
		b.emitLoadImm64(regX0, directory)
		b.emitStreamSyscall(56, 463) // SYS_openat
		b.emitStreamErrorBranch(name + "_fail")
		b.emitAddImm(regX0, regX0, 1) // reserve zero for failure
		b.emitBranch(name + "_done")
	}
	b.defineLabel(name + "_fail")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(name + "_done")
	if windows {
		b.emitEpilog(32)
	} else {
		b.emitRet(regX30)
	}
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
	const name = "joss_stream_open"
	b.defineLabel(name)
	windows := b.target.OS == "windows"
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if windows {
		b.emitX64Form("SubtractSmall", x64RSP, 72)
		b.emitX64Memory("Store", x64RDX, x64RSP, 56) // original mode
	}
	for index, mode := range streamOpenModes {
		miss := fmt.Sprintf(".stream_open_mode_%d", index)
		if windows {
			b.emitX64Form("Compare64Imm8", x64RDX, uint32(byte(index))) // cmp rdx, mode
		} else {
			b.emitX64Form("Compare64Imm8", x64RSI, uint32(byte(index))) // cmp rsi, mode
		}
		b.emitJneLabel(miss)
		if windows {
			b.emitX64MoveInt(x64RDX, mode.windowsAccess) // mov edx, access
			b.emitX64MoveInt(x64R10, mode.disposition)   // mov r10d, disposition
		} else {
			flags := mode.linux | 0x80000 // O_CLOEXEC
			if b.target.OS == "darwin" {
				flags = mode.darwin | 0x1000000
			}
			b.emitX64MoveInt(x64RSI, flags)            // mov esi, flags
			b.emitX64MoveInt(x64RDX, mode.permissions) // mov edx, mode
		}
		b.emitJmpLabel(".stream_open_call")
		b.defineLabel(miss)
	}
	b.emitJmpLabel(name + "_fail")
	b.defineLabel(".stream_open_call")
	if windows {
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 40)
		b.emitX64Form("Word32", 128) // FILE_ATTRIBUTE_NORMAL
		if cancellable {
			b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 40)
			b.emitX64Form("Word32", 0x40000080) // FILE_FLAG_OVERLAPPED | FILE_ATTRIBUTE_NORMAL
		}
		b.emitX64MoveInt(x64R8, 7)                   // mov r8d, share read/write/delete
		b.emitX64Pair32("Xor32", x64R9, x64R9)       // xor r9d, r9d (security)
		b.emitX64Memory("Store", x64R10, x64RSP, 32) // [rsp+32] = disposition
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 48)
		b.emitX64Form("Word32", 0) // template = NULL
		b.emitKernel32Call("CreateFileA")
		b.emitX64Form("Compare64Imm8", x64RAX, 255) // cmp rax, INVALID_HANDLE_VALUE
		b.emitJeLabel(name + "_fail")
		if cancellable {
			b.emitX64Memory("Store", x64RAX, x64RSP, 64)
			b.emitMovX64(1, 0)
			b.emitKernel32Call("GetFileType")
			b.emitX64Form("Compare32Imm8", x64RAX, 1)
			b.emitX64Memory("Load", x64RAX, x64RSP, 64) // FILE_TYPE_DISK
			b.emitJneLabel(name + "_tag_device")
			b.emitX64Form("Compare64MemoryStackOffset8", x64RSP, 56, 2) // append mode
			b.emitJeLabel(name + "_tag_append")
			b.emitX64Form("Add64Imm8", x64RAX, uint32(winOverlappedFile))
			b.emitJmpLabel(name + "_done")
			b.defineLabel(name + "_tag_append")
			b.emitX64Form("Add64Imm8", x64RAX, uint32(winOverlappedAppend))
			b.emitJmpLabel(name + "_done")
			b.defineLabel(name + "_tag_device")
			b.emitX64Form("Add64Imm8", x64RAX, uint32(winOverlappedDevice))
		}
		b.emitJmpLabel(name + "_done")
	} else {
		b.emitStreamSyscall(2, 5)
		b.emitStreamErrorBranch(name + "_fail")
		b.emitX64Form("Increment", x64RAX) // inc rax; reserve zero for failure
		b.emitJmpLabel(name + "_done")
	}
	b.defineLabel(name + "_fail")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
	b.defineLabel(name + "_done")
	if windows {
		b.emitX64Form("AddSmall", x64RSP, 72)
	}
	b.emitX64Form("Return")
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
