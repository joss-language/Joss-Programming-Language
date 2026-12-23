//go:build linux || darwin

package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func TestPhase52UnixChannelSignalBeforeWait(t *testing.T) {
	p := ir.NewProgram("events")
	main := ir.NewFunction("main", ir.TypeI64)
	p.AddFunction(main)
	event := &ir.TempValue{ID: 1, ValueType: ir.TypeI64}
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{Dest: event, Symbol: "joss_channel_event_new", CallingConv: "C", RetType: ir.TypeI64})
	// The second wait must see the same notification without a second writer.
	for _, op := range []string{"signal", "wait", "wait", "destroy"} {
		main.EntryBlock.AddInstruction(&ir.ExternCallInst{Symbol: "joss_channel_event_" + op, CallingConv: "C", Args: []ir.Value{event}, ArgTypes: []ir.Type{ir.TypeI64}, RetType: ir.TypeVoid})
	}
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	emitter := backend.NewJossNativeBackend(backend.HostTarget(), false)
	data, _, err := emitter.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "events")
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
