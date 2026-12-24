package native_test

import (
	"runtime"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

// Exercise every argument position with a harmless getpid. The kernel ignores
// the extra words. The caller keeps three different values live across the
// call, just as the channel owner does while ppoll blocks on a worker.
func syscallFrameProgram(arch string, words int) *ir.Program {
	p := ir.NewProgram("syscall_frame")
	constant := func(n int64) ir.Value { return ir.NewConstInt(n, ir.TypeI64) }
	number := int64(39)
	if arch == "arm64" {
		number = 172
	}
	callee := ir.NewFunction("probe", ir.TypeI64)
	first := callee.AddParam("first", ir.TypeI64)
	second := callee.AddParam("second", ir.TypeI64)
	third := callee.AddParam("third", ir.TypeI64)
	args := []ir.Value{constant(number), third, first, second, constant(7), constant(8), constant(9), constant(10)}
	result := callee.NewTemp(ir.TypeI64, "pid")
	callee.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: result, BuiltinID: "__joss_syscall", Args: args[:words]})
	callee.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
	p.AddFunction(callee)

	caller := ir.NewFunction("preserve", ir.TypeI64)
	a := caller.AddParam("a", ir.TypeI64)
	b := caller.AddParam("b", ir.TypeI64)
	c := caller.AddParam("c", ir.TypeI64)
	pid := caller.NewTemp(ir.TypeI64, "pid")
	sum := caller.NewTemp(ir.TypeI64, "sum")
	total := caller.NewTemp(ir.TypeI64, "total")
	caller.EntryBlock.AddInstruction(&ir.CallInst{Callee: "probe", Dest: pid, Args: []ir.Value{a, b, c}})
	caller.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: sum, Left: a, Right: b})
	caller.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: total, Left: sum, Right: c})
	caller.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: total})
	p.AddFunction(caller)

	main := ir.NewFunction("main", ir.TypeI64)
	value := main.NewTemp(ir.TypeI64, "value")
	main.EntryBlock.AddInstruction(&ir.CallInst{Callee: "preserve", Dest: value, Args: []ir.Value{constant(11), constant(12), constant(19)}})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: value})
	p.AddFunction(main)
	return p
}

func TestPhase52SyscallRegisterWindow(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			target := backend.Target{OS: "linux", Arch: arch}
			driver := backend.NewJossNativeBackend(target, false)
			for _, invalid := range []int{0, 8} {
				req, err := backend.EncodeJossBackendRequest(syscallFrameProgram(arch, invalid), target, "aot", false)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := driver.CompileWireRaw(req)
				if err != nil {
					t.Fatal(err)
				}
				if img, err := backend.DecodeJossBackendResponse(raw); img != nil || err == nil || !strings.Contains(err.Error(), "JOSS-SEL-008") {
					t.Fatalf("syscall with %d words: image=%v error=%v", invalid, img != nil, err)
				}
			}
			for _, words := range []int{6, 7} {
				p := syscallFrameProgram(arch, words)
				if runtime.GOOS != "linux" || runtime.GOARCH != arch {
					if _, _, err := driver.Compile(p); err != nil {
						t.Fatal(err)
					}
					t.Logf("cross-compiled Linux %s with %d words", arch, words)
					continue
				}
				if status, out := runAOTAndCapture(t, "syscall", driver, p); status != 42 || out != "" {
					t.Fatalf("%d words: AOT corrupted caller state: %d, %q", words, status, out)
				}
				executable, err := driver.CompileInMemory(p)
				if err != nil {
					t.Fatal(err)
				}
				status, err := executable.Execute()
				freeErr := executable.Free()
				if status != 42 || err != nil || freeErr != nil {
					t.Fatalf("%d words: JIT corrupted caller state: %d, %v, release %v", words, status, err, freeErr)
				}
			}
		})
	}
}
