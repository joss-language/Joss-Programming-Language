package native

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// The publisher tests exercise the loaded pointers, not the inert text.
// TestJITImportsExternPID exercises the actual call site emitted by Joss.
func jitImportTestImage(imports ...JossBackendImport) *JossBackendImageResult {
	page := uint32(os.Getpagesize())
	img := &JossBackendImageResult{
		Format: "jit", Text: make([]byte, 4), ROData: []byte("constant"),
		PageAlign: page, RODataRVA: page, DataRVA: 2 * page, DataSize: 4096,
		Imports: imports,
	}
	for i := range img.Imports {
		img.Imports[i].DataSlotOffset = img.DataSize
		img.DataSize += 8
	}
	return img
}

func jitProcessImports() (JossBackendImport, JossBackendImport) {
	lib := "libc.so.6"
	switch runtime.GOOS {
	case "windows":
		return JossBackendImport{Library: "KERNEL32.dll", Symbol: "GetCurrentProcessId"},
			JossBackendImport{Library: "kernel32.dll", Symbol: "GetCurrentThreadId"}
	case "darwin":
		lib = "/usr/lib/libSystem.B.dylib"
	case "android":
		lib = "libc.so"
	}
	return JossBackendImport{Library: lib, Symbol: "getpid"}, JossBackendImport{Library: lib, Symbol: "getppid"}
}

func TestJITImportsPublishedSlots(t *testing.T) {
	pid, other := jitProcessImports()
	img := jitImportTestImage(pid, other)
	block, err := publishJossImage(img)
	if err != nil {
		t.Fatal(err)
	}
	exe := &jossJITExecutable{block: block}
	defer exe.Free()
	if len(block.libraries) != 1 {
		t.Fatalf("loaded %d libraries for two symbols of one library", len(block.libraries))
	}
	if block.WriteDataUint64(0, 1) == nil || block.WriteDataUint64(int(img.RODataRVA), 1) == nil {
		t.Fatal("publication left text or constants writable")
	}
	var slots [2]uintptr
	for i, imp := range img.Imports {
		addr, err := block.ReadDataUint64(int(img.DataRVA + imp.DataSlotOffset))
		if err != nil || addr == 0 {
			t.Fatalf("slot for %s = %#x, %v", imp.Symbol, addr, err)
		}
		slots[i] = uintptr(addr)
	}
	if slots[0] == slots[1] {
		t.Fatal("different symbols share a slot value")
	}
	got, err := block.WithEntry(func(uintptr) (uintptr, error) { return jit.CallFunc0(slots[0]) })
	if err != nil || got != uintptr(os.Getpid()) {
		t.Fatalf("%s returned %d, %v, want PID %d", pid.Symbol, got, err, os.Getpid())
	}
	if err := exe.Free(); err != nil {
		t.Fatal(err)
	}
	if _, err := exe.Execute(); err == nil {
		t.Fatal("executed a freed image")
	}
}

