package native

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

// IR calls are immutable during emission. The list of linker references grows
// as helpers are selected, so only newly appended records need indexing.
type imageSymbols struct {
	program        *ir.Program
	calls, targets map[string]bool
	indexed        int
	labels         map[string]bool
}

func (b *nativeImage) indexCalls() {
	s := &b.symbols
	if s.program == b.prog {
		return
	}
	s.program = b.prog
	s.calls, s.targets = indexImageCalls(b.prog)
}
func (b *nativeImage) programUsesAny(names ...string) bool {
	b.indexCalls()
	for _, name := range names {
		if b.symbols.calls[name] {
			return true
		}
	}
	return false
}
func (b *nativeImage) hasRelocTarget(names ...string) bool {
	b.indexCalls()
	s := &b.symbols
	if s.labels == nil || s.indexed > len(b.relocs) {
		s.labels = make(map[string]bool)
		s.indexed = 0
	}
	for _, r := range b.relocs[s.indexed:] {
		if r.kind == relocTextLabel || r.kind == relocBranch {
			s.labels[r.targetLabel] = true
		}
	}
	s.indexed = len(b.relocs)
	for _, name := range names {
		if s.labels[name] || s.targets[name] {
			return true
		}
	}
	return false
}

// Only a physical wait adapter introduces this call. Async programs that
// cancel timers or channels alone need no I/O registration code.
func (b *nativeImage) emitFutureIO(target Target, emit func(*ir.Function) error) error {
	if target.OS == "windows" && b.hasRelocTarget("fn___joss_win_socket_dispatch") {
		if err := ir.EmitWindowsSocketOperations(b.prog, target.Arch, emit); err != nil {
			return err
		}
	} else if target.OS == "windows" && b.hasRelocTarget("fn___joss_socket_tls_wait") {
		if err := ir.EmitWindowsSocketTLS(b.prog, target.Arch, emit); err != nil {
			return err
		}
	} else if target.OS == "darwin" && !usesDarwinIOCancellation(target, b.prog) && b.hasRelocTarget("fn___joss_socket_connect_wait") {
		if err := ir.EmitDarwinDial(b.prog, target.Arch, b.defineLabel, emit); err != nil {
			return err
		}
	} else if b.hasRelocTarget("fn___joss_socket_transfer", "fn___joss_socket_connect_wait",
		"fn___joss_socket_accept_wait", "fn___joss_socket_tls_wait") {
		osName := target.OS
		if osName == "android" && target.Arch == "arm64" {
			osName = "linux" // eventfd, poll and socket syscalls share the AArch64 kernel ABI
		}
		if err := ir.EmitSocketTransfer(b.prog, osName, target.Arch, b.defineLabel, emit); err != nil {
			return err
		}
	}
	const name = "__joss_future_io_update"
	if !b.hasRelocTarget("fn_" + name) {
		return nil
	}
	linked, err := ir.LinkFutureIO(b.prog)
	if err != nil {
		return err
	}
	if linked == b.prog {
		return nil
	}
	return emit(linked.Functions[name])
}

// Inspect calls after lowering the program, before adding the formatters'
// own dependencies. A mixed value can contain a boxed float on either CPU.
// Forward references introduced by the verified Joss formatters use the
// same internal argument convention even on System V hosts.
func internalRuntimeSymbol(symbol string) bool {
	switch symbol {
	case "__joss_sched_start_worker", "__joss_sched_wake_one", "joss_sched_event_lock", "joss_sched_event_unlock":
		return true
	case "joss_worker_capacity_publish", "joss_worker_active_cpus":
		return true
	case "joss_future_cancel_store", "joss_future_cancel_release", "joss_future_reserve", "joss_future_rollback", "__joss_sched_spawn":
		return true
	case "joss_channel_share_request", "joss_channel_is_valid", "joss_generator_is_valid", "joss_future_wait_lock", "joss_future_wait_unlock", "joss_future_publish":
		return true
	case "__joss_os_alloc_pages", "__joss_os_free_pages":
		return true
	case "__joss_alloc_leaf_text", "__joss_alloc_leaf_bytes", "joss_unbox_value", "joss_timer_wait", "__joss_timer_enqueue", "__joss_timer_cancel", "fn___joss_decimal_to_int", "fn_Mutex_new":
		return true
	}
	return internalFormatSymbol(symbol) || isSocketPrimitive(symbol)
}

