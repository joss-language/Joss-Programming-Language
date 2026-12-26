package native

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

const (
	jossWireReqMagic  = "JNB1"
	jossWireRespMagic = "JBC1"
	jossWireVersion   = 1
)

// JossBackendReloc represents a serialized relocation from the Joss native linker.
type JossBackendReloc struct {
	Offset uint32
	Kind   uint32
	Target string
	Addend int64
}

// JossBackendImport represents a serialized dynamic import resolved or emitted by Joss.
type JossBackendImport struct {
	Library        string
	Symbol         string
	DataSlotOffset uint32
}

// JossBackendImageResult is the structured output decoded from JBC1 wire bytes.
type JossBackendImageResult struct {
	Format          string
	TextRVA         uint32
	RODataRVA       uint32
	DataRVA         uint32
	DataSize        uint32
	PageAlign       uint32
	Text            []byte
	ROData          []byte
	DataOffsets     map[string]uint32
	RODataOffsets   map[string]uint32
	Relocs          []JossBackendReloc
	Imports         []JossBackendImport
	ExecutableBytes []byte
	TextSymbols     map[string]uint32
}

func writeWireString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(s)))
	buf.WriteString(s)
}

func encodeWireOperand(buf *bytes.Buffer, val ir.Value, checkSymbol func(string) error) error {
	if val == nil {
		buf.WriteByte(0)
		writeWireString(buf, "null")
		return nil
	}
	valType := val.Type().String()
	switch v := val.(type) {
	case *ir.ConstNull:
		buf.WriteByte(0)
		writeWireString(buf, valType)
	case *ir.ConstInt:
		buf.WriteByte(1)
		writeWireString(buf, valType)
		_ = binary.Write(buf, binary.LittleEndian, v.Val)
	case *ir.ConstBool:
		buf.WriteByte(2)
		writeWireString(buf, valType)
		if v.Val {
			buf.WriteByte(1)
		} else {
			buf.WriteByte(0)
		}
	case *ir.ConstFloat:
		buf.WriteByte(3)
		writeWireString(buf, valType)
		_ = binary.Write(buf, binary.LittleEndian, math.Float64bits(v.Val))
	case *ir.ConstString:
		buf.WriteByte(4)
		writeWireString(buf, valType)
		writeWireString(buf, v.Val)
	case *ir.TempValue:
		buf.WriteByte(5)
		writeWireString(buf, valType)
		writeWireString(buf, v.String())
	case *ir.ParamValue:
		buf.WriteByte(6)
		writeWireString(buf, valType)
		_ = binary.Write(buf, binary.LittleEndian, uint32(v.Index))
		writeWireString(buf, v.Name)
	case *ir.GlobalValue:
		buf.WriteByte(7)
		writeWireString(buf, valType)
		writeWireString(buf, v.Name)
	case *ir.ConstFnPtr:
		if checkSymbol != nil {
			if err := checkSymbol(v.FnName); err != nil {
				return err
			}
		}
		buf.WriteByte(8)
		writeWireString(buf, valType)
		writeWireString(buf, v.FnName)
	default:
		return fmt.Errorf("JOSS-WIRE-005: operando IR no serializable: %T", val)
	}
	return nil
}

// EncodeJossBackendRequest serializes a verified *ir.Program and build target into a versioned JNB1 packet.
func EncodeJossBackendRequest(prog *ir.Program, target Target, sinkMode string, guiMode bool) ([]byte, error) {
	return encodeJossBackendRequest(prog, target, sinkMode, guiMode, nil)
}

func encodeJossBackendRequest(prog *ir.Program, target Target, sinkMode string, guiMode bool, checkSymbol func(string) error) ([]byte, error) {
	if prog == nil {
		return nil, fmt.Errorf("JOSS-WIRE-006: programa IR nulo")
	}
	if sinkMode != "aot" && sinkMode != "aot-bin" && sinkMode != "jit" {
		return nil, fmt.Errorf("JOSS-WIRE-003: sinkMode inválido: %q", sinkMode)
	}
	if programUsesAny(prog, "joss_desktop_open_raw") {
		linked, err := ir.LinkDesktop(prog, target.OS == "windows" && guiMode)
		if err != nil {
			return nil, err
		}
		prog = linked
	}
	managedFuncs, aliasToCanonical, err := attachManagedRuntimeForWire(prog, target)
	if err != nil {
		return nil, err
	}
	allFuncs := make(map[string]*ir.Function, len(prog.Functions)+len(managedFuncs))
	for fnName, fn := range prog.Functions {
		allFuncs[fnName] = fn
	}
	for _, mf := range managedFuncs {
		if _, exists := allFuncs[mf.Name]; !exists {
			allFuncs[mf.Name] = mf
		}
	}
	trackExc := functionsHaveThrow(allFuncs)
	var buf bytes.Buffer
	buf.WriteString(jossWireReqMagic)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(jossWireVersion))
	writeWireString(&buf, target.OS)
	writeWireString(&buf, target.Arch)
	writeWireString(&buf, sinkMode)
	if guiMode {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}

	gNames := make([]string, 0, len(prog.Globals))
	for gn := range prog.Globals {
		gNames = append(gNames, gn)
	}
	sort.Strings(gNames)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(gNames)))
	for _, gn := range gNames {
		g := prog.Globals[gn]
		writeWireString(&buf, g.Name)
		writeWireString(&buf, g.Type.String())
	}

	fNames := make([]string, 0, len(allFuncs))
	for fn := range allFuncs {
		fNames = append(fNames, fn)
	}
	sort.Strings(fNames)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fNames)))
	for _, fName := range fNames {
		fn := allFuncs[fName]
		if checkSymbol != nil {
			if err := checkSymbol(fn.Name); err != nil {
				return nil, err
			}
		}
		writeWireString(&buf, fn.Name)
		retType := fn.ReturnType.String()
		if retType == "" {
			retType = "void"
		}
		writeWireString(&buf, retType)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fn.Params)))
		for _, p := range fn.Params {
			_ = binary.Write(&buf, binary.LittleEndian, uint32(p.Index))
			writeWireString(&buf, p.Name)
			writeWireString(&buf, p.ValueType.String())
		}

		flatBlocks, err := flattenBlocksForWire(prog, fn, fn.Blocks, "", "", trackExc, aliasToCanonical)
		if err != nil {
			return nil, err
		}
		if trackExc && len(flatBlocks) != 0 && fn.SourceFile != "" {
			// Pass source metadata only. The Joss selector constructs the frame
			// and emits it exclusively on the exceptional path.
			file := fn.SourceFile
			if strings.HasPrefix(file, "<std/") {
				file = strings.TrimSuffix(file, ">")
			}
			file = file[strings.LastIndexAny(file, "/\\")+1:]
			source := wireInstItem{op: "source", destType: strconv.Itoa(fn.SourceLine), extra: file}
			source.callee = fn.Attributes["source_function"]
			flatBlocks[0].insts = append([]wireInstItem{source}, flatBlocks[0].insts...)
		}
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(flatBlocks)))
		for _, fblk := range flatBlocks {
			writeWireString(&buf, fblk.label)
			_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fblk.insts)))
			for _, inst := range fblk.insts {
				op := inst.op
				dest := inst.dest
				destType := inst.destType
				callee := inst.callee
				if checkSymbol != nil && callee != "" {
					if err := checkSymbol(callee); err != nil {
						return nil, err
					}
				}
				extra := inst.extra
				args := inst.args
				writeWireString(&buf, op)
				writeWireString(&buf, dest)
				writeWireString(&buf, destType)
				writeWireString(&buf, callee)
				writeWireString(&buf, extra)
				_ = binary.Write(&buf, binary.LittleEndian, uint32(len(args)))
				for _, a := range args {
					if err := encodeWireOperand(&buf, a, checkSymbol); err != nil {
						return nil, err
					}
				}
			}

			if fblk.forceJump != "" {
				writeWireString(&buf, "jump")
				_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
				_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
				writeWireString(&buf, fblk.forceJump)
			} else if fblk.term == nil {
				writeWireString(&buf, "unreachable")
				_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
				_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
			} else {
				writeWireString(&buf, string(fblk.term.Opcode()))
				tOps := fblk.term.Operands()
				_ = binary.Write(&buf, binary.LittleEndian, uint32(len(tOps)))
				for _, to := range tOps {
					if err := encodeWireOperand(&buf, to, checkSymbol); err != nil {
						return nil, err
					}
				}
				succs := fblk.term.Successors()
				_ = binary.Write(&buf, binary.LittleEndian, uint32(len(succs)))
				for _, s := range succs {
					lbl := ""
					if s != nil {
						lbl = s.Label
					}
					writeWireString(&buf, lbl)
				}
			}
		}
	}
	return buf.Bytes(), nil
}

