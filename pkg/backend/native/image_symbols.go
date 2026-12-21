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

type callSource uint8

const (
	directCall callSource = iota
	externCall
	indirectCall
)

func visitImageCalls(program *ir.Program, visit func(string, callSource) bool) bool {
	if program == nil {
		return false
	}
	var scan func([]*ir.BasicBlock) bool
	scan = func(blocks []*ir.BasicBlock) bool {
		for _, block := range blocks {
			for _, inst := range block.Instructions {
				var name string
				source := directCall
				switch v := inst.(type) {
				case *ir.CallInst:
					name = v.Callee
				case *ir.CallBuiltinInst:
					name = v.BuiltinID
				case *ir.CallRuntimeInst:
					name = v.Func
				case *ir.CallHostServiceInst:
					name = v.ClassName + "_" + v.MethodName
				case *ir.ExternCallInst:
					name = v.Symbol
					source = externCall
				case *ir.CallIndirectInst:
					name = "joss_closure_prepare_call"
					source = indirectCall
				case *ir.TryCatchInst:
					if scan(v.TryBlocks) || scan(v.CatchBlocks) {
						return true
					}
					continue
				default:
					continue
				}
				if name != "" && visit(name, source) {
					return true
				}
			}
		}
		return false
	}
	for _, fn := range program.Functions {
		if scan(fn.Blocks) {
			return true
		}
	}
	return false
}

// Standalone capability checks do not own an image and can stop at first use.
func programUsesAny(program *ir.Program, names ...string) bool {
	if program == nil || len(names) == 0 {
		return false
	}
	want := make(map[string]bool, len(names))
	for _, name := range names {
		want[name] = true
	}
	return visitImageCalls(program, func(name string, source callSource) bool {
		return source != indirectCall && (want[name] || want["fn_"+name])
	})
}

