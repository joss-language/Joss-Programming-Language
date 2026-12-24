package native

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

// EncodeSeedRequest resolves the same runtime dependencies as application JIT.
func EncodeSeedRequest(prog *ir.Program, target Target) ([]byte, error) {
	linked, err := linkImageLibraries(prog, target)
	if err != nil {
		return nil, err
	}
	if err := ir.NewVerifier().Verify(linked); err != nil {
		return nil, err
	}
	return encodeJossBackendRequest(linked, target, "jit", false, checkSeedSymbol)
}

// The selector must know the names of application services. Those string
// literals are data. Reject actual calls, definitions and function references
// after the transitive runtime owners have been selected.
func checkSeedSymbol(symbol string) error {
	for _, service := range []string{"joss_channel_event_signal", "joss_channel_event_wait", "__joss_sched_start_worker"} {
		if strings.Contains(symbol, service) {
			return fmt.Errorf("JOSS-SEED-004: compiler request retained application service %s", symbol)
		}
	}
	return nil
}

// StripMailboxStaticInit removes zero-initializations for JossBackendMailbox::$* from
// __joss_init_static_globals so the host Go process can populate the mailbox before CallFunc0.
func StripMailboxStaticInit(prog *ir.Program) {
	if prog == nil {
		return
	}
	initFn := prog.Functions["__joss_init_static_globals"]
	if initFn == nil {
		return
	}
	for _, blk := range initFn.Blocks {
		kept := make([]ir.Instruction, 0, len(blk.Instructions))
		for _, inst := range blk.Instructions {
			if st, ok := inst.(*ir.GlobalStoreInst); ok && strings.HasPrefix(st.GlobalName, "JossBackendMailbox::$") {
				continue
			}
			kept = append(kept, inst)
		}
		blk.Instructions = kept
	}
}