type wireInstItem struct {
	op       string
	dest     string
	destType string
	callee   string
	extra    string
	args     []ir.Value
}

type wireFlatBlock struct {
	label     string
	insts     []wireInstItem
	term      ir.Terminator
	forceJump string
}

func blocksHaveThrow(blocks []*ir.BasicBlock) bool {
	for _, blk := range blocks {
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *ir.ThrowInst:
				return true
			case *ir.TryCatchInst:
				if blocksHaveThrow(i.TryBlocks) || blocksHaveThrow(i.CatchBlocks) {
					return true
				}
			}
		}
	}
	return false
}

func functionsHaveThrow(funcs map[string]*ir.Function) bool {
	for _, fn := range funcs {
		if blocksHaveThrow(fn.Blocks) {
			return true
		}
	}
	return false
}

func wireStringComparison(c *ir.CompareInst) bool {
	if compareStrings(c) {
		return true
	}
	_, leftNull := c.Left.(*ir.ConstNull)
	_, rightNull := c.Right.(*ir.ConstNull)
	return !leftNull && !rightNull && c.Left.Type().Kind == ir.TypeKindString && c.Right.Type().Kind == ir.TypeKindString
}

func scanRefsInBlocks(prog *ir.Program, fn *ir.Function, blocks []*ir.BasicBlock, refs map[string]bool) {
	for _, blk := range blocks {
		for _, rawInst := range blk.Instructions {
			if tc, ok := rawInst.(*ir.TryCatchInst); ok {
				scanRefsInBlocks(prog, fn, tc.TryBlocks, refs)
				scanRefsInBlocks(prog, fn, tc.CatchBlocks, refs)
				continue
			}
			if fn != nil {
				rawInst = ir.CheckedIntegerInstruction(fn, rawInst)
			}
			for _, op := range rawInst.Operands() {
				if fp, ok := op.(*ir.ConstFnPtr); ok && fp.FnName != "" {
					refs[fp.FnName] = true
				}
			}
			switch concrete := rawInst.(type) {
			case *ir.CompareInst:
				if wireStringComparison(concrete) {
					refs["__joss_rt_strcmp"] = true
				}
			case *ir.CallHostServiceInst:
				refs["fn_"+jossHostServiceFunctionName(prog, concrete.ClassName, concrete.MethodName)] = true
			case *ir.CallInst:
				refs[concrete.Callee] = true
				refs["fn_"+concrete.Callee] = true
			case *ir.CallRuntimeInst:
				refs[concrete.Func] = true
				refs["joss_"+concrete.Func] = true
				refs["fn_"+concrete.Func] = true
				switch concrete.Func {
				case "is_map":
					refs["joss_is_map"] = true
					refs["fn_is_map"] = true
				case "is_truthy":
					refs["joss_is_truthy"] = true
					refs["fn_is_truthy"] = true
				case "str_concat":
					refs["joss_str_concat"] = true
					refs["fn_str_concat"] = true
				case "joss_word_equal":
					refs["joss_word_equal"] = true
				}
			case *ir.CallBuiltinInst:
				refs[concrete.BuiltinID] = true
				if alias := wireBuiltinOwnerAliases[concrete.BuiltinID]; alias != "" {
					refs["fn_"+alias] = true
				}
				switch concrete.BuiltinID {
				case "count", "len", "array_push", "append", "array_pop", "array_key_exists",
					"is_array", "is_int", "is_integer", "is_float", "is_double", "is_null", "is_map", "is_string", "__joss_value_kind",
					"boolval", "strval", "__joss_binary_length", "__joss_byte_string":
					refs["fn_"+concrete.BuiltinID] = true
				case "strlen":
					refs["__joss_rt_strlen"] = true
				}
			case *ir.CallIndirectInst:
				refs["joss_closure_prepare_call"] = true
			case *ir.ExternCallInst:
				if concrete.LibraryPath == "" && concrete.Symbol != "" {
					refs[concrete.Symbol] = true
					switch concrete.Symbol {
					case "joss_channel_share_request":
						refs["__joss_channel_share"] = true
						refs["__joss_request_publish"] = true
					case "joss_worker_invoke":
						// The worker calls the closure indirectly even if this
						// program contains only a dynamic await, without async.
						refs["joss_closure_prepare_call"] = true
					case "joss_storage_size":
						refs["__joss_rt_strlen"] = true
					case "joss_future_strlen":
						refs["__joss_rt_strlen"] = true
					case "joss_future_stderr_write":
						refs["__joss_os_write"] = true
					case "joss_req_arena_begin":
						refs["__joss_managed_arena_begin"] = true
					case "joss_req_arena_pause":
						refs["__joss_managed_arena_pause"] = true
					case "joss_req_arena_resume":
						refs["__joss_managed_arena_resume"] = true
					case "joss_req_arena_reset":
						refs["__joss_managed_arena_detach"] = true
						refs["__joss_managed_request_take"] = true
						refs["__joss_managed_heap_promote"] = true
						refs["__joss_managed_arena_finish"] = true
					case "joss_memory_arena_used_raw":
						refs["__joss_managed_arena_used"] = true
					case "joss_owned_scope_begin":
						refs["__joss_managed_arena_scope_begin"] = true
					case "joss_owned_scope_end":
						refs["__joss_managed_arena_scope_end"] = true
					case "joss_owned_scope_destroy":
						refs["__joss_managed_arena_scope_destroy"] = true
					}
				}
			case *ir.BoxValueInst:
				refs["joss_box_value"] = true
			case *ir.UnboxValueInst:
				refs["joss_unbox_value"] = true
			case *ir.NewObjectInst:
				refs["joss_obj_new"] = true
			case *ir.LoadFieldInst:
				if _, call := selectField(prog, concrete.Obj, concrete.FieldName, concrete.Dest, nil); call != nil {
					refs[call.Func] = true
				}
			case *ir.StoreFieldInst:
				if _, call := selectField(prog, concrete.Obj, concrete.FieldName, nil, concrete.Val); call != nil {
					refs[call.Func] = true
				}
			case *ir.NewArrayInst, *ir.NewMapInst, *ir.ArrayGetInst, *ir.ArraySetInst, *ir.MapGetInst, *ir.MapSetInst, *ir.MapDeleteInst:
				_ = emitCollectionCalls(rawInst, func(c ir.Instruction) error {
					if cr, ok := c.(*ir.CallRuntimeInst); ok {
						refs[cr.Func] = true
					}
					return nil
				})
			}
		}
		if blk.Terminator != nil {
			for _, op := range blk.Terminator.Operands() {
				if fp, ok := op.(*ir.ConstFnPtr); ok && fp.FnName != "" {
					refs[fp.FnName] = true
				}
			}
		}
	}
}