func internalFormatSymbol(symbol string) bool {
	switch symbol {
	case "fn___joss_checked_quotient", "fn___joss_decimal_format", "joss_f64_to_string", "joss_i64_to_str", "__joss_os_write", "__joss_rt_strlen":
		return true
	}
	return false
}

func (b *nativeImage) emitFloatFormat(emit func(*ir.Function) error) error {
	if !b.hasRelocTarget("joss_f64_to_string") {
		return nil
	}
	return ir.EmitFloatFormat(b.prog, b.defineLabel, emit)
}

// A failed pointer guard in the unwinder cannot safely consult that same
// handler chain again. Keep the fault message and abort through the panic path.
func nativeExceptionTarget(fn *ir.Function) string {
	if ir.IsExceptionUnwinder(fn) {
		return "joss_panic"
	}
	return "__joss_rt_throw"
}

// Emit one copy of each referenced task-local trace sequence, after late
// runtime owners. Synchronous calls use the shorter direct address forms.
func (b *nativeImage) emitTraceHelpers(enter, leave, ret func()) {
	if b.hasRelocTarget(".trace_enter") {
		b.defineLabel(".trace_enter")
		enter()
		ret()
	}
	if b.hasRelocTarget(".trace_leave") {
		b.defineLabel(".trace_leave")
		leave()
		ret()
	}
}

func nativeStackFrameText(fn *ir.Function, line int) string {
	if fn == nil {
		return ""
	}
	if line <= 0 {
		line = fn.SourceLine
	}
	file := fn.SourceFile
	if strings.HasPrefix(file, "<std/") {
		file = strings.TrimSuffix(file, ">")
	}
	if idx := strings.LastIndexAny(file, `/\`); idx >= 0 {
		file = file[idx+1:]
	}
	if file == "" {
		file = "main.joss"
	}
	name := fn.Name
	if source := fn.Attributes["source_function"]; source != "" {
		name = source
	}
	return fmt.Sprintf("  at %s (%s:%d)\n", name, file, line)
}

// Resolve late Joss dependencies to a fixed point on both architectures.
// In particular a late owner can be the first user of string or byte views.
func (b *nativeImage) emitManagedOwners(target Target, label func(string), emit func(*ir.Function) error, finish func() error) error {
	return ir.EmitManagedRuntime(b.prog, b.hasRelocTarget, label, emit, func() error {
		if err := b.emitFutureIO(target, emit); err != nil {
			return err
		}
		if err := ir.EmitCheckedDivision(b.prog, b.hasRelocTarget, emit); err != nil {
			return err
		}
		if err := ir.EmitValueWords(b.prog, b.hasRelocTarget, label, emit); err != nil {
			return err
		}
		if err := ir.EmitOrdinalFloat(b.prog, b.hasRelocTarget, label, emit); err != nil {
			return err
		}
		if err := finish(); err != nil {
			return err
		}
		if b.hasRelocTarget("fn___joss_unwind_exception") {
			if err := ir.EmitExceptionUnwind(b.prog, emit); err != nil {
				return err
			}
		}
		if b.hasRelocTarget("fn___joss_panic_report", "fn___joss_panic_text") {
			if err := ir.EmitPanicReport(b.prog, emit); err != nil {
				return err
			}
		}
		if b.hasRelocTarget("fn___joss_console_string_payload") {
			return ir.EmitConsolePayload(b.prog, emit)
		}
		return nil
	})
}