func (b *nativeImage) indexCalls() {
	s := &b.symbols
	if s.program == b.prog {
		return
	}
	s.program = b.prog
	s.calls = make(map[string]bool)
	s.targets = make(map[string]bool)
	visitImageCalls(b.prog, func(name string, source callSource) bool {
		if source != indirectCall {
			s.calls[name] = true
			s.calls["fn_"+name] = true
		}
		if source != externCall {
			s.targets[name] = true
			s.targets["fn_"+name] = true
			s.targets["joss_"+name] = true
		}
		return false
	})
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

// Include conversions introduced by native lowering, even inside try/catch.
func numericTextUses(prog *ir.Program) (integer, floating bool) {
	dynamic := func(v ir.Value) bool { return v.Type().Kind == ir.TypeKindMixed || v.Type().Kind == ir.TypeKindUnknown }
	call := func(name string, args []ir.Value) {
		if len(args) == 0 {
			return
		}
		switch name {
		case "intval":
			kind := args[0].Type()
			integer = integer || (!kind.IsInteger() && kind.Kind != ir.TypeKindBool && kind.Kind != ir.TypeKindF64)
		case "floatval", "doubleval":
			floating = floating || args[0].Type().Kind == ir.TypeKindString
		}
	}
	var scan func([]*ir.BasicBlock)
	scan = func(blocks []*ir.BasicBlock) {
		for _, block := range blocks {
			for _, inst := range block.Instructions {
				switch v := inst.(type) {
				case *ir.CallInst:
					call(v.Callee, v.Args)
				case *ir.CallBuiltinInst:
					call(v.BuiltinID, v.Args)
				case *ir.BinaryInst:
					integer = integer || dynamic(v.Left) || dynamic(v.Right)
				case *ir.CompareInst:
					switch v.Op {
					case ir.OpCmpLt, ir.OpCmpLe, ir.OpCmpGt, ir.OpCmpGe, ir.OpSpaceship:
						integer = integer || dynamic(v.Left) || dynamic(v.Right)
					}
				case *ir.TryCatchInst:
					scan(v.TryBlocks)
					scan(v.CatchBlocks)
				}
			}
		}
	}
	for _, fn := range prog.Functions {
		scan(fn.Blocks)
	}
	return
}

func linkImageLibraries(prog *ir.Program, target Target, seedTables ...map[string][]map[string]string) (*ir.Program, error) {
	if programUsesAny(prog, "__joss_get_embedded_asset") {
		fn := prog.Functions["__joss_get_embedded_asset"]
		if fn == nil || len(fn.Params) != 1 || !fn.Params[0].Type().Equal(ir.TypeString) || !fn.ReturnType.Equal(ir.TypeString) {
			return nil, fmt.Errorf("invalid or missing embedded asset resolver __joss_get_embedded_asset")
		}
	}
	if programUsesAny(prog, "joss_memory_gc_collect_raw") {
		if err := ir.VerifyCollectorOwners(prog); err != nil {
			return nil, err
		}
	}
	var symbols nativeImage
	symbols.prog = prog
	linked, err := ir.LinkScalarMath(prog, symbols.programUsesAny)
	if err != nil {
		return nil, err
	}
	prog = linked
	if programUsesAny(prog, "fn___joss_integer_ratio") {
		linked, err := ir.LinkIntegerRatio(prog, programUsesAny(prog, "fn___joss_truncate_ratio"))
		if err != nil {
			return nil, err
		}
		prog = linked
	}
	if programUsesAny(prog, "fn___joss_index_present") {
		linked, err := ir.LinkIndexPresence(prog)
		if err != nil {
			return nil, err
		}
		prog = linked
	}
	if programUsesAny(prog, "fn_async", "fn_await", "joss_native_worker_capacity") {
		prog, err = ir.LinkWorkerCapacity(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	registerWait := programUsesAny(prog, "fn_cancel") && programUsesAny(prog, "fn_async", "fn_await", "joss_channel_share_request")
	prog, err = ir.LinkFutureWait(prog, usesFutureCompletion(prog), registerWait)
	if err != nil {
		return nil, err
	}
	if programUsesAny(prog, "fn___joss_future_checked") {
		prog, err = ir.LinkFutureCheck(prog)
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "fn_cancel") {
		prog, err = ir.LinkFutureCancelRequest(prog, usesFutureIOCancellation(target, prog))
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "fn_async", "fn_await") {
		prog, err = ir.LinkScheduler(prog)
		if err != nil {
			return nil, err
		}
		if programUsesAny(prog, "fn_sleep", "fn_usleep") {
			prog, err = ir.LinkTaskTimer(prog)
			if err != nil {
				return nil, err
			}
		}
	}
	if programUsesAny(prog, "Socket_tcp", "fn_Socket_tcp", "Socket_tls", "fn_Socket_tls") {
		prog, err = ir.LinkDial(prog)
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "Socket_listen", "fn_Socket_listen") {
		linked, err := ir.LinkListener(prog)
		if err != nil {
			return nil, err
		}
		prog = linked
	}

	tz := programUsesAny(prog, "fn___joss_timezone_data", "__joss_timezone_data")
	bytes := programUsesAny(prog, "fn___joss_file_get_bytes") || (target.OS != "windows" && tz)
	if bytes || programUsesAny(prog, "fn_file_get_contents") {
		prog, err = ir.LinkFileReaderForTarget(prog, bytes, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if usesFileTransferOwner(target, prog) {
		prog, err = ir.LinkFileTransfer(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if target.OS != "windows" && programUsesAny(prog, "joss_process_run") {
		prog, err = ir.LinkProcessWait(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if usesProcessEvents(target, prog) {
		prog, err = ir.LinkProcessEvents(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if tz {
		prog, err = ir.LinkTimezoneData(prog, target.OS)
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "__joss_db_get_table", "fn___joss_db_get_table", "__joss_db_set_table", "fn___joss_db_set_table") {
		var seeds map[string][]map[string]string
		if len(seedTables) > 0 {
			seeds = seedTables[0]
		}
		prog, err = ir.LinkGranDBStore(prog, seeds)
		if err != nil {
			return nil, err
		}
	}
	integer, floating := numericTextUses(prog)
	prog, err = ir.LinkNumberText(prog, integer, floating)
	if err != nil {
		return nil, err
	}
	return ir.GuardStructAccesses(prog)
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
	case "joss_channel_share_request", "joss_channel_is_valid", "joss_future_wait_lock", "joss_future_wait_unlock", "joss_future_publish":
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