func TestJITImportsExternPID(t *testing.T) {
	pid, _ := jitProcessImports()
	p := ir.NewProgram("jit_extern_pid")
	fn := ir.NewFunction("main", ir.TypeI64)
	result := fn.NewTemp(ir.TypeI64, "pid")
	fn.EntryBlock.AddInstruction(&ir.ExternCallInst{
		Dest: result, LibraryPath: pid.Library, Symbol: pid.Symbol, CallingConv: "c", RetType: ir.TypeI64,
	})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
	p.AddFunction(fn)
	exe, err := NewJossNativeBackend(HostTarget(), false).CompileInMemory(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := exe.Execute()
	if freeErr := exe.Free(); freeErr != nil {
		t.Error(freeErr)
	}
	if err != nil || got != os.Getpid() {
		t.Fatalf("Joss extern %s returned %d, %v, want PID %d", pid.Symbol, got, err, os.Getpid())
	}
}

func TestJITImportsValidateBeforeLoad(t *testing.T) {
	for name, corrupt := range map[string]func(*JossBackendImageResult){
		"empty library":  func(img *JossBackendImageResult) { img.Imports[1].Library = "" },
		"empty symbol":   func(img *JossBackendImageResult) { img.Imports[1].Symbol = "" },
		"NUL in library": func(img *JossBackendImageResult) { img.Imports[1].Library += "\x00suffix" },
		"NUL in symbol":  func(img *JossBackendImageResult) { img.Imports[1].Symbol += "\x00suffix" },
		"duplicate":      func(img *JossBackendImageResult) { img.Imports[1].Symbol = "first" },
		"overlap":        func(img *JossBackendImageResult) { img.Imports[1].DataSlotOffset -= 8 },
		"past end":       func(img *JossBackendImageResult) { img.Imports[1].DataSlotOffset = img.DataSize },
		"unaligned": func(img *JossBackendImageResult) {
			img.DataSize++
			for i := range img.Imports {
				img.Imports[i].DataSlotOffset++
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Opening the first library would fail with 007. Structural
			// errors anywhere in the table must be caught before that.
			img := jitImportTestImage(
				JossBackendImport{Library: "joss_missing_library", Symbol: "first"},
				JossBackendImport{Library: "joss_missing_library", Symbol: "second"},
			)
			corrupt(img)
			block, err := publishJossImage(img)
			if block != nil {
				defer block.Free()
			}
			if block != nil || err == nil || !strings.HasPrefix(err.Error(), "JOSS-JIT-IMAGE-006:") {
				t.Fatalf("malformed import: got %v, %v", block, err)
			}
		})
	}
}

// Use the host loader to observe a previously unloaded library. This catches
// leaked references even if the Go image has discarded its list of handles.
func testJITImportLifetime(t *testing.T, library, symbol string, loaded func() bool) {
	t.Helper()
	imp := JossBackendImport{Library: library, Symbol: symbol}
	pid, _ := jitProcessImports()
	for _, bad := range []JossBackendImport{
		{Library: library, Symbol: "joss_missing_symbol"},
		{Library: "joss_missing_library", Symbol: pid.Symbol},
	} {
		block, err := publishJossImage(jitImportTestImage(imp, pid, bad))
		if block != nil {
			defer block.Free()
		}
		if block != nil || err == nil || !strings.HasPrefix(err.Error(), "JOSS-JIT-IMAGE-007:") ||
			!strings.Contains(err.Error(), bad.Library+"::"+bad.Symbol) || loaded() {
			t.Fatalf("partial load of %s::%s: block %v, error %v, library loaded %t", bad.Library, bad.Symbol, block, err, loaded())
		}
	}

	img := jitImportTestImage(imp)
	seed, err := newHostSeedRuntime(&leaf.BackendSeedArtifact{
		OS: runtime.GOOS, Arch: runtime.GOARCH, NativeJBC1: true,
		Text: img.Text, ROData: img.ROData, RODataRVA: img.RODataRVA,
		DataRVA: img.DataRVA, PageAlign: img.PageAlign, DataSize: img.DataSize,
		DynamicImports: []leaf.BackendSeedImport{{DLL: library, Symbol: symbol, DataSlotOffset: img.Imports[0].DataSlotOffset}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer seed.block.Free()
	if !loaded() {
		t.Fatalf("seed did not retain %s", library)
	}
	block, err := publishJossImage(img)
	if err != nil {
		t.Fatal(err)
	}
	exe := &jossJITExecutable{block: block}
	defer exe.Free()
	if err := seed.block.Free(); err != nil {
		t.Fatal(err)
	}
	if err := seed.block.Free(); err != nil || !loaded() {
		t.Fatalf("releasing seed invalidated application import %s: %v", library, err)
	}

	done := make(chan error, 1)
	_, err = block.WithEntry(func(uintptr) (uintptr, error) {
		go func() { done <- exe.Free() }()
		timeout := time.After(5 * time.Second)
		for block.freeMu.TryLock() {
			block.freeMu.Unlock()
			select {
			case <-done:
				t.Fatal("Free completed during an active entry")
			case <-timeout:
				t.Fatal("Free did not start")
			default:
				runtime.Gosched()
			}
		}
		if !loaded() {
			t.Fatalf("Free unloaded %s during an active entry", library)
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || loaded() {
		t.Fatalf("last Free: error %v, %s loaded %t", err, library, loaded())
	}
}
