package native

import (
	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
	"testing"
)

func TestParkedFrameHomes(t *testing.T) {
	for _, cpu := range []string{"amd64", "arm64"} {
		t.Run(cpu, func(t *testing.T) {
			abi, err := leaf.Stack(cpu)
			if err != nil {
				t.Fatal(err)
			}
			fn := ir.NewFunction("hold", ir.TypeVoid)
			fn.AddParam("event", ir.TypeI64)
			var offsets []int32
			collect := func(d int32) { offsets = append(offsets, d) }
			if err := initializeParkedFrame(fn, abi, 3, collect); err != nil || len(offsets) != 0 {
				t.Fatalf("ordinary frame %v, %v", offsets, err)
			}
			entry := ir.NewFunction("main", ir.TypeI64)
			if err := initializeParkedFrame(entry, abi, 2, collect); err != nil || len(offsets) != 2 {
				t.Fatalf("entry frame %v, %v", offsets, err)
			}
			offsets = nil
			timer := ir.NewFunction("delay", ir.TypeVoid)
			timer.EntryBlock.AddInstruction(&ir.ExternCallInst{Symbol: "joss_timer_wait"})
			if err := initializeParkedFrame(timer, abi, 1, collect); err != nil || len(offsets) != 1 {
				t.Fatalf("timer frame %v, %v", offsets, err)
			}
			offsets = nil
			handler := ir.NewBasicBlock(1, "handler")
			handler.AddInstruction(&ir.ExternCallInst{Symbol: "joss_channel_event_wait"})
			fn.EntryBlock.AddInstruction(&ir.TryCatchInst{CatchBlocks: []*ir.BasicBlock{handler}})
			if err := initializeParkedFrame(fn, abi, 3, collect); err != nil || len(offsets) != 3 {
				t.Fatalf("parked frame %v, %v", offsets, err)
			}
			for i, got := range offsets {
				want, err := abi.Local(i + 1)
				if err != nil || got != want {
					t.Fatalf("home %d offset %d, want %d (%v)", i, got, want, err)
				}
			}
		})
	}
}
