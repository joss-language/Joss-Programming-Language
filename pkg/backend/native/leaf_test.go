package native

import (
	"bytes"
	"errors"
	"github.com/jossecurity/joss/pkg/ir"
	"io"
	"runtime"
	"strings"
	"testing"
)

func leafProgram() *ir.Program {
	p := ir.NewProgram("test")
	f := ir.NewFunction("main", ir.TypeI64)
	p.AddFunction(f)
	f.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(42, ir.TypeI64)})
	return p
}

func TestJossSeedLeafJITAndAOT(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			target := Target{OS: "linux", Arch: arch}
			payload, trace, err := SelectCodeEmitter(target, false).Compile(leafProgram())
			if err != nil || len(payload) == 0 || !strings.Contains(trace, "Joss leaf v1 main return i64 42") {
				t.Fatalf("AOT trace or image missing: %v", err)
			}
		})
	}
	if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		t.Skip("Windows ARM64 JIT is unavailable")
	}
	emitter := SelectCodeEmitter(HostTarget(), false)
	exe, err := emitter.CompileInMemory(leafProgram())
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Free()
	var trace string
	switch b := emitter.(type) {
	case *MachineCodeBuilder:
		trace = b.asmListing.String()
	case *ARM64Builder:
		trace = b.asmListing.String()
	}
	if !strings.Contains(trace, "Joss leaf v1 main return i64 42") {
		t.Fatal("JIT did not use the selected Joss image")
	}
	n, err := exe.Execute()
	if err != nil || n != 42 {
		t.Fatalf("JIT returned %d, %v", n, err)
	}
}

type rejectLeaf struct{}

func (rejectLeaf) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestJossSeedLeafSelection(t *testing.T) {
	f := leafProgram().Functions["main"]
	target := Target{OS: "linux", Arch: "arm64"}
	selected, err := emitSeedLeaf(target, f, rejectLeaf{}, io.Discard)
	if !selected || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost selected error %v, %v", selected, err)
	}
	f.AddParam("unused", ir.TypeI64)
	var output bytes.Buffer
	if selected, err := emitSeedLeaf(target, f, &output, io.Discard); selected || err != nil || output.Len() != 0 {
		t.Fatal("out-of-domain leaf selected")
	}
}

func TestJossSeedLeafInternalArguments(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   ir.Opcode
		want int
	}{{"return", ir.OpReturn, 51}, {"add", ir.OpAdd, 60}, {"sub", ir.OpSub, 42}} {
		t.Run(tc.name, func(t *testing.T) {
			prog := ir.NewProgram("registers")
			fn := ir.NewFunction("calculate", ir.TypeI64)
			a := fn.AddParam("a", ir.TypeI64)
			var result ir.Value = a
			args := []ir.Value{ir.NewConstInt(51, ir.TypeI64)}
			if tc.op != ir.OpReturn {
				b := fn.AddParam("b", ir.TypeI64)
				args = append(args, ir.NewConstInt(9, ir.TypeI64))
				dest := fn.NewTemp(ir.TypeI64, "result")
				fn.EntryBlock.AddInstruction(&ir.BinaryInst{Dest: dest, Op: tc.op, Left: a, Right: b})
				result = dest
			}
			fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
			prog.AddFunction(fn)
			main := ir.NewFunction("main", ir.TypeI64)
			dest := main.NewTemp(ir.TypeI64, "called")
			main.EntryBlock.AddInstruction(&ir.CallInst{Dest: dest, Callee: fn.Name, Args: args})
			main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: dest})
			prog.AddFunction(main)
			for _, arch := range []string{"amd64", "arm64"} {
				_, trace, err := SelectCodeEmitter(Target{OS: "linux", Arch: arch}, false).Compile(prog)
				if err != nil || !strings.Contains(trace, "Joss leaf v1 calculate param_"+tc.name+" ") {
					t.Fatalf("%s: missing leaf or compile error: %v", arch, err)
				}
			}
			if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
				t.Skip("Windows ARM64 JIT is unavailable")
			}
			exe, err := SelectCodeEmitter(HostTarget(), false).CompileInMemory(prog)
			if err != nil {
				t.Fatal(err)
			}
			defer exe.Free()
			got, err := exe.Execute()
			if err != nil || int(got) != tc.want {
				t.Fatalf("got %d, %v; want %d", got, err, tc.want)
			}
		})
	}
}
