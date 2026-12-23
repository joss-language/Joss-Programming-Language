package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func TestPhase52WindowsChannelSignalBeforeWait(t *testing.T) {
	p := ir.NewProgram("events")
	main := ir.NewFunction("main", ir.TypeI64)
	p.AddFunction(main)
	event := &ir.TempValue{ID: 1, ValueType: ir.TypeI64}
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{Dest: event, Symbol: "joss_channel_event_new", CallingConv: "C", RetType: ir.TypeI64})
	for _, name := range []string{"signal", "wait"} {
		main.EntryBlock.AddInstruction(&ir.ExternCallInst{Symbol: "joss_channel_event_" + name, CallingConv: "C", Args: []ir.Value{event}, ArgTypes: []ir.Type{ir.TypeI64}, RetType: ir.TypeVoid})
	}
	// Ask the OS directly whether the handle is real and remains signalled.
	status := &ir.TempValue{ID: 2, ValueType: ir.TypeI64}
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{Dest: status, Symbol: "WaitForSingleObject", LibraryPath: "KERNEL32.dll", CallingConv: "win64", Args: []ir.Value{event, ir.NewConstInt(0, ir.TypeI64)}, ArgTypes: []ir.Type{ir.TypeI64, ir.TypeI64}, RetType: ir.TypeI64})
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{Symbol: "joss_channel_event_destroy", CallingConv: "C", Args: []ir.Value{event}, ArgTypes: []ir.Type{ir.TypeI64}, RetType: ir.TypeVoid})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: status})
	emitter := backend.NewJossNativeBackend(backend.Target{OS: "windows", Arch: runtime.GOARCH}, false)
	data, _, err := emitter.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "events.exe")
	if err := os.WriteFile(exe, data, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, exe).CombinedOutput(); err != nil {
		t.Fatalf("event wait: %v (%v) %s", err, ctx.Err(), out)
	}
	jit, err := emitter.CompileInMemory(p)
	if err != nil {
		t.Fatal(err)
	}
	defer jit.Free()
	if status, err := jit.Execute(); err != nil || status != 0 {
		t.Fatalf("JIT event wait: status=%d err=%v", status, err)
	}
}