func attachManagedRuntimeForWire(prog *ir.Program, target Target) ([]*ir.Function, map[string]string, error) {
	refs := make(map[string]bool)
	if functionsHaveThrow(prog.Functions) {
		refs["__joss_panic_report"] = true
	}
	for _, fn := range prog.Functions {
		scanRefsInBlocks(prog, fn, fn.Blocks, refs)
	}
	aliasToCanonical := make(map[string]string)
	if refs["joss_desktop_open_raw"] {
		owner := "__joss_desktop_unavailable"
		if prog.Functions["__joss_desktop_open"] != nil {
			owner = "__joss_desktop_open"
		}
		aliasToCanonical["joss_desktop_open_raw"] = owner
	}
	if f := prog.Functions["__joss_gc_measure"]; f != nil && strings.HasPrefix(f.SourceFile, "<std/sys/gc_probe.") {
		aliasToCanonical["joss_gc_measure"] = f.Name
	}
	if ring := prog.Functions["__joss_file_ring_setup"]; ring != nil && ring.SourceFile == "<std/sys/io_async.linux.joss>" {
		for _, name := range []string{"joss_file_ring_page_bytes", "joss_file_ring_setup", "joss_file_ring_enter", "joss_file_ring_register"} {
			aliasToCanonical[name] = "__" + name
		}
		aliasToCanonical["joss_file_ring_event"] = "__joss_process_eventfd"
		aliasToCanonical["joss_file_ring_poll"] = "__joss_process_poll"
		aliasToCanonical["joss_future_cancel_release"] = "__joss_posix_io_release"
	}
	if aio := prog.Functions["__joss_file_aio_transfer"]; aio != nil && aio.SourceFile == "<std/sys/io_async.darwin.joss>" {
		for _, name := range []string{"active", "append", "transfer"} {
			aliasToCanonical["joss_darwin_file_aio_"+name] = "__joss_file_aio_" + name
		}
		aliasToCanonical["joss_file_aio_suspend"] = "__joss_file_aio_suspend"
		aliasToCanonical["joss_file_aio_result"] = "__joss_file_aio_result"
		aliasToCanonical["joss_stream_register"] = "__joss_posix_io_register"
		aliasToCanonical["joss_future_cancel_release"] = "__joss_file_aio_release"
	}
	if f := prog.Functions["__joss_csprng_fill"]; f != nil && strings.HasPrefix(f.SourceFile, "<std/sys/entropy.") {
		aliasToCanonical["joss_csprng_bytes"] = f.Name
	}
	if f := prog.Functions["__joss_process_run"]; f != nil && f.SourceFile == "<std/sys/process_launch.posix.joss>" {
		aliasToCanonical["joss_process_run"] = f.Name
		if entry := prog.Functions["__joss_process_run_task"]; entry != nil && entry.SourceFile == "<std/sys/process_task.posix.joss>" {
			aliasToCanonical["joss_process_run"] = entry.Name
			aliasToCanonical["joss_future_cancel_release"] = "__joss_posix_io_release"
			for _, name := range []string{"joss_process_eventfd", "joss_process_register", "joss_process_poll", "joss_process_close", "joss_process_subscribe"} {
				if prog.Functions["__"+name] != nil {
					aliasToCanonical[name] = "__" + name
				}
			}
		}
		if wait := prog.Functions["__joss_process_wait_raw"]; wait != nil && strings.HasPrefix(wait.SourceFile, "<std/sys/process_launch.") {
			aliasToCanonical["joss_process_wait_raw"] = wait.Name
		}
	}
	emittedNames := make(map[string]bool)
	var pendingAliases []string
	var managedFuncs []*ir.Function

	referenced := func(names ...string) bool {
		for _, n := range names {
			if refs[n] || refs["fn_"+n] {
				return true
			}
		}
		return false
	}
	registerLabel := func(alias string) {
		pendingAliases = append(pendingAliases, alias)
	}
	emitFn := func(fn *ir.Function) error {
		if fn == nil {
			pendingAliases = nil
			return nil
		}
		aliasToCanonical["fn_"+fn.Name] = fn.Name
		for _, a := range pendingAliases {
			aliasToCanonical[a] = fn.Name
		}
		pendingAliases = nil
		if emittedNames[fn.Name] {
			return nil
		}
		emittedNames[fn.Name] = true
		managedFuncs = append(managedFuncs, fn)
		if !refs["__joss_panic_report"] && blocksHaveThrow(fn.Blocks) {
			refs["__joss_panic_report"] = true
		}
		scanRefsInBlocks(prog, fn, fn.Blocks, refs)
		return nil
	}

	for {
		before, refCount := len(managedFuncs), len(refs)
		if referenced("async") {
			refs["__joss_future_start"] = true
			refs["__joss_request_publish"] = true
			refs["__joss_managed_closure_prepare"] = true
		}
		if referenced("joss_memory_rss_raw") && (target.OS == "linux" || target.OS == "android") {
			refs["__joss_parse_statm_pages"] = true
		}
		if referenced("joss_memory_gc_collect_raw") {
			refs["__joss_managed_heap_sweep"] = true
		}
		if referenced("__joss_gc_alloc", "__joss_managed_alloc") {
			refs["__joss_managed_heap_allocate"] = true
			refs["__joss_managed_heap_release"] = true
			refs["__joss_managed_arena_reset"] = true
			refs["__joss_managed_arena_allocate"] = true
		}
		if referenced("joss_channel_lock_new") {
			refs["__joss_mutex_new"] = true
		}
		if referenced("__joss_os_alloc") {
			refs["__joss_managed_arena_allocate"] = true
			refs["__joss_managed_arena_reset"] = true
		}
		if referenced("__joss_alloc_leaf_bytes", "__joss_alloc_leaf_text", "__joss_socket_alloc_receive_buffer") {
			refs["__joss_managed_leaf_bytes"] = true
		}
		if err := ir.EmitManagedCollections(prog, referenced, registerLabel, emitFn); err != nil {
			return nil, nil, err
		}
		if err := ir.EmitCheckedDivision(prog, referenced, emitFn); err != nil {
			return nil, nil, err
		}
		if err := ir.EmitValueWords(prog, referenced, registerLabel, emitFn); err != nil {
			return nil, nil, err
		}
		if err := ir.EmitOrdinalFloat(prog, referenced, registerLabel, emitFn); err != nil {
			return nil, nil, err
		}
		if referenced("joss_f64_to_string", "joss_f64_to_str", "fn_joss_f64_to_string") {
			if err := ir.EmitFloatFormat(prog, registerLabel, emitFn); err != nil {
				return nil, nil, err
			}
		}
		if err := ir.EmitTimers(prog, referenced("fn_sleep", "sleep"), referenced("fn_usleep", "usleep"), registerLabel, emitFn); err != nil {
			return nil, nil, err
		}
		if err := ir.EmitClockOwners(prog, target.OS, referenced("fn_time", "time"), referenced("fn_microtime", "microtime"), referenced("__joss_local_utc_offset"), registerLabel, emitFn); err != nil {
			return nil, nil, err
		}
		if referenced("__joss_panic_report", "__joss_panic_text", "joss_print_mixed", "joss_to_string", "fn_to_string", "fn_strval",
			"joss_print_f64", "joss_print_bool", "joss_print_i64", "joss_print_string",
			"fn_Console_error", "joss_str_concat_i64", "joss_f64_to_string",
			"joss_i64_to_str", "fn_joss_i64_to_str", "joss_bool_to_str") {
			if err := ir.EmitWordFormat(prog, referenced, registerLabel, emitFn); err != nil {
				return nil, nil, err
			}
			if referenced("__joss_panic_report", "__joss_panic_text") && !emittedNames["__joss_trace_push"] {
				if err := ir.EmitTracePush(prog, emitFn); err != nil {
					return nil, nil, err
				}
				if err := ir.EmitPanicReport(prog, emitFn); err != nil {
					return nil, nil, err
				}
			}
			if referenced("__joss_console_string_payload") {
				if err := ir.EmitConsolePayload(prog, emitFn); err != nil {
					return nil, nil, err
				}
			}
		}
		if err := ir.EmitSocketRuntime(prog, target.OS, target.Arch, referenced("async"), referenced, registerLabel, emitFn); err != nil {
			return nil, nil, err
		}
		if len(managedFuncs) == before && len(refs) == refCount {
			break
		}
	}
	for builtin, owner := range wireBuiltinOwnerAliases {
		if canonical, ok := aliasToCanonical["fn_"+owner]; ok {
			aliasToCanonical[builtin] = canonical
		}
	}
	return managedFuncs, aliasToCanonical, nil
}

