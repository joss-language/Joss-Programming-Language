package ir_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestOwnerListRegistersBeforeNextInitializer(t *testing.T) {
	prepared := preparedForPipeline(t, `
public class Ticket {
    public func free(): void { print(7) }
}
public func fail(): own<Ticket> { throw "second initializer" }
public func main(): int {
    own<Ticket> $first = new Ticket(), $second = fail()
    return 0
}
`)
	if prepared.HasErrors() {
		t.Fatalf("analysis: %v", prepared.Diagnostics)
	}
	p, err := ir.LowerAndVerify(prepared, "owner_list", nil)
	if err != nil {
		t.Fatal(err)
	}
	fn := p.Functions["main"]
	// The second initializer must run while the first owner already has
	// an exception handler. A plain sequence of constructor calls leaks.
	for _, inst := range fn.EntryBlock.Instructions {
		scope, ok := inst.(*ir.TryCatchInst)
		if !ok {
			continue
		}
		for _, block := range scope.TryBlocks {
			for _, inner := range block.Instructions {
				if call, ok := inner.(*ir.CallInst); ok && call.Callee == "fail" {
					return
				}
			}
		}
	}
	t.Fatal("second initializer not protected by the first owner")
}
