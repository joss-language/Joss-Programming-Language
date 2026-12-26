package native

import (
	"fmt"

	"github.com/jossecurity/joss/pkg/ir"
)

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

// Index once when checking a whole library against the same immutable IR.
func indexImageCalls(prog *ir.Program) (calls, targets map[string]bool) {
	calls = make(map[string]bool)
	targets = make(map[string]bool)
	visitImageCalls(prog, func(name string, source callSource) bool {
		if source != indirectCall {
			calls[name] = true
			calls["fn_"+name] = true
		}
		if source != externCall {
			targets[name] = true
			targets["fn_"+name] = true
			targets["joss_"+name] = true
		}
		return false
	})
	return calls, targets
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
		withProbe, err := ir.LinkCollectorProbe(prog, target.OS)
		if err != nil {
			return nil, err
		}
		prog = withProbe
	}
	calls, _ := indexImageCalls(prog)
	linked, err := ir.LinkScalarMath(prog, func(names ...string) bool {
		for _, name := range names {
			if calls[name] {
				return true
			}
		}
		return false
	})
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
	if target.OS != "windows" && programUsesAny(prog, "fn_sleep", "fn_usleep") {
		prog, err = ir.LinkPOSIXTimer(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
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
		prog, err = ir.LinkWorkerContext(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
		if programUsesAny(prog, "fn_sleep", "fn_usleep") {
			prog, err = ir.LinkTaskTimer(prog)
			if err != nil {
				return nil, err
			}
			prog, err = ir.LinkWorkerTimer(prog, target.OS, target.Arch)
			if err != nil {
				return nil, err
			}
		}
	}
	if programUsesAny(prog, "__joss_future_detach", "fn___joss_future_detach", "__joss_future_report_detached", "fn___joss_future_report_detached") {
		prog, err = ir.LinkFutureDetached(prog)
		if err != nil {
			return nil, err
		}
	} else if programUsesAny(prog, "__joss_future_report_aborted", "fn___joss_future_report_aborted") {
		prog, err = ir.LinkFutureAbortReport(prog)
		if err != nil {
			return nil, err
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
	if !usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "joss_stream_read", "joss_stream_write", "joss_stream_seek", "joss_stream_extent", "joss_stream_sync", "joss_stream_close") {
		if target.OS == "windows" {
			prog, err = ir.LinkWindowsStreams(prog)
		} else {
			prog, err = ir.LinkPOSIXStreams(prog, target.OS, target.Arch)
		}
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "joss_file_ring_slot", "joss_file_ring_event", "joss_file_ring_setup", "joss_file_ring_enter", "joss_file_ring_register", "joss_file_ring_poll", "joss_file_ring_load32", "joss_file_ring_store32", "joss_darwin_file_aio_append", "joss_darwin_file_aio_transfer") {
		prog, err = ir.LinkInactiveFileIO(prog)
		if err != nil {
			return nil, err
		}
	}
	if (usesLinuxIOCancellation(target, prog) && programUsesAny(prog, "joss_file_ring_slot")) || usesDarwinFileAIO(target, prog) {
		prog, err = ir.LinkPOSIXTaskStreams(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if usesFileTransferOwner(target, prog) {
		if target.OS == "windows" {
			prog, err = ir.LinkWindowsTaskStreams(prog)
			if err != nil {
				return nil, err
			}
		}
		prog, err = ir.LinkFileTransfer(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "joss_csprng_bytes") {
		prog, err = ir.LinkEntropy(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
	}
	if target.OS != "windows" && programUsesAny(prog, "joss_process_run") {
		prog, err = ir.LinkProcessWait(prog, target.OS, target.Arch)
		if err != nil {
			return nil, err
		}
		prog, err = ir.LinkPOSIXProcessLaunch(prog, target.OS, target.Arch, usesLinkedProcessCancellation(target, prog))
		if err != nil {
			return nil, err
		}
	}
	if target.OS == "windows" && programUsesAny(prog, "__joss_win_wait_process") {
		prog, err = ir.LinkWindowsProcessWait(prog, usesWindowsIOCancellation(target, prog))
		if err != nil {
			return nil, err
		}
	} else if usesProcessEvents(target, prog) {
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
	if programUsesAny(prog, "joss_channel_event_register") {
		prog, err = ir.LinkChannelRegistration(prog)
		if err != nil {
			return nil, err
		}
	}
	if programUsesAny(prog, "joss_channel_event_new", "joss_channel_event_signal", "joss_channel_event_wait", "joss_channel_event_destroy") {
		prog, err = ir.LinkChannelEvents(prog, target.OS)
		if err != nil {
			return nil, err
		}
		if target.OS == "linux" || target.OS == "android" {
			prog, err = ir.LinkLinuxPipe(prog)
			if err != nil {
				return nil, err
			}
		} else if target.OS == "darwin" {
			prog, err = ir.LinkDarwinPipe(prog)
			if err != nil {
				return nil, err
			}
		}
	}
	integer, floating := numericTextUses(prog)
	prog, err = ir.LinkNumberText(prog, integer, floating)
	if err != nil {
		return nil, err
	}
	return ir.GuardStructAccesses(prog)
}

func usesFutureCompletion(prog *ir.Program) bool {
	return programUsesAny(prog, "fn_async") && programUsesAny(prog, "fn_await", "__joss_future_detach", "fn___joss_future_detach")
}

func usesCancellableTasks(prog *ir.Program) bool {
	return programUsesAny(prog, "fn_async") && programUsesAny(prog, "fn_cancel")
}

func usesLinuxIOCancellation(target Target, prog *ir.Program) bool {
	return (target.OS == "linux" || target.OS == "android") && usesCancellableTasks(prog)
}

func usesWindowsIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "windows" && usesCancellableTasks(prog)
}

func usesDarwinIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "darwin" && usesCancellableTasks(prog)
}

func usesFutureIOCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) || usesWindowsIOCancellation(target, prog) || usesDarwinIOCancellation(target, prog)
}

func usesLinuxProcessCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) && programUsesAny(prog, "joss_process_run")
}

func usesDarwinProcessCancellation(target Target, prog *ir.Program) bool {
	return usesDarwinIOCancellation(target, prog) && programUsesAny(prog, "joss_process_run")
}

func usesLinkedProcessCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxProcessCancellation(target, prog) || usesDarwinProcessCancellation(target, prog)
}

func usesProcessEvents(target Target, prog *ir.Program) bool {
	return usesLinkedProcessCancellation(target, prog) ||
		usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "__joss_win_wait_process")
}

func usesFileTransferOwner(target Target, prog *ir.Program) bool {
	return usesDarwinFileAIO(target, prog) ||
		usesWindowsIOCancellation(target, prog) && programUsesAny(prog, "joss_stream_read", "joss_stream_write")
}

func usesDarwinFileAIO(target Target, prog *ir.Program) bool {
	return usesDarwinIOCancellation(target, prog) && programUsesAny(prog, "joss_darwin_file_aio_transfer")
}