var posixStreamOwners = map[string]string{
	"joss_stream_read":   "__joss_file_posix_read",
	"joss_stream_write":  "__joss_file_posix_write",
	"joss_stream_seek":   "__joss_file_posix_seek",
	"joss_stream_extent": "__joss_file_posix_seek",
	"joss_stream_sync":   "__joss_file_posix_sync",
	"joss_stream_close":  "__joss_file_posix_close",
}

var windowsTaskStreamOwners = map[string]string{
	"joss_stream_read":                  "__joss_file_win_receive",
	"joss_stream_write":                 "__joss_file_win_send",
	"joss_stream_submit_read":           "__joss_file_win_read",
	"joss_stream_submit_write":          "__joss_file_win_write",
	"joss_stream_register":              "__joss_file_win_register",
	"joss_future_cancel_release":        "__joss_file_win_cancel",
	"__joss_stream_overlapped_wait":     "__joss_file_win_result",
	"joss_stream_overlapped_available":  "__joss_file_win_available",
	"joss_stream_has_overlapped_cursor": "__joss_file_win_cursor",
}

var windowsStreamOwners = map[string]string{
	"joss_stream_read":   "__joss_file_win_read_sync",
	"joss_stream_write":  "__joss_file_win_write_sync",
	"joss_stream_seek":   "__joss_file_win_seek",
	"joss_stream_extent": "__joss_file_win_size",
	"joss_stream_sync":   "__joss_file_win_sync",
	"joss_stream_close":  "__joss_file_win_close",
}

var wireBuiltinOwnerAliases = map[string]string{
	"base64_decode":       "__joss_base64url_decode_str",
	"unlink":              "__joss_unlink",
	"file_put_contents":   "__joss_file_put_contents",
	"strtotime":           "__joss_strtotime",
	"md5":                 "__joss_md5",
	"json_decode":         "__joss_host_JSON_decode",
	"json_encode":         "__joss_host_JSON_encode",
	"cerr":                "Console_error",
	"joss_dev_view_chunk": "__joss_dev_view_chunk",
}

