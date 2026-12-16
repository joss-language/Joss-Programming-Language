//go:build linux && (amd64 || arm64)

package native

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"github.com/jossecurity/joss/pkg/jit"
)

func TestLinuxJITEntryMasksHostSignals(t *testing.T) {
	// The generated entry returns the current Linux thread signal mask.
	var code []byte
	switch runtime.GOARCH {
	case "arm64":
		b := NewARM64Builder(HostTarget(), false)
		b.emitSubImm(regSP, regSP, 16)
		b.emitStr(regXZR, regSP, 0)
		b.emitLoadImm64(regX0, 0)
		b.emitLoadImm64(regX1, 0)
		b.emitAddImm(regX2, regSP, 0)
		b.emitLoadImm64(regX3, 8)
		b.emitLoadImm64(regX8, syscall.SYS_RT_SIGPROCMASK)
		b.registers.write(&b.text, "arm64.Svc", 0) // svc #0
		b.emitLdr(regX0, regSP, 0)
		b.emitAddImm(regSP, regSP, 16)
		b.emitRet(regX30)
		code = b.text.Bytes()
	case "amd64":
		code = []byte{
			0x6A, 0x00, // push 0 (result)
			0x31, 0xFF, // xor edi, edi (how)
			0x31, 0xF6, // xor esi, esi (set = NULL)
			0x48, 0x89, 0xE2, // mov rdx, rsp (oldset)
			0x41, 0xBA, 0x08, 0, 0, 0, // mov r10d, 8 (sigsetsize)
			0xB8, byte(syscallAMD64RTSigprocmask), 0, 0, 0, // mov eax, SYS_rt_sigprocmask
			0x0F, 0x05, // syscall
			0x58, // pop rax
			0xC3, // ret
		}
	}
	block, err := jit.AllocateJITImage(os.Getpagesize())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = block.Free() })
	if err := block.Write(code); err != nil {
		t.Fatal(err)
	}
	if err := block.FinalizeCode(len(code)); err != nil {
		t.Fatal(err)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	readMask := func() uint64 {
		var mask uint64
		_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGPROCMASK, 0, 0, uintptr(unsafe.Pointer(&mask)), 8, 0, 0)
		if errno != 0 {
			t.Fatal(errno)
		}
		return mask
	}
	const blocked = uint64(1)<<(syscall.SIGURG-1) | uint64(1)<<(syscall.SIGCHLD-1)
	before := readMask()
	for _, inheritEnv := range []bool{false, true} {
		mask, err := callNativeEntry(block.Addr, inheritEnv)
		if err != nil || uint64(mask)&blocked != blocked {
			t.Fatalf("inherit env %t: JIT mask = %#x, error %v, missing bits from %#x", inheritEnv, mask, err, blocked)
		}
		if after := readMask(); after != before {
			t.Fatalf("inherit env %t: host signal mask = %#x, want %#x", inheritEnv, after, before)
		}
	}
}

// Linux AMD64 syscall number, including when this probe is built for ARM64.
const syscallAMD64RTSigprocmask = 14