func lowerOneWireInst(prog *ir.Program, fn *ir.Function, rawInst ir.Instruction, catchLabel string, trackExc bool, aliasToCanonical map[string]string) ([]wireInstItem, error) {
	if fn != nil {
		rawInst = ir.CheckedIntegerInstruction(fn, rawInst)
	}
	var expanded []ir.Instruction
	switch concrete := rawInst.(type) {
	case *ir.ThrowInst:
		return []wireInstItem{{op: "throw", callee: catchLabel, extra: strconv.Itoa(concrete.SourceLine), args: []ir.Value{concrete.Val}}}, nil
	case *ir.CastInst, *ir.BoxValueInst, *ir.UnboxValueInst:
		if lowered, err := selectWordInstruction(rawInst); err == nil && lowered != nil {
			expanded = append(expanded, lowered)
		} else {
			expanded = append(expanded, rawInst)
		}
	case *ir.NewObjectInst:
		expanded = append(expanded, selectObjectAllocation(prog, concrete))
	case *ir.NewArrayInst, *ir.NewMapInst, *ir.ArrayGetInst, *ir.ArraySetInst, *ir.MapGetInst, *ir.MapSetInst, *ir.MapDeleteInst:
		if err := emitCollectionCalls(rawInst, func(c ir.Instruction) error {
			expanded = append(expanded, c)
			return nil
		}); err != nil {
			return nil, err
		}
	default:
		expanded = append(expanded, rawInst)
	}

	out := make([]wireInstItem, 0, len(expanded)+1)
	for _, inst := range expanded {
		item := wireInstItem{
			op:   string(inst.Opcode()),
			args: inst.Operands(),
		}
		if res := inst.Result(); res != nil {
			item.dest = res.String()
			item.destType = res.Type().String()
		}
		mayThrow := false
		switch concrete := inst.(type) {
		case *ir.CallInst:
			item.op = "call"
			item.callee = concrete.Callee
			// Synthesized calls may carry a machine label. The selector
			// prefixes IR names itself. Preserve exact declarations first.
			if prog.Functions[concrete.Callee] == nil {
				if canonical, ok := aliasToCanonical[concrete.Callee]; ok {
					item.callee = canonical
				} else if name, prefixed := strings.CutPrefix(concrete.Callee, "fn_"); prefixed && prog.Functions[name] != nil {
					item.callee = name
				}
			}
			mayThrow = true
		case *ir.CallBuiltinInst:
			if concrete.BuiltinID == "intval" && len(concrete.Args) == 1 && concrete.Args[0].Type().Kind == ir.TypeKindF64 {
				item.op = "f64_to_i64"
			} else if concrete.BuiltinID == "intval" && len(concrete.Args) == 1 && (concrete.Args[0].Type().IsInteger() || concrete.Args[0].Type().Kind == ir.TypeKindBool) {
				item.op = "move"
			} else if (concrete.BuiltinID == "floatval" || concrete.BuiltinID == "doubleval") && len(concrete.Args) == 1 && concrete.Args[0].Type().Kind != ir.TypeKindString {
				if concrete.Args[0].Type().Kind == ir.TypeKindF64 {
					item.op = "move"
				} else {
					item.op = "i64_to_f64"
				}
			} else if canonical, ok := aliasToCanonical[concrete.BuiltinID]; ok {
				item.op = "call"
				item.callee = canonical
				mayThrow = true
			} else if canonical, ok := aliasToCanonical["fn_"+concrete.BuiltinID]; ok {
				item.op = "call"
				item.callee = canonical
				mayThrow = true
			} else if concrete.BuiltinID == "strlen" {
				if canonical, ok := aliasToCanonical["__joss_rt_strlen"]; ok {
					item.op = "call"
					item.callee = canonical
					mayThrow = true
				} else {
					item.op = "call_builtin"
					item.callee = concrete.BuiltinID
				}
			} else if prog.Functions[concrete.BuiltinID] != nil {
				item.op = "call"
				item.callee = concrete.BuiltinID
				mayThrow = true
			} else if trimmed := strings.TrimPrefix(concrete.BuiltinID, "fn_"); trimmed != concrete.BuiltinID && prog.Functions[trimmed] != nil {
				item.op = "call"
				item.callee = trimmed
				mayThrow = true
			} else if owner, ok := wireBuiltinOwnerAliases[concrete.BuiltinID]; ok && prog.Functions[owner] != nil {
				item.op = "call"
				item.callee = owner
				mayThrow = true
			} else if (concrete.BuiltinID == "floatval" || concrete.BuiltinID == "doubleval") && len(concrete.Args) == 1 && concrete.Args[0].Type().Kind == ir.TypeKindString && prog.Functions["__joss_parse_float"] != nil {
				item.op = "call"
				item.callee = "__joss_parse_float"
				mayThrow = true
			} else {
				item.op = "call_builtin"
				item.callee = concrete.BuiltinID
				switch concrete.BuiltinID {
				case "async", "await", "cancel", "check_cancellation":
					mayThrow = true
				}
			}
		case *ir.CallRuntimeInst:
			if concrete.Func == "joss_raw_map" || concrete.Func == "joss_raw_unmap" {
				if len(concrete.Args) != 1 && concrete.Func == "joss_raw_map" || len(concrete.Args) != 2 && concrete.Func == "joss_raw_unmap" {
					return nil, fmt.Errorf("JOSS-WIRE-005: invalid page mapping ABI for %s", concrete.Func)
				}
				item.op, item.callee = "extern_call", concrete.Func
			} else if canonical, ok := aliasToCanonical[concrete.Func]; ok {
				item.op = "call"
				item.callee = canonical
				mayThrow = true
			} else if canonical, ok := aliasToCanonical["fn_"+concrete.Func]; ok {
				item.op = "call"
				item.callee = canonical
				mayThrow = true
			} else if canonical, ok := aliasToCanonical["joss_"+concrete.Func]; ok {
				item.op = "call"
				item.callee = canonical
				mayThrow = true
			} else if prog.Functions[concrete.Func] != nil {
				item.op = "call"
				item.callee = concrete.Func
				mayThrow = true
			} else if (concrete.Func == "fn___joss_future_checked" || concrete.Func == "fn___joss_future_detach" || concrete.Func == "fn___joss_future_report_detached" || concrete.Func == "fn___joss_future_report_aborted") && prog.Functions[strings.TrimPrefix(concrete.Func, "fn_")] != nil {
				item.op, item.callee, mayThrow = "call", strings.TrimPrefix(concrete.Func, "fn_"), true
			} else if owner, ok := wireBuiltinOwnerAliases[concrete.Func]; ok && prog.Functions[owner] != nil {
				item.op = "call"
				item.callee = owner
				mayThrow = true
			} else if concrete.Func == "joss_dev_view_chunk" {
				return nil, fmt.Errorf("JOSS-WIRE-005: missing __joss_dev_view_chunk owner in %s", fn.Name)
			} else {
				item.op = "call_runtime"
				item.callee = concrete.Func
				if concrete.Func != "print_string" && concrete.Func != "print_i64" && concrete.Func != "print_bool" {
					mayThrow = true
				}
			}
		case *ir.CallIndirectInst:
			item.op = "call_indirect"
			mayThrow = true
		case *ir.CallHostServiceInst:
			item.op = "call"
			item.callee = jossHostServiceFunctionName(prog, concrete.ClassName, concrete.MethodName)
			if owner, ok := aliasToCanonical["fn_"+item.callee]; ok {
				item.callee = owner
			}
			item.args = hostServiceArguments(concrete)
			mayThrow = true
		case *ir.CallPrimitiveMethodInst:
			item.op = "call_primitive"
			item.callee = concrete.MethodName
			if concrete.Recv != nil {
				item.extra = concrete.Recv.Type().String()
			}
		case *ir.GlobalLoadInst:
			item.callee = concrete.GlobalName
		case *ir.GlobalStoreInst:
			item.callee = concrete.GlobalName
		case *ir.ExternCallInst:
			if concrete.LibraryPath == "c" && fn.SourceFile == "<std/sys/channel_events.posix.joss>" && prog.Functions["__joss_pipe_create"] == nil && (concrete.Symbol == "poll" || concrete.Symbol == "write") {
				name := "__joss_pipe_wait"
				if concrete.Symbol == "write" {
					name = "__joss_pipe_write"
				}
				if f := prog.Functions[name]; f == nil || f.SourceFile != "<std/sys/channel_pipe.darwin.joss>" || len(f.Params) != len(item.args) {
					return nil, fmt.Errorf("JOSS-WIRE-005: invalid Darwin pipe ABI for %s", concrete.Symbol)
				}
				item.op, item.callee, mayThrow = "call", name, true
				break
			}
			if concrete.LibraryPath == "c" && fn.SourceFile == "<std/sys/channel_events.posix.joss>" && prog.Functions["__joss_pipe_create"] != nil && fn.Name != "__joss_worker_timeout" {
				owner := map[string]string{"pipe": "__joss_pipe_create", "poll": "__joss_pipe_wait", "write": "__joss_pipe_write", "close": "__joss_pipe_close"}[concrete.Symbol]
				if f := prog.Functions[owner]; f == nil || f.SourceFile != "<std/sys/channel_pipe.linux.joss>" || len(f.Params) != len(item.args) {
					return nil, fmt.Errorf("JOSS-WIRE-005: invalid channel pipe ABI for %s", concrete.Symbol)
				}
				item.op, item.callee, mayThrow = "call", owner, true
				break
			}
			if concrete.LibraryPath == "" {
				if concrete.Symbol == "joss_future_stderr_write" {
					item.op, item.callee, item.extra = "extern_call", "__joss_os_write", ""
					break
				}
				if concrete.Symbol == "joss_future_strlen" {
					if canonical, ok := aliasToCanonical["__joss_rt_strlen"]; ok {
						item.op, item.callee, mayThrow = "call", canonical, true
						break
					}
					return nil, fmt.Errorf("JOSS-WIRE-005: missing __joss_rt_strlen owner in %s", fn.Name)
				}
				if concrete.Symbol == "__joss_win_wait_process" {
					owner := "__joss_process_wait_one"
					if prog.Functions["__joss_process_wait_task"] != nil {
						owner = "__joss_process_wait_task"
					}
					if fn.SourceFile != "<std/sys/environment.windows.joss>" || len(concrete.Args) != 2 || prog.Functions[owner] == nil || prog.Functions[owner].SourceFile != "<std/sys/process_events.windows.joss>" {
						return nil, fmt.Errorf("JOSS-WIRE-005: invalid Windows process wait owner or ABI in %s", fn.Name)
					}
					item.op, item.callee, mayThrow = "call", owner, true
					break
				}
				if fn.SourceFile == "<std/sys/process_events.windows.joss>" {
					owner := "__" + concrete.Symbol
					if f := prog.Functions[owner]; f != nil && f.SourceFile == "<std/sys/process_events.windows.joss>" && len(f.Params) == len(concrete.Args) {
						item.op, item.callee, mayThrow = "call", owner, true
						break
					}
				}
				if concrete.Symbol == "__joss_ssl_invoke" && (fn.SourceFile != "<std/net/tls_library.joss>" || len(concrete.Args) != 5) {
					return nil, fmt.Errorf("JOSS-WIRE-005: invalid OpenSSL call owner or ABI in %s", fn.Name)
				}
				if concrete.Symbol == "__joss_sqlite_invoke" && (fn.SourceFile != "<std/sys/sqlite.linux.joss>" || len(concrete.Args) != 6) {
					return nil, fmt.Errorf("JOSS-WIRE-005: invalid SQLite call owner or ABI in %s", fn.Name)
				}
				if concrete.Symbol == "__joss_crypto_invoke" && (fn.SourceFile != "<std/auth/rsa_native.posix.joss>" || len(concrete.Args) != 6) {
					return nil, fmt.Errorf("JOSS-WIRE-005: invalid EVP call owner or ABI in %s", fn.Name)
				}
				if concrete.Symbol == "joss_timer_wait" && fn.SourceFile == "<std/date/timer.joss>" && prog.Functions["__joss_worker_delay"] != nil {
					item.op, item.callee, mayThrow = "call", "__joss_worker_delay", true
					break
				}
				if concrete.Symbol == "joss_timer_wait" && prog.Functions["__joss_posix_timer_wait"] != nil && prog.Functions["__joss_posix_timer_wait"].SourceFile == "<std/sys/timer.posix.joss>" {
					item.op, item.callee, mayThrow = "call", "__joss_posix_timer_wait", true
					break
				}
				if owner := posixStreamOwners[concrete.Symbol]; owner != "" && prog.Functions[owner] != nil && prog.Functions[owner] != fn && prog.Functions[owner].SourceFile == "<std/sys/file_open.posix.joss>" {
					item.op, item.callee, mayThrow = "call", owner, true
					break
				}
				if owner := windowsTaskStreamOwners[concrete.Symbol]; owner != "" && prog.Functions[owner] != nil && prog.Functions[owner].SourceFile == "<std/sys/file_overlapped.windows.joss>" {
					item.op, item.callee, mayThrow = "call", owner, true
					break
				}
				if owner := windowsStreamOwners[concrete.Symbol]; owner != "" && prog.Functions[owner] != nil && prog.Functions[owner].SourceFile == "<std/sys/file_overlapped.windows.joss>" {
					item.op, item.callee, mayThrow = "call", owner, true
					break
				}
				if strings.HasPrefix(concrete.Symbol, "joss_channel_event_") {
					owner := "__" + concrete.Symbol
					if prog.Functions[owner] != nil {
						item.op, item.callee, mayThrow = "call", owner, true
						break
					}
				}
				if canonical, ok := aliasToCanonical[concrete.Symbol]; ok {
					item.op = "call"
					item.callee = canonical
					mayThrow = true
					break
				}
				if unavailable := prog.Functions["__joss_file_unavailable"]; unavailable != nil && unavailable.SourceFile == "<std/sys/io_unavailable.joss>" {
					switch concrete.Symbol {
					case "joss_file_ring_load32", "joss_file_ring_store32":
						if prog.Functions["__joss_file_ring_setup"] != nil {
							break
						}
						fallthrough
					case "joss_file_ring_setup", "joss_file_ring_enter", "joss_file_ring_event", "joss_file_ring_register", "joss_file_ring_poll", "joss_darwin_file_aio_append", "joss_darwin_file_aio_transfer":
						// The inactive owner always throws. The operands were already
						// evaluated in IR and it does not consume their raw addresses.
						item.op, item.callee, item.args, mayThrow = "call", unavailable.Name, nil, true
					}
					if item.callee == unavailable.Name {
						break
					}
				}
				if canonical, ok := aliasToCanonical["fn_"+concrete.Symbol]; ok {
					item.op = "call"
					item.callee = canonical
					mayThrow = true
					break
				}
				if trimmed := strings.TrimPrefix(concrete.Symbol, "fn_"); trimmed != concrete.Symbol {
					if canonical, ok := aliasToCanonical[trimmed]; ok {
						item.op = "call"
						item.callee = canonical
						mayThrow = true
						break
					}
					if prog.Functions[trimmed] != nil {
						item.op = "call"
						item.callee = trimmed
						mayThrow = true
						break
					}
				}
			}
			item.callee = concrete.Symbol
			item.extra = concrete.LibraryPath
		case *ir.NewObjectInst:
			item.callee = concrete.ClassName
		case *ir.LoadFieldInst:
			if fixedOffset, call := selectField(prog, concrete.Obj, concrete.FieldName, concrete.Dest, nil); call != nil {
				return lowerOneWireInst(prog, fn, call, catchLabel, trackExc, aliasToCanonical)
			} else {
				item.extra = strconv.Itoa(int(fixedOffset))
			}
		case *ir.StoreFieldInst:
			if fixedOffset, call := selectField(prog, concrete.Obj, concrete.FieldName, nil, concrete.Val); call != nil {
				return lowerOneWireInst(prog, fn, call, catchLabel, trackExc, aliasToCanonical)
			} else {
				item.extra = strconv.Itoa(int(fixedOffset))
			}
		case *ir.BinaryInst:
			if concrete.Left.Type().Kind == ir.TypeKindF64 || concrete.Right.Type().Kind == ir.TypeKindF64 {
				switch concrete.Op {
				case ir.OpAdd:
					item.op = "fadd"
				case ir.OpSub:
					item.op = "fsub"
				case ir.OpMul:
					item.op = "fmul"
				case ir.OpDiv:
					item.op = "fdiv"
				}
			}
		case *ir.UnaryInst:
			if concrete.Op == ir.OpNeg && concrete.Val.Type().Kind == ir.TypeKindF64 {
				item.op = "fneg"
			}
		case *ir.CompareInst:
			if wireStringComparison(concrete) {
				if canonical, ok := aliasToCanonical["__joss_rt_strcmp"]; ok {
					out = append(out, wireInstItem{
						op:       "call",
						dest:     item.dest,
						destType: "i64",
						callee:   canonical,
						args:     []ir.Value{concrete.Left, concrete.Right},
					})
					if trackExc {
						out = append(out, wireInstItem{op: "check_exc", callee: catchLabel})
					}
					item.args = []ir.Value{concrete.Dest, ir.NewConstInt(0, ir.TypeI64)}
					out = append(out, item)
					continue
				}
			} else if concrete.Left.Type().Kind == ir.TypeKindF64 || concrete.Right.Type().Kind == ir.TypeKindF64 {
				item.op = "f" + string(concrete.Op)
			}
		case *ir.CastInst:
			if concrete.Val.Type().IsInteger() && concrete.TargetType.Kind == ir.TypeKindF64 {
				item.op = "i64_to_f64"
			} else if concrete.Val.Type().Kind == ir.TypeKindF64 && concrete.TargetType.IsInteger() {
				item.op = "f64_to_i64"
			}
			item.extra = concrete.TargetType.String()
		}
		out = append(out, item)
		if trackExc && mayThrow {
			out = append(out, wireInstItem{op: "check_exc", callee: catchLabel})
		}
	}
	return out, nil
}

func flattenBlocksForWire(prog *ir.Program, fn *ir.Function, blocks []*ir.BasicBlock, catchLabel string, fallthroughLabel string, trackExc bool, aliasToCanonical map[string]string) ([]wireFlatBlock, error) {
	var out []wireFlatBlock
	for _, blk := range blocks {
		curLabel := blk.Label
		var curInsts []wireInstItem
		for _, rawInst := range blk.Instructions {
			if tc, ok := rawInst.(*ir.TryCatchInst); ok {
				catchLbl := fmt.Sprintf("__try_%d_catch", tc.ID)
				endLbl := fmt.Sprintf("__try_%d_end", tc.ID)
				tryEntry := endLbl
				if len(tc.TryBlocks) > 0 {
					tryEntry = tc.TryBlocks[0].Label
				}
				catchEntry := endLbl
				if len(tc.CatchBlocks) > 0 {
					catchEntry = tc.CatchBlocks[0].Label
				}
				out = append(out, wireFlatBlock{label: curLabel, insts: curInsts, forceJump: tryEntry})
				curInsts = nil

				tryFlat, err := flattenBlocksForWire(prog, fn, tc.TryBlocks, catchLbl, endLbl, trackExc, aliasToCanonical)
				if err != nil {
					return nil, err
				}
				out = append(out, tryFlat...)

				var catchArgs []ir.Value
				if tc.CatchVarPtr != nil {
					catchArgs = []ir.Value{tc.CatchVarPtr}
				}
				out = append(out, wireFlatBlock{
					label:     catchLbl,
					insts:     []wireInstItem{{op: "catch_load", args: catchArgs}},
					forceJump: catchEntry,
				})

				catchFlat, err := flattenBlocksForWire(prog, fn, tc.CatchBlocks, catchLabel, endLbl, trackExc, aliasToCanonical)
				if err != nil {
					return nil, err
				}
				out = append(out, catchFlat...)

				curLabel = endLbl
				continue
			}
			items, err := lowerOneWireInst(prog, fn, rawInst, catchLabel, trackExc, aliasToCanonical)
			if err != nil {
				return nil, err
			}
			curInsts = append(curInsts, items...)
		}
		fb := wireFlatBlock{label: curLabel, insts: curInsts, term: blk.Terminator}
		if fb.term == nil && fallthroughLabel != "" {
			fb.forceJump = fallthroughLabel
		}
		out = append(out, fb)
	}
	return out, nil
}

type wireByteReader struct {
	data []byte
	pos  int
}

func (r *wireByteReader) readBytes(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.data) {
		return nil, fmt.Errorf("JOSS-WIRE-007: respuesta JBC1 truncada en offset %d", r.pos)
	}
	out := r.data[r.pos : r.pos+n]
	r.pos += n
	return out, nil
}

func (r *wireByteReader) u8() (byte, error) {
	b, err := r.readBytes(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (r *wireByteReader) u32() (uint32, error) {
	b, err := r.readBytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (r *wireByteReader) i64() (int64, error) {
	b, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b)), nil
}

func (r *wireByteReader) str() (string, error) {
	n, err := r.u32()
	if err != nil {
		return "", err
	}
	b, err := r.readBytes(int(n))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DecodeJossBackendResponse parses a versioned JBC1 payload emitted by Joss NativeBackendDriver.
func DecodeJossBackendResponse(raw []byte) (*JossBackendImageResult, error) {
	r := &wireByteReader{data: raw}
	magic, err := r.readBytes(4)
	if err != nil {
		return nil, err
	}
	if string(magic) != jossWireRespMagic {
		return nil, fmt.Errorf("JOSS-WIRE-008: firma JBC1 inválida %q", string(magic))
	}
	ver, err := r.u32()
	if err != nil {
		return nil, err
	}
	if ver != jossWireVersion && ver != 2 {
		return nil, fmt.Errorf("JOSS-WIRE-008: versión JBC1 no soportada %d", ver)
	}
	status, err := r.u8()
	if err != nil {
		return nil, err
	}
	switch status {
	case 0:
		// NativeBackendDriver.encodeSuccessResponse
	case 1:
		msg, err := r.responseString()
		if err != nil {
			return nil, err
		}
		if err := r.endResponse(); err != nil {
			return nil, err
		}
		if msg == "" {
			return nil, fmt.Errorf("JOSS-WIRE-008: respuesta JBC1 de error sin mensaje")
		}
		return nil, fmt.Errorf("%s", msg)
	default:
		return nil, fmt.Errorf("JOSS-WIRE-008: estado JBC1 inválido %d", status)
	}

	res := &JossBackendImageResult{}
	if res.Format, err = r.responseString(); err != nil {
		return nil, err
	}
	switch res.Format {
	case "jit", "elf", "pe", "macho":
	default:
		return nil, fmt.Errorf("JOSS-WIRE-008: formato JBC1 inválido %.32q", res.Format)
	}
	if res.TextRVA, err = r.u32(); err != nil {
		return nil, err
	}
	if res.RODataRVA, err = r.u32(); err != nil {
		return nil, err
	}
	if res.DataRVA, err = r.u32(); err != nil {
		return nil, err
	}
	if res.DataSize, err = r.u32(); err != nil {
		return nil, err
	}
	if res.PageAlign, err = r.u32(); err != nil {
		return nil, err
	}

	tb, err := r.responseBytes()
	if err != nil {
		return nil, err
	}
	rb, err := r.responseBytes()
	if err != nil {
		return nil, err
	}

	// Each remaining table and the executable have a four-byte length prefix.
	if res.DataOffsets, err = r.responseOffsets("data", 4*4); err != nil {
		return nil, err
	}
	if res.RODataOffsets, err = r.responseOffsets("rodata", 3*4); err != nil {
		return nil, err
	}

	numRelocs, err := r.responseCount("relocs", 4+4+4+8, 2*4)
	if err != nil {
		return nil, err
	}
	res.Relocs = make([]JossBackendReloc, numRelocs)
	for i := uint32(0); i < numRelocs; i++ {
		off, err := r.u32()
		if err != nil {
			return nil, err
		}
		kind, err := r.u32()
		if err != nil {
			return nil, err
		}
		target, err := r.responseString()
		if err != nil {
			return nil, err
		}
		addend, err := r.i64()
		if err != nil {
			return nil, err
		}
		res.Relocs[i] = JossBackendReloc{Offset: off, Kind: kind, Target: target, Addend: addend}
	}

	numImports, err := r.responseCount("imports", 4+4+4, 4)
	if err != nil {
		return nil, err
	}
	res.Imports = make([]JossBackendImport, numImports)
	type importKey struct{ library, symbol string }
	seen := make(map[importKey]bool)
	for i := uint32(0); i < numImports; i++ {
		lib, err := r.responseString()
		if err != nil {
			return nil, err
		}
		sym, err := r.responseString()
		if err != nil {
			return nil, err
		}
		slot, err := r.u32()
		if err != nil {
			return nil, err
		}
		key := importKey{lib, sym}
		if seen[key] {
			return nil, fmt.Errorf("JOSS-WIRE-008: importación JBC1 duplicada en índice %d", i)
		}
		seen[key] = true
		res.Imports[i] = JossBackendImport{Library: lib, Symbol: sym, DataSlotOffset: slot}
	}

	eb, err := r.responseBytes()
	if err != nil {
		return nil, err
	}
	if ver == 2 {
		if res.Format == "jit" {
			return nil, fmt.Errorf("JOSS-WIRE-008: JBC1 v2 requiere una imagen AOT")
		}
		if res.TextSymbols, err = r.responseOffsets("text", 0); err != nil {
			return nil, err
		}
		for name, off := range res.TextSymbols {
			if uint64(off) > uint64(len(tb)) || name == "" || strings.ContainsAny(name, "\r\n\x00") {
				return nil, fmt.Errorf("JOSS-WIRE-008: símbolo de texto inválido")
			}
		}
	}
	if err := r.endResponse(); err != nil {
		return nil, err
	}
	res.Text = append([]byte(nil), tb...)
	res.ROData = append([]byte(nil), rb...)
	res.ExecutableBytes = append([]byte(nil), eb...)
	return res, nil
}

func (r *wireByteReader) responseBytes() ([]byte, error) {
	n, err := r.u32()
	if err != nil {
		return nil, err
	}
	// Check before converting to int or adding to the cursor, even on 32-bit hosts.
	if uint64(n) > uint64(len(r.data)-r.pos) {
		return nil, fmt.Errorf("JOSS-WIRE-007: respuesta JBC1 truncada en offset %d (longitud %d)", r.pos, n)
	}
	return r.readBytes(int(n))
}

func (r *wireByteReader) responseString() (string, error) {
	b, err := r.responseBytes()
	return string(b), err
}

func (r *wireByteReader) responseCount(table string, minEntry, tail uint64) (uint32, error) {
	n, err := r.u32()
	if err != nil {
		return 0, err
	}
	// Include every fixed field and string prefix before allocating from a wire count.
	if uint64(n)*minEntry+tail > uint64(len(r.data)-r.pos) {
		return 0, fmt.Errorf("JOSS-WIRE-007: respuesta JBC1 truncada en offset %d (conteo de %s: %d)", r.pos-4, table, n)
	}
	return n, nil
}

func (r *wireByteReader) responseOffsets(table string, tail uint64) (map[string]uint32, error) {
	n, err := r.responseCount(table, 4+4, tail)
	if err != nil {
		return nil, err
	}
	offsets := make(map[string]uint32)
	for i := uint32(0); i < n; i++ {
		name, err := r.responseString()
		if err != nil {
			return nil, err
		}
		offset, err := r.u32()
		if err != nil {
			return nil, err
		}
		if _, exists := offsets[name]; exists {
			return nil, fmt.Errorf("JOSS-WIRE-008: clave JBC1 duplicada en %s, índice %d", table, i)
		}
		offsets[name] = offset
	}
	return offsets, nil
}

func (r *wireByteReader) endResponse() error {
	if remaining := len(r.data) - r.pos; remaining != 0 {
		return fmt.Errorf("JOSS-WIRE-008: %d bytes sobrantes en respuesta JBC1 en offset %d", remaining, r.pos)
	}
	return nil
}
