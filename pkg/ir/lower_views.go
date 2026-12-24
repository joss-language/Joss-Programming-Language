package ir

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/pkg/viewtemplate"
)

type compiledViewEntry struct {
	dotName   string
	slashName string
	fnName    string
}

// lowerProjectViewsAndRoutes scans app/views (if present in the working directory)
// and routes.joss / api.joss in l.prep.Units to synthesize:
//  1. __joss_http_dispatch(method, path, request, session, cookie): dispatches
//     HTTP requests to compiled native Controller_method functions with their request context.
//  2. __joss_view_<idx>(__data): compiled native IR functions for each reachable .joss.html template
//  3. view(viewName, dataMap): dispatches viewName to the compiled view IR function
func (l *Lowerer) programNeedsEmbeddedAssets() bool {
	if l.reachGraph == nil {
		return true
	}
	if l.reachGraph.HasCapability(analyzer.CapServer) ||
		l.reachGraph.HasCapability(analyzer.CapHTTP) ||
		l.reachGraph.HasCapability(analyzer.CapDatabase) ||
		l.reachGraph.HasCapability(analyzer.CapFilesystem) ||
		l.reachGraph.HasCapability(analyzer.CapOCI) {
		return true
	}
	if l.prog == nil {
		return false
	}
	var scan func(blocks []*BasicBlock) bool
	scan = func(blocks []*BasicBlock) bool {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *CallInst:
					if i.Callee == "__joss_get_embedded_asset" || i.Callee == "env" || i.Callee == "config" || i.Callee == "file_get_contents" || i.Callee == "file_exists" || i.Callee == "is_file" || i.Callee == "is_dir" {
						return true
					}
				case *CallBuiltinInst:
					if i.BuiltinID == "__joss_get_embedded_asset" || i.BuiltinID == "env" || i.BuiltinID == "config" || i.BuiltinID == "file_get_contents" || i.BuiltinID == "file_exists" || i.BuiltinID == "is_file" || i.BuiltinID == "is_dir" || i.BuiltinID == "__joss_file_get_bytes" {
						return true
					}
				case *CallRuntimeInst:
					if i.Func == "env" || i.Func == "joss_env" || i.Func == "joss_config" || strings.HasPrefix(i.Func, "joss_file_") || i.Func == "joss_is_file" || i.Func == "joss_is_dir" {
						return true
					}
				case *TryCatchInst:
					if scan(i.TryBlocks) || scan(i.CatchBlocks) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, fn := range l.prog.Functions {
		if scan(fn.Blocks) {
			return true
		}
	}
	return false
}

func (l *Lowerer) lowerProjectViewsAndRoutes() error {
	if l.programNeedsEmbeddedAssets() {
		if err := l.synthesizeEmbeddedAssetsFunction(); err != nil {
			return err
		}
	}
	if l.reachGraph != nil && !l.reachGraph.HasCapability(analyzer.CapServer) && !l.reachGraph.HasCapability(analyzer.CapHTTP) {
		return l.synthesizePluginDispatchFunction()
	}
	if err := l.synthesizeHTTPDispatchFunction(); err != nil {
		return err
	}
	if err := l.synthesizePluginDispatchFunction(); err != nil {
		return err
	}
	views, err := l.compileProjectViewsToIR("app/views")
	if err != nil {
		return err
	}
	if err := l.synthesizeViewDispatcherFunction(views); err != nil {
		return err
	}
	return nil
}

// collectReachableViewNames inspects all functions reachable from `main` and `__joss_http_dispatch`
// in l.prog.Functions and extracts the string literal arguments passed to `view(...)` or `View::render(...)`.
// If any reachable call to `view` passes a non-literal dynamic name, it returns (nil, true) so all views are kept.
func (l *Lowerer) collectReachableViewNames() (map[string]bool, bool) {
	if l.prog == nil || len(l.prog.Functions) == 0 {
		return nil, true
	}

	reachableFns := make(map[string]bool)
	var worklist []string
	if l.prog.Functions["main"] != nil {
		reachableFns["main"] = true
		worklist = append(worklist, "main")
	}
	if l.prog.Functions["__joss_http_dispatch"] != nil {
		reachableFns["__joss_http_dispatch"] = true
		worklist = append(worklist, "__joss_http_dispatch")
	}
	if len(worklist) == 0 {
		for fnName := range l.prog.Functions {
			reachableFns[fnName] = true
			worklist = append(worklist, fnName)
		}
	}

	usedViews := make(map[string]bool)
	hasDynamicViewCall := false

	recordViewArg := func(args []Value) {
		if len(args) == 0 {
			return
		}
		if cStr, ok := args[0].(*ConstString); ok && cStr.Val != "" {
			norm := strings.ReplaceAll(strings.TrimSpace(cStr.Val), ".", "/")
			usedViews[norm] = true
			usedViews[strings.TrimSpace(cStr.Val)] = true
		} else {
			hasDynamicViewCall = true
		}
	}

	var scanBlocks func(blocks []*BasicBlock)
	scanBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *CallInst:
					if i.Callee == "view" || i.Callee == "View_render" {
						recordViewArg(i.Args)
					} else if l.prog.Functions[i.Callee] != nil && !reachableFns[i.Callee] {
						reachableFns[i.Callee] = true
						worklist = append(worklist, i.Callee)
					}
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok && l.prog.Functions[fp.FnName] != nil && !reachableFns[fp.FnName] {
							reachableFns[fp.FnName] = true
							worklist = append(worklist, fp.FnName)
						}
					}
				case *CallBuiltinInst:
					if i.BuiltinID == "view" {
						recordViewArg(i.Args)
					}
				case *CallRuntimeInst:
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok && l.prog.Functions[fp.FnName] != nil && !reachableFns[fp.FnName] {
							reachableFns[fp.FnName] = true
							worklist = append(worklist, fp.FnName)
						}
					}
				case *CallHostServiceInst:
					if i.ClassName == "View" && i.MethodName == "render" {
						recordViewArg(i.Args)
					}
				case *TryCatchInst:
					scanBlocks(i.TryBlocks)
					scanBlocks(i.CatchBlocks)
				}
			}
		}
	}

	for len(worklist) > 0 {
		fnName := worklist[0]
		worklist = worklist[1:]
		if fn := l.prog.Functions[fnName]; fn != nil {
			scanBlocks(fn.Blocks)
		}
	}

	return usedViews, hasDynamicViewCall
}

// compactStaticViewHTML collapses runs of indentation whitespace between HTML tags
// and strips HTML comments (outside <pre>, <code>, <textarea>, <script>, <style>)
// to minimize .rdata size in standalone native binaries without altering rendered layout.
func compactStaticViewHTML(htmlStr string) string {
	var out strings.Builder
	out.Grow(len(htmlStr))
	n := len(htmlStr)
	inProtected := 0
	i := 0

	hasCiPrefix := func(s, prefix string) bool {
		return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
	}

	for i < n {
		// Preserve Joss template interpolation blocks {{ ... }} and {!! ... !!} verbatim
		if strings.HasPrefix(htmlStr[i:], "{{") {
			if end := strings.Index(htmlStr[i+2:], "}}"); end != -1 {
				out.WriteString(htmlStr[i : i+2+end+2])
				i += 2 + end + 2
				continue
			}
		}
		if strings.HasPrefix(htmlStr[i:], "{!!") {
			if end := strings.Index(htmlStr[i+3:], "!!}"); end != -1 {
				out.WriteString(htmlStr[i : i+3+end+3])
				i += 3 + end + 3
				continue
			}
		}

		// Strip standard HTML comments <!-- ... --> outside protected blocks
		if inProtected == 0 && strings.HasPrefix(htmlStr[i:], "<!--") && !strings.HasPrefix(htmlStr[i:], "<!--[if") && !strings.HasPrefix(htmlStr[i:], "<!-- JOSS_ASSETS -->") {
			if end := strings.Index(htmlStr[i+4:], "-->"); end != -1 {
				i += 4 + end + 3
				continue
			}
		}

		// Track entry/exit of whitespace-sensitive tags (<pre, <code, <textarea, <script, <style)
		if htmlStr[i] == '<' {
			rest := htmlStr[i:]
			for _, tag := range []string{"pre", "code", "textarea", "script", "style"} {
				if hasCiPrefix(rest, "<"+tag) && (len(rest) == 1+len(tag) || rest[1+len(tag)] == ' ' || rest[1+len(tag)] == '>' || rest[1+len(tag)] == '\t' || rest[1+len(tag)] == '\n' || rest[1+len(tag)] == '\r') {
					inProtected++
					break
				}
				if hasCiPrefix(rest, "</"+tag) && (len(rest) == 2+len(tag) || rest[2+len(tag)] == ' ' || rest[2+len(tag)] == '>' || rest[2+len(tag)] == '\t' || rest[2+len(tag)] == '\n' || rest[2+len(tag)] == '\r') {
					if inProtected > 0 {
						inProtected--
					}
					break
				}
			}
		}

		if inProtected == 0 && (htmlStr[i] == ' ' || htmlStr[i] == '\t' || htmlStr[i] == '\n' || htmlStr[i] == '\r') {
			j := i
			hasNewline := false
			for j < n && (htmlStr[j] == ' ' || htmlStr[j] == '\t' || htmlStr[j] == '\n' || htmlStr[j] == '\r') {
				if htmlStr[j] == '\n' || htmlStr[j] == '\r' {
					hasNewline = true
				}
				j++
			}
			if hasNewline {
				prevIsTagEnd := i > 0 && htmlStr[i-1] == '>'
				nextIsTagStart := j < n && htmlStr[j] == '<'
				if prevIsTagEnd && nextIsTagStart {
					out.WriteByte('\n')
				} else {
					out.WriteByte(' ')
				}
				i = j
				continue
			} else if j-i > 1 {
				out.WriteByte(' ')
				i = j
				continue
			}
		}

		out.WriteByte(htmlStr[i])
		i++
	}
	return out.String()
}

// compileProjectViewsToIR walks app/views, filters to reachable views, preprocesses @extends/@section/@yield/@include/@json,
// translates each template to Joss source code via compileViewHTMLToJossScript, parses it into
// a *parser.Program AST, and lowers it into a native IR function receiving $__data.
func (l *Lowerer) compileProjectViewsToIR(viewsRoot string) ([]compiledViewEntry, error) {
	info, err := os.Stat(viewsRoot)
	if err != nil || !info.IsDir() {
		return nil, nil
	}

	usedViews, hasDynamicViewCall := l.collectReachableViewNames()
	if !hasDynamicViewCall && len(usedViews) == 0 {
		return nil, nil
	}

	readViewFile := func(viewName string) (string, bool) {
		relPath, safe := viewtemplate.ResolveSafeSubpath(viewName)
		if !safe {
			return "", false
		}
		p1 := filepath.Join(viewsRoot, filepath.FromSlash(relPath)+".joss.html")
		if data, err := os.ReadFile(p1); err == nil {
			return string(data), true
		}
		p2 := filepath.Join(viewsRoot, filepath.FromSlash(relPath)+".html")
		if data, err := os.ReadFile(p2); err == nil {
			return string(data), true
		}
		return "", false
	}

	var relPaths []string
	rawViews := make(map[string]string)

	_ = filepath.Walk(viewsRoot, func(path string, fi os.FileInfo, walkErr error) error {
		if walkErr != nil || fi == nil || fi.IsDir() {
			return nil
		}
		slashPath := filepath.ToSlash(path)
		var rel string
		if strings.HasSuffix(slashPath, ".joss.html") {
			rel = strings.TrimSuffix(strings.TrimPrefix(slashPath, filepath.ToSlash(viewsRoot)+"/"), ".joss.html")
		} else if strings.HasSuffix(slashPath, ".html") {
			rel = strings.TrimSuffix(strings.TrimPrefix(slashPath, filepath.ToSlash(viewsRoot)+"/"), ".html")
		} else {
			return nil
		}
		if strings.HasPrefix(rel, "layouts/") {
			return nil
		}
		dotName := strings.ReplaceAll(rel, "/", ".")
		if !hasDynamicViewCall && !usedViews[rel] && !usedViews[dotName] {
			return nil
		}
		rawBytes, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		relPaths = append(relPaths, rel)
		rawViews[rel] = string(rawBytes)
		return nil
	})

	sort.Strings(relPaths)

	isHotReloadDev := strings.TrimSpace(os.Getenv("JOSS_HOT_RELOAD_URL")) != ""
	devChunksDir := filepath.Join("assets", ".joss_cache", "views")

	var entries []compiledViewEntry
	for idx, rel := range relPaths {
		dotName := strings.ReplaceAll(rel, "/", ".")
		viewContent := rawViews[rel]

		finalHTML, errPre := viewtemplate.PreprocessDirectives(viewContent, readViewFile, viewtemplate.PreprocessOptions{})
		if errPre != nil {
			finalHTML = viewContent
		}

		var jossScript string
		if isHotReloadDev {
			var chunks []string
			jossScript, chunks, _, _ = viewtemplate.CompileHTMLToJossWithSlots(dotName, finalHTML)
			_ = viewtemplate.WriteViewChunksFile(devChunksDir, dotName, chunks)
		} else {
			finalHTML = compactStaticViewHTML(finalHTML)
			jossScript, _ = viewtemplate.CompileHTMLToJoss(finalHTML)
		}
		lex := parser.NewLexer(jossScript)
		p := parser.NewParser(lex)
		program := p.ParseProgram()

		fnName := fmt.Sprintf("__joss_view_%d", idx)
		if err := l.lowerSingleViewAST(fnName, program, len(p.Errors()) == 0, finalHTML); err != nil {
			return nil, err
		}

		entries = append(entries, compiledViewEntry{
			dotName:   dotName,
			slashName: rel,
			fnName:    fnName,
		})
	}

	return entries, nil
}

// PruneUnreachableFunctions eliminates functions in l.prog.Functions that are not reachable
// from `main` or the server dispatch entrypoint. View and asset helpers are
// retained only when called from those roots.
func (l *Lowerer) PruneUnreachableFunctions() {
	if l.prog == nil || len(l.prog.Functions) == 0 {
		return
	}

	reachable := make(map[string]bool)
	var worklist []string

	roots := []string{"main", "__joss_http_dispatch", "__joss_plugin_dispatch", "__joss_gc_should_manage", "__joss_gc_should_collect", "__joss_gc_sweep", "__joss_gc_trace", "__joss_gc_allocate", "__joss_gc_mark_candidate", "__joss_gc_scan_range", "__joss_gc_scan_roots", "__joss_arena_create", "__joss_arena_alloc", "__joss_arena_reset", "__joss_arena_bytes_used", "__joss_arena_destroy", "__joss_owned_scope_create", "__joss_owned_scope_destroy"}
	if l.prog.Functions["__joss_http_dispatch"] != nil {
		roots = append(roots, "__joss_memory_watchdog_tick")
	}
	scheduler := analyzer.SchedulerRuntimeRoots()
	roots = append(roots, scheduler[:]...)
	// A closed runtime group can expose several independent ABI entrypoints.
	// No user-level call is required to keep the native callback targets live.
	roots = append(roots, l.runtimeRoots...)
	for _, root := range roots {
		if l.prog.Functions[root] != nil {
			reachable[root] = true
			worklist = append(worklist, root)
		}
	}
	if len(worklist) == 0 {
		return
	}
	if l.prog.Functions["__joss_init_static_globals"] != nil {
		reachable["__joss_init_static_globals"] = true
		worklist = append(worklist, "__joss_init_static_globals")
	}

	pluginFnNames := l.collectDeclaredPluginIRFunctions()
	hasPluginUsage := false

	enqueue := func(fnName string) {
		if fnName != "" && l.prog.Functions[fnName] != nil && !reachable[fnName] {
			reachable[fnName] = true
			worklist = append(worklist, fnName)
		}
	}

	var scanBlocks func(blocks []*BasicBlock)
	scanBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				if callsListener(inst) {
					enqueue(listenerEndpoint)
				}
				switch i := inst.(type) {
				case *GlobalLoadInst:
					delete(l.unusedTables, i.GlobalName)
				case *GlobalStoreInst:
					if l.unusedTables[i.GlobalName] != i {
						delete(l.unusedTables, i.GlobalName)
					}
				case *BoxValueInst:
					if i.Dest.Type().Kind == TypeKindDecimal {
						for _, fn := range decimalBoxRuntime {
							enqueue(fn)
						}
					}
				case *CallInst:
					enqueue(i.Callee)
					if strings.HasPrefix(i.Callee, "fn_") {
						enqueue(strings.TrimPrefix(i.Callee, "fn_"))
					}
					if i.Callee == "strtotime" {
						enqueue("__joss_strtotime")
					} else if i.Callee == "base64_decode" {
						enqueue("__joss_base64url_decode_str")
					} else if i.Callee == "json_decode" {
						enqueue("__joss_host_JSON_decode")
					} else if i.Callee == "file_put_contents" {
						enqueue("__joss_file_put_contents")
					} else if i.Callee == "unlink" {
						enqueue("__joss_unlink")
					} else if i.Callee == "md5" {
						enqueue("__joss_md5")
					} else if i.Callee == "whereLike" {
						enqueue("whereLike")
					} else if i.Callee == "orWhereLike" {
						enqueue("orWhereLike")
					} else if i.Callee == "orderByDesc" {
						enqueue("orderByDesc")
					} else if i.Callee == "paginate" {
						enqueue("paginate")
					}
					if isPluginDispatchCallee(i.Callee) {
						hasPluginUsage = true
					}
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok {
							enqueue(fp.FnName)
						}
					}
				case *CallBuiltinInst:
					enqueue(i.BuiltinID)
					if i.BuiltinID == "strtotime" {
						enqueue("__joss_strtotime")
					} else if i.BuiltinID == "base64_decode" {
						enqueue("__joss_base64url_decode_str")
					} else if i.BuiltinID == "json_decode" {
						enqueue("__joss_host_JSON_decode")
					} else if i.BuiltinID == "file_put_contents" {
						enqueue("__joss_file_put_contents")
					} else if i.BuiltinID == "unlink" {
						enqueue("__joss_unlink")
					} else if i.BuiltinID == "md5" {
						enqueue("__joss_md5")
					}
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok {
							enqueue(fp.FnName)
						}
					}
				case *CallRuntimeInst:
					enqueue(i.Func)
					for _, hook := range nativeCollectorHooks(i.Func) {
						enqueue(hook)
					}
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok {
							enqueue(fp.FnName)
						}
					}
				case *ExternCallInst:
					if i.LibraryPath == "" {
						for _, hook := range nativeCollectorHooks(i.Symbol) {
							enqueue(hook)
						}
					}
				case *CallHostServiceInst:
					if i.ClassName == "Plugin" && (i.MethodName == "call" || i.MethodName == "stream" || i.MethodName == "load") {
						hasPluginUsage = true
					}
					for _, mName := range []string{i.ClassName + "_" + i.MethodName, "__joss_host_" + i.ClassName + "_" + i.MethodName, "__joss_native_" + i.ClassName + "_" + i.MethodName} {
						enqueue(mName)
					}
					if i.ClassName == "View" && i.MethodName == "render" {
						enqueue("view")
					}
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok {
							enqueue(fp.FnName)
						}
					}
				case *StoreInst:
					if fp, ok := i.Val.(*ConstFnPtr); ok {
						enqueue(fp.FnName)
					}
				case *MoveInst:
					if fp, ok := i.Src.(*ConstFnPtr); ok {
						enqueue(fp.FnName)
					}
				case *TryCatchInst:
					scanBlocks(i.TryBlocks)
					scanBlocks(i.CatchBlocks)
				}
				for _, op := range inst.Operands() {
					if fp, ok := op.(*ConstFnPtr); ok {
						enqueue(fp.FnName)
					}
				}
			}
		}
	}

	for len(worklist) > 0 {
		fnName := worklist[0]
		worklist = worklist[1:]
		if fn := l.prog.Functions[fnName]; fn != nil {
			scanBlocks(fn.Blocks)
		}
		if hasPluginUsage && len(pluginFnNames) > 0 {
			for pFn := range pluginFnNames {
				enqueue(pFn)
			}
			pluginFnNames = nil
		}
	}

	for fnName := range l.prog.Functions {
		if !reachable[fnName] {
			delete(l.prog.Functions, fnName)
		}
	}
	l.pruneUnusedTables()
}

// The lowerer emits a fresh temporary for an array literal immediately before
// its unique initializing store. Keep both if the shape ever changes.
func (l *Lowerer) pruneUnusedTables() {
	initFn := l.prog.Functions["__joss_init_static_globals"]
	if initFn == nil || len(l.unusedTables) == 0 {
		return
	}
	for _, block := range initFn.Blocks {
		kept := block.Instructions[:0]
		for _, inst := range block.Instructions {
			store, ok := inst.(*GlobalStoreInst)
			if ok && l.unusedTables[store.GlobalName] == store && len(kept) > 0 {
				if arr, ok := kept[len(kept)-1].(*NewArrayInst); ok && arr.Dest == store.Val && literalTable(arr) {
					kept = kept[:len(kept)-1]
					delete(l.prog.Globals, store.GlobalName)
					continue
				}
			}
			kept = append(kept, inst)
		}
		clear(block.Instructions[len(kept):])
		block.Instructions = kept
	}
}

func literalTable(arr *NewArrayInst) bool {
	for _, item := range arr.Elements {
		switch item.(type) {
		case *ConstInt, *ConstString:
		default:
			return false
		}
	}
	return true
}

// lowerRequestSessionContext threads request-local session state through the
// ordinary IR call graph reachable from the synthesized HTTP dispatcher. This
// avoids process globals and leaves ISA emitters with generic calls and maps.
func (l *Lowerer) lowerRequestSessionContext() {
	if l.prog == nil {
		return
	}
	const dispatcherName = "__joss_http_dispatch"
	const sessionOwner = "__joss_host_Session_get"
	dispatcher := l.prog.Functions[dispatcherName]
	contextType := PtrType(StructType("map", nil))
	if dispatcher != nil && len(dispatcher.Params) >= 4 {
		contextType = dispatcher.Params[3].Type()
	}

	// Find functions reachable from HTTP route dispatch.
	reachable := make(map[string]bool)
	callEdges := make(map[string]map[string]bool)
	requiresSession := make(map[string]bool)
	worklist := []string(nil)
	if dispatcher != nil {
		reachable[dispatcherName] = true
		worklist = append(worklist, dispatcherName)
	}
	var scanBlocks func(string, []*BasicBlock)
	scanBlocks = func(caller string, blocks []*BasicBlock) {
		for _, block := range blocks {
			for _, instruction := range block.Instructions {
				callee := ""
				switch call := instruction.(type) {
				case *CallInst:
					callee = call.Callee
				case *CallBuiltinInst:
					if call.BuiltinID == "view" && l.prog.Functions["view"] != nil {
						callee = "view"
					}
				case *CallHostServiceInst:
					if call.ClassName == "Session" && (call.MethodName == "get" || call.MethodName == "put" || call.MethodName == "has" || call.MethodName == "forget") {
						requiresSession[caller] = true
					}
					for _, candidate := range []string{call.ClassName + "_" + call.MethodName, "__joss_host_" + call.ClassName + "_" + call.MethodName} {
						if l.prog.Functions[candidate] != nil {
							callee = candidate
							break
						}
					}
				case *TryCatchInst:
					scanBlocks(caller, call.TryBlocks)
					scanBlocks(caller, call.CatchBlocks)
				}
				if callee != "" && l.prog.Functions[callee] != nil && !reachable[callee] {
					reachable[callee] = true
					worklist = append(worklist, callee)
				}
				if callee != "" && l.prog.Functions[callee] != nil {
					if callEdges[caller] == nil {
						callEdges[caller] = make(map[string]bool)
					}
					callEdges[caller][callee] = true
				}
				for _, value := range instruction.Operands() {
					if fnPtr, ok := value.(*ConstFnPtr); ok && l.prog.Functions[fnPtr.FnName] != nil && !reachable[fnPtr.FnName] {
						reachable[fnPtr.FnName] = true
						worklist = append(worklist, fnPtr.FnName)
					}
					if fnPtr, ok := value.(*ConstFnPtr); ok && l.prog.Functions[fnPtr.FnName] != nil {
						if callEdges[caller] == nil {
							callEdges[caller] = make(map[string]bool)
						}
						callEdges[caller][fnPtr.FnName] = true
					}
				}
			}
		}
	}
	for len(worklist) > 0 {
		name := worklist[0]
		worklist = worklist[1:]
		if fn := l.prog.Functions[name]; fn != nil {
			scanBlocks(name, fn.Blocks)
		}
	}

	// Add the hidden parameter only to route functions that use Session or call
	// another function that does. Unrelated controller/helpers keep their ABI.
	contextual := make(map[string]bool, len(requiresSession))
	for name := range requiresSession {
		contextual[name] = true
	}
	changed := true
	for changed {
		changed = false
		for caller, callees := range callEdges {
			if contextual[caller] {
				continue
			}
			for callee := range callees {
				if contextual[callee] {
					contextual[caller] = true
					changed = true
					break
				}
			}
		}
	}
	for name := range contextual {
		if name == dispatcherName || name == "__joss_plugin_dispatch" || name == sessionOwner || strings.HasPrefix(name, "__joss_host_Session_") || strings.HasPrefix(name, "__closure_") {
			delete(contextual, name)
			continue
		}
		fn := l.prog.Functions[name]
		if fn == nil {
			continue
		}
		fn.AddParam("__request_session_context", contextType)
		fn.Attributes["request_session_context"] = "true"
		contextual[name] = true
	}

	contextFor := func(fn *Function, emit *[]Instruction) Value {
		if dispatcher != nil && fn.Name == dispatcherName {
			return dispatcher.Params[3]
		}
		if fn.Attributes["request_session_context"] == "true" {
			for _, param := range fn.Params {
				if param.Name == "__request_session_context" {
					return param
				}
			}
		}
		tmp := fn.NewTemp(contextType, "active_sess")
		*emit = append(*emit, &CallInst{Dest: tmp, Callee: "JossHTTPContext_session"})
		return tmp
	}
	var rewriteBlocks func(*Function, []*BasicBlock)
	rewriteBlocks = func(fn *Function, blocks []*BasicBlock) {
		for _, block := range blocks {
			instructions := make([]Instruction, 0, len(block.Instructions))
			for _, instruction := range block.Instructions {
				switch call := instruction.(type) {
				case *CallInst:
					if contextual[call.Callee] {
						call.Args = append(call.Args, contextFor(fn, &instructions))
					}
				case *CallBuiltinInst:
					if call.BuiltinID == "view" && contextual["view"] {
						args := append([]Value(nil), call.Args...)
						args = append(args, contextFor(fn, &instructions))
						instructions = append(instructions, &CallInst{Dest: call.Dest, Callee: "view", Args: args})
						continue
					}
				case *CallHostServiceInst:
					if call.ClassName == "Session" && (call.MethodName == "get" || call.MethodName == "put" || call.MethodName == "has" || call.MethodName == "forget") {
						owner := "__joss_host_Session_" + call.MethodName
						if l.prog.Functions[owner] == nil {
							instructions = append(instructions, instruction)
							continue
						}
						args := []Value{contextFor(fn, &instructions)}
						args = append(args, call.Args...)
						instructions = append(instructions, &CallInst{Dest: call.Dest, Callee: owner, Args: args})
						continue
					}
				case *TryCatchInst:
					rewriteBlocks(fn, call.TryBlocks)
					rewriteBlocks(fn, call.CatchBlocks)
				}
				instructions = append(instructions, instruction)
			}
			block.Instructions = instructions
		}
	}
	for _, fn := range l.prog.Functions {
		rewriteBlocks(fn, fn.Blocks)
	}
}

// lowerRequestSEOContext keeps SEO metadata in the request map and threads it
// through only the HTTP call graph that touches SEO. Product formatting remains
// in std/http/seo_host.joss; emitters implement only generic map/string ops.
func (l *Lowerer) lowerRequestSEOContext() {
	if l.prog == nil {
		return
	}
	const dispatcherName = "__joss_http_dispatch"
	dispatcher := l.prog.Functions[dispatcherName]
	if dispatcher == nil || len(dispatcher.Params) < 3 {
		return
	}
	contextType := dispatcher.Params[2].Type()
	seoOwner := func(call *CallHostServiceInst) string {
		method := call.MethodName
		if method == "keywords" && len(call.Args) > 0 && call.Args[0].Type().Kind == TypeKindArray && l.prog.Functions["__joss_host_SEO_keywords_array"] != nil {
			return "__joss_host_SEO_keywords_array"
		}
		return "__joss_host_SEO_" + method
	}
	seoRuntimeOwner := func(name string) string {
		name = strings.TrimPrefix(name, "fn_")
		method := ""
		switch {
		case strings.HasPrefix(name, "SEO_"):
			method = strings.TrimPrefix(name, "SEO_")
		case strings.HasPrefix(name, "SEO::"):
			method = strings.TrimPrefix(name, "SEO::")
		default:
			return ""
		}
		switch method {
		case "title", "description", "keywords", "canonical", "og", "meta", "render":
			return "__joss_host_SEO_" + method
		default:
			return ""
		}
	}
	contextual := make(map[string]bool)
	edges := make(map[string]map[string]bool)
	worklist := []string{dispatcherName}
	reachable := map[string]bool{dispatcherName: true}
	var scan func(string, []*BasicBlock)
	scan = func(caller string, blocks []*BasicBlock) {
		for _, block := range blocks {
			for _, instruction := range block.Instructions {
				callee := ""
				switch call := instruction.(type) {
				case *CallInst:
					callee = call.Callee
					if owner := seoRuntimeOwner(call.Callee); owner != "" && l.prog.Functions[owner] != nil {
						contextual[caller] = true
						callee = owner
					}
				case *CallBuiltinInst:
					if call.BuiltinID == "view" && l.prog.Functions["view"] != nil {
						callee = "view"
					} else if call.BuiltinID == "SEO_render" && l.prog.Functions["__joss_host_SEO_render"] != nil {
						contextual[caller] = true
						callee = "__joss_host_SEO_render"
					}
				case *CallRuntimeInst:
					if owner := seoRuntimeOwner(call.Func); owner != "" && l.prog.Functions[owner] != nil {
						contextual[caller] = true
						callee = owner
					}
				case *CallHostServiceInst:
					if call.ClassName == "SEO" && (call.MethodName == "title" || call.MethodName == "description" || call.MethodName == "keywords" || call.MethodName == "canonical" || call.MethodName == "og" || call.MethodName == "meta" || call.MethodName == "render") {
						contextual[caller] = true
						callee = seoOwner(call)
					}
				case *TryCatchInst:
					scan(caller, call.TryBlocks)
					scan(caller, call.CatchBlocks)
				}
				if callee != "" && l.prog.Functions[callee] != nil {
					if !reachable[callee] {
						reachable[callee] = true
						worklist = append(worklist, callee)
					}
					if edges[caller] == nil {
						edges[caller] = make(map[string]bool)
					}
					edges[caller][callee] = true
				}
				for _, value := range instruction.Operands() {
					if ptr, ok := value.(*ConstFnPtr); ok && l.prog.Functions[ptr.FnName] != nil {
						if !reachable[ptr.FnName] {
							reachable[ptr.FnName] = true
							worklist = append(worklist, ptr.FnName)
						}
						if edges[caller] == nil {
							edges[caller] = make(map[string]bool)
						}
						edges[caller][ptr.FnName] = true
					}
				}
			}
		}
	}
	for len(worklist) > 0 {
		name := worklist[0]
		worklist = worklist[1:]
		if fn := l.prog.Functions[name]; fn != nil {
			scan(name, fn.Blocks)
		}
	}
	changed := true
	for changed {
		changed = false
		for caller, callees := range edges {
			if contextual[caller] {
				continue
			}
			for callee := range callees {
				if contextual[callee] {
					contextual[caller] = true
					changed = true
					break
				}
			}
		}
	}
	delete(contextual, dispatcherName)
	delete(contextual, "__joss_plugin_dispatch")
	delete(contextual, "__joss_host_SEO_title")
	for name := range contextual {
		if strings.HasPrefix(name, "__closure_") {
			delete(contextual, name)
			continue
		}
		if fn := l.prog.Functions[name]; fn != nil {
			fn.AddParam("__request_seo_context", contextType)
			fn.Attributes["request_seo_context"] = "true"
		}
	}
	contextFor := func(fn *Function, emit *[]Instruction) Value {
		if fn.Name == dispatcherName {
			return dispatcher.Params[2]
		}
		if fn.Attributes["request_seo_context"] == "true" {
			for _, param := range fn.Params {
				if param.Name == "__request_seo_context" {
					return param
				}
			}
		}
		if strings.HasPrefix(fn.Name, "__closure_") || fn.Name == "__joss_plugin_dispatch" {
			tmp := fn.NewTemp(contextType, "active_req")
			*emit = append(*emit, &CallInst{Dest: tmp, Callee: "JossHTTPContext_fields"})
			return tmp
		}
		return NewConstNull(contextType)
	}
	var rewrite func(*Function, []*BasicBlock)
	rewrite = func(fn *Function, blocks []*BasicBlock) {
		for _, block := range blocks {
			items := make([]Instruction, 0, len(block.Instructions))
			for _, instruction := range block.Instructions {
				switch call := instruction.(type) {
				case *CallInst:
					if owner := seoRuntimeOwner(call.Callee); owner != "" && l.prog.Functions[owner] != nil {
						args := []Value{contextFor(fn, &items)}
						args = append(args, call.Args...)
						items = append(items, &CallInst{Dest: call.Dest, Callee: owner, Args: args})
						continue
					}
					if contextual[call.Callee] {
						call.Args = append(call.Args, contextFor(fn, &items))
					}
				case *CallBuiltinInst:
					if call.BuiltinID == "view" && contextual["view"] {
						args := append([]Value(nil), call.Args...)
						args = append(args, contextFor(fn, &items))
						items = append(items, &CallInst{Dest: call.Dest, Callee: "view", Args: args})
						continue
					}
					if call.BuiltinID == "SEO_render" && l.prog.Functions["__joss_host_SEO_render"] != nil {
						items = append(items, &CallInst{Dest: call.Dest, Callee: "__joss_host_SEO_render", Args: []Value{contextFor(fn, &items)}})
						continue
					}
				case *CallRuntimeInst:
					if owner := seoRuntimeOwner(call.Func); owner != "" && l.prog.Functions[owner] != nil {
						args := []Value{contextFor(fn, &items)}
						args = append(args, call.Args...)
						items = append(items, &CallInst{Dest: call.Dest, Callee: owner, Args: args})
						continue
					}
				case *CallHostServiceInst:
					owner := seoOwner(call)
					if call.ClassName == "SEO" && l.prog.Functions[owner] != nil {
						args := []Value{contextFor(fn, &items)}
						args = append(args, call.Args...)
						items = append(items, &CallInst{Dest: call.Dest, Callee: owner, Args: args})
						continue
					}
				case *TryCatchInst:
					rewrite(fn, call.TryBlocks)
					rewrite(fn, call.CatchBlocks)
				}
				items = append(items, instruction)
			}
			block.Instructions = items
		}
	}
	for _, fn := range l.prog.Functions {
		rewrite(fn, fn.Blocks)
	}
}

// lowerGenericCollectionBuiltins converts map deletion into a canonical IR
// operation so the interpreter and each native sink share the same Joss-level
// policy while the emitters only implement the map representation operation.
func (l *Lowerer) lowerGenericCollectionBuiltins() {
	if l.prog == nil {
		return
	}
	var rewrite func([]*BasicBlock)
	rewrite = func(blocks []*BasicBlock) {
		for _, block := range blocks {
			instructions := make([]Instruction, 0, len(block.Instructions))
			for _, instruction := range block.Instructions {
				if call, ok := instruction.(*CallBuiltinInst); ok && call.BuiltinID == "map_delete" && len(call.Args) == 2 {
					instructions = append(instructions, &MapDeleteInst{Map: call.Args[0], Key: call.Args[1]})
					continue
				}
				if nested, ok := instruction.(*TryCatchInst); ok {
					rewrite(nested.TryBlocks)
					rewrite(nested.CatchBlocks)
				}
				instructions = append(instructions, instruction)
			}
			block.Instructions = instructions
		}
	}
	for _, function := range l.prog.Functions {
		rewrite(function.Blocks)
	}
}

func (l *Lowerer) lowerSingleViewAST(fnName string, program *parser.Program, parsedOK bool, fallbackHTML string) error {
	fn := NewFunction(fnName, TypeString)
	dataParam := fn.AddParam("__data", PtrType(StructType("map", nil)))

	savedFn := l.currentFn
	savedBlock := l.currBlock
	savedLocals := l.varLocals
	savedLoopStack := l.loopStack
	savedViewData := l.viewDataParam

	l.currentFn = fn
	l.currBlock = fn.EntryBlock
	l.varLocals = make(map[string]Value)
	l.loopStack = nil
	l.viewDataParam = dataParam

	defer func() {
		l.currentFn = savedFn
		l.currBlock = savedBlock
		l.varLocals = savedLocals
		l.loopStack = savedLoopStack
		l.viewDataParam = savedViewData
	}()

	if parsedOK && program != nil {
		for _, stmt := range program.Statements {
			if err := l.lowerStatement(stmt); err != nil {
				// Fallback if a statement inside a view uses an unsupported construct
				l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstString(fallbackHTML)})
				l.prog.AddFunction(fn)
				return nil
			}
		}
	}

	if l.currBlock.Terminator == nil {
		if ptr, ok := l.varLocals["__output"]; ok {
			outVal := fn.NewTemp(TypeString, "view_out")
			l.currBlock.AddInstruction(&LoadInst{Dest: outVal, Ptr: ptr})
			l.currBlock.SetTerminator(&ReturnTerminator{Val: outVal})
		} else {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstString(fallbackHTML)})
		}
	}

	l.prog.AddFunction(fn)
	return nil
}

// synthesizeViewDispatcherFunction creates the IR function `view(name, data)` (`fn_view`)
// which dispatches `name` to the compiled view IR function `__joss_view_<idx>(data)`.
func (l *Lowerer) synthesizeViewDispatcherFunction(views []compiledViewEntry) error {
	if len(views) == 0 || l.prog.Functions["view"] != nil {
		return nil
	}

	fn := NewFunction("view", TypeString)
	nameParam := fn.AddParam("name", TypeString)
	dataParam := fn.AddParam("data", PtrType(StructType("map", nil)))

	curr := fn.EntryBlock
	// Inject global auth & flash variables matching pkg/core/view.go
	falseBox := fn.NewTemp(TypeMixed, "view_false_box")
	curr.AddInstruction(&BoxValueInst{Dest: falseBox, Val: NewConstBool(false)})
	trueBox := fn.NewTemp(TypeMixed, "view_true_box")
	curr.AddInstruction(&BoxValueInst{Dest: trueBox, Val: NewConstBool(true)})
	curr.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_check"), Val: falseBox})
	curr.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_guest"), Val: trueBox})
	curr.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_user"), Val: NewConstString("")})
	curr.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_role"), Val: NewConstString("")})
	curr.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_email"), Val: NewConstString("")})

	sessTmp := fn.NewTemp(PtrType(StructType("map", nil)), "view_sess")
	curr.AddInstruction(&CallInst{Dest: sessTmp, Callee: "JossHTTPContext_session"})
	sessNotNull := fn.NewTemp(TypeBool, "view_sess_ok")
	curr.AddInstruction(&CallRuntimeInst{Dest: sessNotNull, Func: "joss_is_not_null", Args: []Value{sessTmp}})
	sessBlk := fn.NewBlock("view_sess_inject")
	afterSessBlk := fn.NewBlock("view_dispatch_start")
	curr.SetTerminator(&BranchTerminator{Cond: sessNotNull, TrueBlock: sessBlk, FalseBlock: afterSessBlk})

	uidVal := fn.NewTemp(TypeMixed, "view_uid")
	sessBlk.AddInstruction(&MapGetInst{Dest: uidVal, Map: sessTmp, Key: NewConstString("user_id")})
	uidOk := fn.NewTemp(TypeBool, "view_uid_ok")
	sessBlk.AddInstruction(&CallRuntimeInst{Dest: uidOk, Func: "joss_is_not_null", Args: []Value{uidVal}})
	injectAuthBlk := fn.NewBlock("view_sess_auth")
	flashBlk := fn.NewBlock("view_sess_flash")
	sessBlk.SetTerminator(&BranchTerminator{Cond: uidOk, TrueBlock: injectAuthBlk, FalseBlock: flashBlk})

	injectAuthBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_check"), Val: trueBox})
	injectAuthBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_guest"), Val: falseBox})
	uName := fn.NewTemp(TypeMixed, "view_uname")
	injectAuthBlk.AddInstruction(&MapGetInst{Dest: uName, Map: sessTmp, Key: NewConstString("user_name")})
	injectAuthBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_user"), Val: uName})
	uRole := fn.NewTemp(TypeMixed, "view_urole")
	injectAuthBlk.AddInstruction(&MapGetInst{Dest: uRole, Map: sessTmp, Key: NewConstString("user_role")})
	injectAuthBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_role"), Val: uRole})
	uEmail := fn.NewTemp(TypeMixed, "view_uemail")
	injectAuthBlk.AddInstruction(&MapGetInst{Dest: uEmail, Map: sessTmp, Key: NewConstString("user_email")})
	injectAuthBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("auth_email"), Val: uEmail})
	injectAuthBlk.SetTerminator(&JumpTerminator{Target: flashBlk})

	errVal := fn.NewTemp(TypeMixed, "view_err")
	flashBlk.AddInstruction(&MapGetInst{Dest: errVal, Map: sessTmp, Key: NewConstString("error")})
	errOk := fn.NewTemp(TypeBool, "view_err_ok")
	flashBlk.AddInstruction(&CallRuntimeInst{Dest: errOk, Func: "joss_is_not_null", Args: []Value{errVal}})
	setErrBlk := fn.NewBlock("view_set_err")
	checkSuccBlk := fn.NewBlock("view_check_succ")
	flashBlk.SetTerminator(&BranchTerminator{Cond: errOk, TrueBlock: setErrBlk, FalseBlock: checkSuccBlk})
	setErrBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("error"), Val: errVal})
	setErrBlk.SetTerminator(&JumpTerminator{Target: checkSuccBlk})

	succVal := fn.NewTemp(TypeMixed, "view_succ")
	checkSuccBlk.AddInstruction(&MapGetInst{Dest: succVal, Map: sessTmp, Key: NewConstString("success")})
	succOk := fn.NewTemp(TypeBool, "view_succ_ok")
	checkSuccBlk.AddInstruction(&CallRuntimeInst{Dest: succOk, Func: "joss_is_not_null", Args: []Value{succVal}})
	setSuccBlk := fn.NewBlock("view_set_succ")
	checkCsrfBlk := fn.NewBlock("view_check_csrf")
	checkSuccBlk.SetTerminator(&BranchTerminator{Cond: succOk, TrueBlock: setSuccBlk, FalseBlock: checkCsrfBlk})
	setSuccBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("success"), Val: succVal})
	setSuccBlk.SetTerminator(&JumpTerminator{Target: checkCsrfBlk})

	csrfVal := fn.NewTemp(TypeMixed, "view_csrf")
	checkCsrfBlk.AddInstruction(&MapGetInst{Dest: csrfVal, Map: sessTmp, Key: NewConstString("csrf_token")})
	csrfOk := fn.NewTemp(TypeBool, "view_csrf_ok")
	checkCsrfBlk.AddInstruction(&CallRuntimeInst{Dest: csrfOk, Func: "joss_is_not_null", Args: []Value{csrfVal}})
	setCsrfBlk := fn.NewBlock("view_set_csrf")
	checkCsrfBlk.SetTerminator(&BranchTerminator{Cond: csrfOk, TrueBlock: setCsrfBlk, FalseBlock: afterSessBlk})
	setCsrfBlk.AddInstruction(&MapSetInst{Map: dataParam, Key: NewConstString("csrf_token"), Val: csrfVal})
	setCsrfBlk.SetTerminator(&JumpTerminator{Target: afterSessBlk})
	curr = afterSessBlk

	for idx, v := range views {
		names := []string{v.dotName}
		if v.slashName != v.dotName {
			names = append(names, v.slashName)
		}
		for subIdx, candidateName := range names {
			matchBlk := fn.NewBlock(fmt.Sprintf("view_match_%d_%d", idx, subIdx))
			nextBlk := fn.NewBlock(fmt.Sprintf("view_next_%d_%d", idx, subIdx))

			cmpTemp := fn.NewTemp(TypeBool, fmt.Sprintf("vcmp_%d_%d", idx, subIdx))
			curr.AddInstruction(&CompareInst{
				Op:    OpCmpEq,
				Dest:  cmpTemp,
				Left:  nameParam,
				Right: NewConstString(candidateName),
			})
			curr.SetTerminator(&BranchTerminator{
				Cond:       cmpTemp,
				TrueBlock:  matchBlk,
				FalseBlock: nextBlk,
			})

			resTemp := fn.NewTemp(TypeString, fmt.Sprintf("vres_%d_%d", idx, subIdx))
			matchBlk.AddInstruction(&CallInst{
				Dest:   resTemp,
				Callee: v.fnName,
				Args:   []Value{dataParam},
			})
			matchBlk.SetTerminator(&ReturnTerminator{Val: resTemp})
			curr = nextBlk
		}
	}

	curr.SetTerminator(&ReturnTerminator{
		Val: NewConstString("<!DOCTYPE html><html><body><h1>Vista no encontrada</h1></body></html>"),
	})

	l.prog.AddFunction(fn)
	return nil
}

type compiledRouteEntry struct {
	method      string
	path        string
	controller  string
	action      string
	middlewares []string
	closureFn   *parser.FunctionLiteral
	isWS        bool
	// For a multi-action Router::any the last index is negative to mark the tail.
	anyAction int
}

// The registry invokes a string -> mixed callback. Keep the original
// closure ABI intact for callers outside the registry and box its typed
// result at this boundary. A void callback supplies no return register.
func (l *Lowerer) adaptMiddlewareCallback(callback Value, callable typesystem.Type, withName bool) (Value, error) {
	if callable.Element == nil || callable.Element.Kind == typesystem.Unknown {
		return nil, fmt.Errorf("Router::registerMiddleware requires a known callback return type")
	}
	resultType := l.mapTypeSystemType(*callable.Element)
	if resultType.Kind == TypeKindMixed && withName {
		return callback, nil
	}
	envType := PtrType(StructType("map", nil))
	key := NewConstString("callback")
	env := l.currentFn.NewTemp(envType, "middleware_capture")
	l.currBlock.AddInstruction(&NewMapInst{Dest: env, Pairs: [][2]Value{{key, callback}}})
	name := fmt.Sprintf("__closure_%d", l.closureCounter)
	l.closureCounter++
	adapter := NewFunction(name, TypeMixed)
	adapter.SourceFile = l.currentUnitPath
	param := adapter.AddParam("name", TypeString)
	block := adapter.EntryBlock
	local := adapter.NewTemp(envType, "middleware_environment")
	block.AddInstruction(&CallRuntimeInst{Dest: local, Func: "joss_closure_env_get"})
	callee := adapter.NewTemp(callback.Type(), "handler")
	block.AddInstruction(&MapGetInst{Dest: callee, Map: local, Key: key})
	call := &CallIndirectInst{CalleeVal: callee}
	if withName {
		call.Args = []Value{param}
	}
	if resultType.Kind != TypeKindVoid {
		call.Dest = adapter.NewTemp(resultType, "handler_result")
	}
	block.AddInstruction(call)
	var result Value = NewConstNull(TypeMixed)
	if call.Dest != nil {
		result = boxMixedResult(adapter, block, call.Dest)
	}
	block.SetTerminator(&ReturnTerminator{Val: result})
	l.prog.AddFunction(adapter)
	return l.allocateClosure(NewConstFnPtr(name, PtrType(TypeVoid)), env), nil
}

func (l *Lowerer) lowerMiddlewareRegistration(e *parser.CallExpression) (Value, error) {
	if len(e.Arguments) != 2 {
		return nil, fmt.Errorf("Router::registerMiddleware requires a name and handler")
	}
	args, err := l.lowerArguments(e.Arguments[:1], false)
	if err != nil {
		return nil, err
	}
	if args[0].Type().Kind != TypeKindString && args[0].Type().Kind != TypeKindMixed {
		return nil, fmt.Errorf("Router::registerMiddleware requires a string name")
	}
	var callback Value
	var signature []typesystem.CallableParameter
	literal, inline := e.Arguments[1].(*parser.FunctionLiteral)
	if inline {
		for _, param := range literal.Parameters {
			signature = append(signature, typesystem.CallableParameter{Type: typesystem.Parse(param.Type.Literal), ByReference: param.ByReference})
		}
	} else {
		if l.prep == nil || l.prep.Facts == nil || l.prep.Facts.InferredTypes[e.Arguments[1]].Kind != typesystem.Callable {
			return nil, fmt.Errorf("Router::registerMiddleware requires a statically known callable")
		}
		signature = l.prep.Facts.InferredTypes[e.Arguments[1]].CallableSignature()
	}
	if len(signature) > 1 || (len(signature) == 1 && (signature[0].ByReference || !typesystem.Assignable(signature[0].Type, typesystem.Type{Kind: typesystem.String}))) {
		return nil, fmt.Errorf("Router::registerMiddleware expects a closure accepting zero arguments or one middleware name")
	}
	if inline {
		// A callback may return a WebResponse, true or nothing. Keep the result tag.
		callback, err = l.lowerFunctionLiteral(literal, TypeMixed, true)
	} else {
		callback, err = l.lowerExpression(e.Arguments[1])
		if err == nil {
			callback, err = l.adaptMiddlewareCallback(callback, l.prep.Facts.InferredTypes[e.Arguments[1]], len(signature) == 1)
		}
	}
	if err != nil {
		return nil, err
	}
	l.hasMiddlewareRegistration = true
	result := l.currentFn.NewTemp(TypeI64, "mw_reg")
	l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: "__joss_http_register_middleware", Args: append(args, callback)})
	return result, nil
}

// The project contributes only route data and direct, typed links to
// application handlers. The decision to match a route, stop on a rejected
// middleware, or hand off an upgraded connection belongs to std/http.
func (l *Lowerer) synthesizeHTTPDispatchFunction() error {
	if l.prog.Functions["__joss_http_dispatch"] != nil {
		return nil
	}
	routes := l.extractProjectRoutesFromAST()
	if len(routes) == 0 {
		return nil
	}

	closureCallees := make([]string, len(routes))
	for idx, rt := range routes {
		if rt.closureFn == nil {
			continue
		}
		fnPtrVal, err := l.lowerFunctionLiteral(rt.closureFn, TypeUnknown, false)
		if err != nil {
			return fmt.Errorf("route %s %s: %w", rt.method, rt.path, err)
		}
		cfp, ok := fnPtrVal.(*ConstFnPtr)
		if !ok {
			return fmt.Errorf("route %s %s requires a statically bound handler", rt.method, rt.path)
		}
		closureCallees[idx] = cfp.FnName
	}

	summary, report := compiledRouteReports(routes)
	table := []Value{NewConstString(summary), NewConstString(report)}
	// Like a source closure, this adapter keeps a fixed call signature.
	// Context lowering supplies session and SEO arguments to its callees
	// from the request that is bound in the current task.
	invoke := NewFunction(fmt.Sprintf("__closure_%d", l.closureCounter), TypeString)
	l.closureCounter++
	row := invoke.AddParam("row", TypeI64)
	path := invoke.AddParam("path", TypeString)
	socket := invoke.AddParam("socket", TypeMixed)
	curr := invoke.EntryBlock
	websocket := l.reachGraph != nil && l.reachGraph.HasCapability(analyzer.CapWebSocket)
	websocket = websocket || l.prog.Functions["Server_start"] != nil || l.prog.Functions["HttpServer_start"] != nil
	middleware := false
	literals := make(map[string]int)
	tails := make(map[string]int)
	var patternTail int
	links := []Value{NewConstInt(0, TypeI64)}
	for idx, rt := range routes {
		websocket = websocket || rt.isWS || strings.EqualFold(rt.method, "WS")
		closure := closureCallees[idx] != ""
		target := closureCallees[idx]
		if !closure {
			target = rt.controller + "_" + rt.action
		}
		handler := l.prog.Functions[target]
		if handler == nil && rt.isWS && !closure {
			for name, f := range l.prog.Functions {
				if strings.EqualFold(name, target) {
					target, handler = name, f
					break
				}
			}
		}
		if handler == nil {
			continue
		}
		n := strings.Count(rt.path, "{")
		argc := len(handler.Params)
		if !closure {
			argc--
		}
		if !rt.isWS && n > argc {
			continue
		}
		kind := ""
		if rt.isWS {
			kind = "ws"
		} else if rt.anyAction != 0 {
			kind = fmt.Sprint(rt.anyAction)
		}
		middleware = middleware || len(rt.middlewares) != 0 && !rt.isWS
		offset := len(table)
		slot := len(links)
		links = append(links, NewConstInt(0, TypeI64))
		if n > 0 {
			links[patternTail] = NewConstInt(int64(slot), TypeI64)
			patternTail = slot
		} else {
			if tail := tails[rt.path]; tail != 0 {
				links[tail] = NewConstInt(int64(slot), TypeI64)
			} else {
				literals[rt.path] = slot
			}
			tails[rt.path] = slot
		}
		table = append(table, NewConstString(strings.ToUpper(rt.method)), NewConstString(rt.path), NewConstString(strings.Join(rt.middlewares, "\n")), NewConstString(kind))

		// Only integer slot selection is generated. The Joss caller has
		// already resolved the method, path and middleware outcome.
		selected := invoke.NewTemp(TypeBool, fmt.Sprintf("handler_%d", idx))
		curr.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: selected, Left: row, Right: NewConstInt(int64(offset), TypeI64)})
		call := invoke.NewBlock(fmt.Sprintf("invoke_%d", idx))
		next := invoke.NewBlock(fmt.Sprintf("next_%d", idx))
		curr.SetTerminator(&BranchTerminator{Cond: selected, TrueBlock: call, FalseBlock: next})
		var args []Value
		if !closure {
			obj := invoke.NewTemp(PtrType(StructType(rt.controller, nil)), fmt.Sprintf("ctrl_%d", idx))
			call.AddInstruction(&NewObjectInst{Dest: obj, ClassName: rt.controller})
			args = append(args, obj)
		}
		if rt.isWS {
			args = append(args, socket)
		}
		for p := 0; p < n; p++ {
			arg := invoke.NewTemp(TypeString, fmt.Sprintf("parg_%d_%d", idx, p))
			call.AddInstruction(&CallInst{Dest: arg, Callee: "__joss_route_param", Args: []Value{path, NewConstString(rt.path), NewConstInt(int64(p), TypeI64)}})
			args = append(args, arg)
		}
		for len(args) < len(handler.Params) {
			args = append(args, NewConstString(""))
		}
		inst := &CallInst{Callee: target, Args: args[:len(handler.Params)]}
		if handler.ReturnType.Kind != TypeKindVoid {
			inst.Dest = invoke.NewTemp(handler.ReturnType, fmt.Sprintf("raw_%d", idx))
		}
		call.AddInstruction(inst)
		var result Value = NewConstString("")
		if !rt.isWS && inst.Dest != nil {
			result = inst.Dest
			if handler.ReturnType.Kind != TypeKindString {
				converted := invoke.NewTemp(TypeString, fmt.Sprintf("ret_%d", idx))
				call.AddInstruction(&CallRuntimeInst{Dest: converted, Func: "to_string", Args: []Value{result}})
				result = converted
			}
		}
		call.SetTerminator(&ReturnTerminator{Val: result})
		curr = next
	}
	if len(table) == 2 {
		return nil
	}
	curr.AddInstruction(&ThrowInst{Val: NewConstString("Invalid application route index")})
	curr.SetTerminator(&UnreachableTerminator{})
	l.prog.AddFunction(invoke)

	bootstrap, err := l.compileRouteBootstrap()
	if err != nil {
		return err
	}
	if err = l.installCompiledRoutes(table, literals, links); err != nil {
		return err
	}
	if err = l.linkRouteSelector(); err != nil {
		return err
	}

	fn := NewFunction("__joss_http_dispatch", TypeString)
	method := fn.AddParam("method", TypeString)
	requestPath := fn.AddParam("path", TypeString)
	request := fn.AddParam("request", Type{Kind: TypeKindUnion})
	session := fn.AddParam("session", PtrType(StructType("map", nil)))
	fn.AddParam("cookieHeader", TypeString)
	block := fn.EntryBlock
	var wsCheck Value = NewConstBool(false)
	var upgrade Value = NewConstNull(TypeMixed)
	if websocket {
		ws := fn.NewTemp(TypeBool, "is_ws_dispatch")
		block.AddInstruction(&CallInst{Dest: ws, Callee: "__joss_ws_is_dispatch", Args: []Value{method}})
		wsCheck = ws
		upgrade = NewConstFnPtr("__joss_ws_route_request", TypeMixed)
	}
	var check Value = NewConstNull(TypeMixed)
	if middleware {
		check = NewConstFnPtr("__joss_http_check_middleware", TypeMixed)
	}
	block.AddInstruction(&CallInst{Callee: "__joss_http_bind_request", Args: []Value{request, session, wsCheck}})
	rows := fn.NewTemp(ArrayType(TypeString), "routes")
	block.AddInstruction(&GlobalLoadInst{Dest: rows, GlobalName: compiledRouteTable})
	literalMap := fn.NewTemp(PtrType(StructType("map", nil)), "literals")
	block.AddInstruction(&GlobalLoadInst{Dest: literalMap, GlobalName: compiledRouteLiterals})
	nextSlots := fn.NewTemp(ArrayType(TypeI64), "next_slots")
	block.AddInstruction(&GlobalLoadInst{Dest: nextSlots, GlobalName: compiledRouteNext})
	result := fn.NewTemp(TypeString, "response")
	block.AddInstruction(&CallInst{Dest: result, Callee: "__joss_http_route_request", Args: []Value{
		method, requestPath, request, session, rows, literalMap, nextSlots, wsCheck, bootstrap, check, upgrade, NewConstFnPtr(invoke.Name, TypeMixed),
	}})
	block.SetTerminator(&ReturnTerminator{Val: result})
	l.prog.AddFunction(fn)
	return nil
}

const (
	compiledRouteTable    = "__joss_project_route_table"
	compiledRouteLiterals = "__joss_project_route_literals"
	compiledRouteNext     = "__joss_project_route_next"
)

// Materialize immutable data once before user code can start workers or a
// request arena. No session, socket or request can reach these globals.
func (l *Lowerer) installCompiledRoutes(values []Value, literals map[string]int, links []Value) error {
	main := l.prog.Functions["main"]
	if main == nil || main.EntryBlock == nil {
		return fmt.Errorf("compiled HTTP routes require a main entrypoint")
	}
	for _, name := range []string{compiledRouteTable, compiledRouteLiterals, compiledRouteNext} {
		if l.prog.Globals[name] != nil {
			return fmt.Errorf("reserved HTTP table %s", name)
		}
	}
	var init []Instruction
	makeArray := func(t Type, vals []Value) Value {
		arr := main.NewTemp(ArrayType(t), "route_fields")
		init = append(init, &NewArrayInst{Dest: arr, ElemType: t, Elements: vals})
		return arr
	}
	publish := func(name string, value Value) {
		l.prog.AddGlobal(name, value.Type(), nil, false)
		init = append(init, &GlobalStoreInst{GlobalName: name, Val: value})
	}
	publish(compiledRouteTable, makeArray(TypeString, values))
	publish(compiledRouteNext, makeArray(TypeI64, links))
	keys := make([]string, 0, len(literals))
	for key := range literals {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pairs := make([][2]Value, 0, len(keys))
	for _, key := range keys {
		slot := main.NewTemp(TypeMixed, "first_route")
		init = append(init, &BoxValueInst{Dest: slot, Val: NewConstInt(int64(literals[key]), TypeI64)})
		pairs = append(pairs, [2]Value{NewConstString(key), slot})
	}
	literalMap := main.NewTemp(PtrType(StructType("map", nil)), "route_lookup")
	init = append(init, &NewMapInst{Dest: literalMap, Pairs: pairs})
	publish(compiledRouteLiterals, literalMap)
	main.EntryBlock.Instructions = append(init, main.EntryBlock.Instructions...)
	return nil
}

func (l *Lowerer) compileRouteBootstrap() (Value, error) {
	// Collect non-Router top-level bootstrap statements from routes.joss / api.joss
	// (e.g. `var $loader = new MiddlewareLoader(); $loader->load()`) so custom
	// middlewares from DB/code are registered at native server startup.
	var bootstrapStmts []parser.Statement
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		base := strings.ToLower(filepath.Base(unit.Path))
		if base != "routes.joss" && base != "api.joss" {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			if !executableTopLevel(stmt) || isRouterRegistrationStmt(stmt) {
				continue
			}
			bootstrapStmts = append(bootstrapStmts, stmt)
		}
	}

	if len(bootstrapStmts) == 0 && !l.hasMiddlewareRegistration {
		return NewConstNull(TypeMixed), nil
	}
	fn := NewFunction(fmt.Sprintf("__closure_%d", l.closureCounter), TypeString)
	l.closureCounter++
	savedFn, savedBlock, savedLocals, savedLoops := l.currentFn, l.currBlock, l.varLocals, l.loopStack
	defer func() {
		l.currentFn, l.currBlock, l.varLocals, l.loopStack = savedFn, savedBlock, savedLocals, savedLoops
	}()
	l.currentFn = fn
	l.currBlock = fn.EntryBlock
	l.varLocals = make(map[string]Value)
	l.loopStack = nil
	for _, stmt := range bootstrapStmts {
		if l.currBlock.Terminator != nil {
			break
		}
		if err := l.lowerStatement(stmt); err != nil {
			return nil, fmt.Errorf("HTTP bootstrap: %w", err)
		}
	}
	if l.currBlock.Terminator == nil {
		var names Value = NewConstString("")
		if l.hasMiddlewareRegistration {
			list := fn.NewTemp(TypeString, "custom_mw_list")
			l.currBlock.AddInstruction(&CallInst{Dest: list, Callee: "__joss_http_middleware_names"})
			names = list
		}
		l.currBlock.SetTerminator(&ReturnTerminator{Val: names})
	}
	l.prog.AddFunction(fn)
	return NewConstFnPtr(fn.Name, TypeMixed), nil
}

// The startup reports contain only compile-time route metadata.
func compiledRouteReports(routes []compiledRouteEntry) (string, string) {
	var fullSB strings.Builder
	mwSet := make(map[string]struct{})
	webCount, apiCount, wsCount := 0, 0, 0
	fullSB.WriteString(fmt.Sprintf("[Debug] Rutas registradas (%d):\n", len(routes)))
	for _, rt := range routes {
		methodLabel := strings.ToUpper(rt.method)
		if rt.isWS {
			methodLabel = "WS"
			wsCount++
		} else if strings.HasPrefix(rt.path, "/api/") {
			apiCount++
		} else {
			webCount++
		}
		target := rt.controller + "@" + rt.action
		if rt.closureFn != nil {
			target = "<closure>"
		}
		if len(rt.middlewares) > 0 {
			for _, mw := range rt.middlewares {
				mwSet[mw] = struct{}{}
			}
			fullSB.WriteString(fmt.Sprintf("  [%-6s] %-38s -> %s  [middleware: %s]\n", methodLabel, rt.path, target, strings.Join(rt.middlewares, ", ")))
		} else {
			fullSB.WriteString(fmt.Sprintf("  [%-6s] %-38s -> %s\n", methodLabel, rt.path, target))
		}
	}
	mwListStr := "ninguno"
	if len(mwSet) > 0 {
		mws := make([]string, 0, len(mwSet))
		for mw := range mwSet {
			mws = append(mws, mw)
		}
		sort.Strings(mws)
		mwListStr = strings.Join(mws, ", ")
	}
	summaryStr := fmt.Sprintf("[Server] Rutas: %d (Web: %d, API: %d, WS: %d) | Middlewares en rutas (%d): %s",
		len(routes), webCount, apiCount, wsCount, len(mwSet), mwListStr)
	fullSB.WriteString(fmt.Sprintf("[Debug] Middlewares en rutas (%d): %s\n", len(mwSet), mwListStr))

	return summaryStr, fullSB.String()
}

func isRouterRegistrationStmt(stmt parser.Statement) bool {
	es, ok := stmt.(*parser.ExpressionStatement)
	if !ok || es == nil {
		return false
	}
	call, ok := es.Expression.(*parser.CallExpression)
	if !ok || call == nil {
		return false
	}
	member, ok := call.Function.(*parser.MemberExpression)
	if !ok || member == nil || member.Property == nil {
		return false
	}
	ident, ok := member.Left.(*parser.Identifier)
	if !ok || ident == nil || ident.Value != "Router" {
		return false
	}
	// Keep Router::registerMiddleware(...) so dynamic middlewares execute at startup.
	return !strings.EqualFold(member.Property.Value, "registerMiddleware")
}

func extractMiddlewareList(expr parser.Expression) []string {
	switch e := expr.(type) {
	case *parser.StringLiteral:
		if strings.TrimSpace(e.Value) != "" {
			return []string{strings.TrimSpace(e.Value)}
		}
	case *parser.ArrayLiteral:
		var out []string
		for _, el := range e.Elements {
			if sl, ok := el.(*parser.StringLiteral); ok && strings.TrimSpace(sl.Value) != "" {
				out = append(out, strings.TrimSpace(sl.Value))
			}
		}
		return out
	}
	return nil
}

func (l *Lowerer) extractProjectRoutesFromAST() []compiledRouteEntry {
	var routes []compiledRouteEntry
	if l.prep == nil {
		return routes
	}

	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		var mwStack [][]string
		flattenMW := func() []string {
			var all []string
			for _, frame := range mwStack {
				all = append(all, frame...)
			}
			return all
		}

		var walkStmts func(stmts []parser.Statement)
		walkStmts = func(stmts []parser.Statement) {
			for _, stmt := range stmts {
				switch s := stmt.(type) {
				case *parser.ExpressionStatement:
					if call, ok := s.Expression.(*parser.CallExpression); ok {
						routes = append(routes, extractRouteFromCallExprWithMW(call, &mwStack, flattenMW, walkStmts)...)
					}
				case *parser.BlockStatement:
					walkStmts(s.Statements)
				}
			}
		}
		walkStmts(unit.Program.Statements)
	}
	return routes
}

func appendRouteTarget(out []compiledRouteEntry, httpMethod, path string, targetExpr parser.Expression, mws []string, isWS bool) []compiledRouteEntry {
	if fnLit, ok := targetExpr.(*parser.FunctionLiteral); ok {
		return append(out, compiledRouteEntry{
			method:      httpMethod,
			path:        path,
			middlewares: append([]string(nil), mws...),
			closureFn:   fnLit,
			isWS:        isWS,
		})
	}
	if targetLit, ok := targetExpr.(*parser.StringLiteral); ok && strings.Contains(targetLit.Value, "@") {
		parts := strings.Split(targetLit.Value, "@")
		if httpMethod == "ANY" && len(parts) > 2 {
			for i, action := range parts[1:] {
				index := i + 1
				if index == len(parts)-1 {
					index = -index
				}
				out = append(out, compiledRouteEntry{method: httpMethod, path: path, controller: parts[0], action: action,
					middlewares: append([]string(nil), mws...), anyAction: index})
			}
			return out
		}
		if len(parts) >= 2 {
			return append(out, compiledRouteEntry{
				method:      httpMethod,
				path:        path,
				controller:  parts[0],
				action:      parts[1],
				middlewares: append([]string(nil), mws...),
				isWS:        isWS,
			})
		}
	}
	return out
}

func extractRouteFromCallExprWithMW(call *parser.CallExpression, mwStack *[][]string, flattenMW func() []string, walkStmts func([]parser.Statement)) []compiledRouteEntry {
	var out []compiledRouteEntry
	member, ok := call.Function.(*parser.MemberExpression)
	if !ok || member.Property == nil {
		return out
	}
	ident, ok := member.Left.(*parser.Identifier)
	if !ok || ident.Value != "Router" {
		return out
	}

	method := member.Property.Value
	switch method {
	case "middleware":
		if len(call.Arguments) >= 1 {
			if list := extractMiddlewareList(call.Arguments[0]); len(list) > 0 {
				*mwStack = append(*mwStack, list)
			}
		}
	case "end":
		if len(*mwStack) > 0 {
			*mwStack = (*mwStack)[:len(*mwStack)-1]
		}
	case "group":
		pushed := false
		if len(call.Arguments) >= 2 {
			if list := extractMiddlewareList(call.Arguments[0]); len(list) > 0 {
				*mwStack = append(*mwStack, list)
				pushed = true
			}
		}
		for _, arg := range call.Arguments {
			if fnLit, okFn := arg.(*parser.FunctionLiteral); okFn && fnLit.Body != nil {
				walkStmts(fnLit.Body.Statements)
			}
		}
		if pushed && len(*mwStack) > 0 {
			*mwStack = (*mwStack)[:len(*mwStack)-1]
		}
	case "get", "post", "put", "patch", "delete", "options", "head", "query":
		if len(call.Arguments) >= 2 {
			if pathLit, ok1 := call.Arguments[0].(*parser.StringLiteral); ok1 {
				out = appendRouteTarget(out, strings.ToUpper(method), pathLit.Value, call.Arguments[1], flattenMW(), false)
			}
		}
	case "any":
		if len(call.Arguments) >= 2 {
			if pathLit, ok1 := call.Arguments[0].(*parser.StringLiteral); ok1 {
				out = appendRouteTarget(out, "ANY", pathLit.Value, call.Arguments[1], flattenMW(), false)
			}
		}
	case "api":
		if len(call.Arguments) >= 2 {
			if pathLit, ok1 := call.Arguments[0].(*parser.StringLiteral); ok1 {
				mws := flattenMW()
				out = appendRouteTarget(out, "GET", pathLit.Value, call.Arguments[1], mws, false)
				out = appendRouteTarget(out, "POST", pathLit.Value, call.Arguments[1], mws, false)
			}
		}
	case "ws":
		if len(call.Arguments) >= 2 {
			if pathLit, ok1 := call.Arguments[0].(*parser.StringLiteral); ok1 {
				out = appendRouteTarget(out, "WS", pathLit.Value, call.Arguments[1], flattenMW(), true)
			}
		}
	case "match":
		if len(call.Arguments) < 3 {
			return out
		}
		path, ok := call.Arguments[1].(*parser.StringLiteral)
		if !ok {
			return out
		}
		methods := []string{"ANY"}
		if literal, ok := call.Arguments[0].(*parser.StringLiteral); ok && literal.Value != "" {
			methods = strings.Split(literal.Value, "|")
		}
		mws := flattenMW()
		target := call.Arguments[2]
		var parts []string
		if literal, ok := target.(*parser.StringLiteral); ok {
			parts = strings.Split(literal.Value, "@")
		}
		// Bind only explicit verb/action pairs. An extra controller
		// action must never create an implicit catch-all route.
		for i, verb := range methods {
			method := strings.ToUpper(strings.TrimSpace(verb))
			if len(parts) <= 2 {
				out = appendRouteTarget(out, method, path.Value, target, mws, false)
			} else if i+1 < len(parts) {
				out = append(out, compiledRouteEntry{method: method, path: path.Value, controller: parts[0],
					action: parts[i+1], middlewares: append([]string(nil), mws...)})
			}
		}
	}
	return out
}

// Environment files are runtime inputs. They stay external even if
// a project keeps copies under a public asset directory.
func runtimeEnvironmentFile(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "env.joss", "joss.env", "env.enc", "env.json", ".env":
		return true
	}
	return strings.HasPrefix(name, ".env.")
}

// synthesizeEmbeddedAssetsFunction walks static asset directories (such as public/ and assets/)
// and synthesizes the native IR function `__joss_get_embedded_asset(path: string): string`
// which serves only public assets from the standalone binary.
func (l *Lowerer) synthesizeEmbeddedAssetsFunction() error {
	if l.prog.Functions["__joss_get_embedded_asset"] != nil {
		return nil
	}

	type assetEntry struct {
		aliases []string
		content string
	}

	var assets []assetEntry
	ignoredDirs := map[string]bool{
		".git": true, ".vscode": true, ".idea": true, "build": true, "dist": true,
		"vendor": true, "node_modules": true, ".gemini": true, ".codex": true,
		".agents": true, ".github": true, "tests": true, "test": true,
	}

	staticExts := map[string]bool{
		".css": true, ".js": true, ".json": true, ".svg": true, ".png": true,
		".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true,
		".woff": true, ".woff2": true, ".ttf": true, ".txt": true, ".xml": true,
		".md": true, ".html": true,
	}

	isHotReloadDev := strings.TrimSpace(os.Getenv("JOSS_HOT_RELOAD_URL")) != ""
	if !isHotReloadDev {
		searchRoots := []string{"public", "assets"}
		for _, root := range searchRoots {
			if _, err := os.Stat(root); err != nil {
				continue
			}
			_ = filepath.Walk(root, func(path string, fi os.FileInfo, walkErr error) error {
				if walkErr != nil || fi == nil || fi.IsDir() || !fi.Mode().IsRegular() || runtimeEnvironmentFile(fi.Name()) {
					return nil
				}
				slashPath := filepath.ToSlash(path)
				parts := strings.Split(slashPath, "/")
				if len(parts) > 0 && ignoredDirs[parts[0]] {
					return nil
				}
				ext := strings.ToLower(filepath.Ext(path))
				if !staticExts[ext] || fi.Size() > 2<<20 {
					return nil
				}
				// Handle ephemeral compiled CSS under assets/.joss_cache/css/*.css
				if strings.HasPrefix(slashPath, "assets/.joss_cache/css/") && ext == ".css" {
					contentBytes, err := os.ReadFile(path)
					if err != nil {
						return nil
					}
					relCSS := strings.TrimPrefix(slashPath, "assets/.joss_cache/css/")
					canonical := "assets/css/" + relCSS
					assets = append(assets, assetEntry{
						aliases: []string{canonical, "/" + canonical},
						content: string(contentBytes),
					})
					return nil
				}
				// Never embed other ephemeral cache files (e.g., dev view chunks)
				if strings.Contains(slashPath, "/.joss_cache/") || strings.HasPrefix(slashPath, ".joss_cache/") {
					return nil
				}
				contentBytes, err := os.ReadFile(path)
				if err != nil {
					return nil
				}
				var aliases []string
				if root == "public" {
					// public/ maps directly to the web root "/" without a /public/ prefix.
					withoutRoot := strings.TrimPrefix(slashPath, "public/")
					if withoutRoot != "" && withoutRoot != slashPath {
						aliases = []string{withoutRoot, "/" + withoutRoot}
					}
				} else {
					// assets/ is served under /assets/...
					aliases = []string{slashPath, "/" + slashPath}
				}
				if len(aliases) > 0 {
					assets = append(assets, assetEntry{
						aliases: aliases,
						content: string(contentBytes),
					})
				}
				return nil
			})
		}
	}

	// A program with an empty asset table still needs the ordinary
	// lookup miss when it calls the resolver. Never synthesize it just
	// because a directory contains private configuration files.
	if len(assets) == 0 && !l.callsAssetResolver() {
		return nil
	}

	fn := NewFunction("__joss_get_embedded_asset", TypeString)
	pathParam := fn.AddParam("path", TypeString)
	curr := fn.EntryBlock

	for idx, a := range assets {
		matchBlk := fn.NewBlock(fmt.Sprintf("asset_match_%d", idx))
		if strings.IndexByte(a.content, 0) >= 0 {
			bytesTmp := fn.NewTemp(TypeString, fmt.Sprintf("asset_bytes_%d", idx))
			matchBlk.AddInstruction(&CallRuntimeInst{
				Func: "joss_bytes_new",
				Args: []Value{
					NewConstString(a.content),
					NewConstInt(int64(len(a.content)), TypeI64),
				},
				Dest: bytesTmp,
			})
			matchBlk.SetTerminator(&ReturnTerminator{Val: bytesTmp})
		} else {
			matchBlk.SetTerminator(&ReturnTerminator{Val: NewConstString(a.content)})
		}

		for subIdx, alias := range a.aliases {
			nextBlk := fn.NewBlock(fmt.Sprintf("asset_next_%d_%d", idx, subIdx))
			cmpTemp := fn.NewTemp(TypeBool, fmt.Sprintf("acmp_%d_%d", idx, subIdx))
			curr.AddInstruction(&CompareInst{
				Op:    OpCmpEq,
				Dest:  cmpTemp,
				Left:  pathParam,
				Right: NewConstString(alias),
			})
			curr.SetTerminator(&BranchTerminator{
				Cond:       cmpTemp,
				TrueBlock:  matchBlk,
				FalseBlock: nextBlk,
			})
			curr = nextBlk
		}
	}

	curr.SetTerminator(&ReturnTerminator{Val: NewConstString("")})
	l.prog.AddFunction(fn)
	return nil
}

func (l *Lowerer) callsAssetResolver() bool {
	const name = "__joss_get_embedded_asset"
	var calls func([]*BasicBlock) bool
	calls = func(blocks []*BasicBlock) bool {
		for _, block := range blocks {
			for _, inst := range block.Instructions {
				switch c := inst.(type) {
				case *CallInst:
					if c.Callee == name {
						return true
					}
				case *CallBuiltinInst:
					if c.BuiltinID == name {
						return true
					}
				case *TryCatchInst:
					if calls(c.TryBlocks) || calls(c.CatchBlocks) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, fn := range l.prog.Functions {
		if calls(fn.Blocks) {
			return true
		}
	}
	return false
}

type pluginCallableDecl struct {
	pluginName       string
	unitPath         string
	unitWasProcessed bool
	aliases          []string
	rawIRName        string
	actualIRName     string
	method           *parser.MethodStatement
	classStmt        *parser.ClassStatement
	className        string
	isStatic         bool
	requiresCtorArgs bool
	ctorMethod       *parser.MethodStatement
}

type pluginCallUsage struct {
	hasPluginCall   bool
	dynamicAll      bool
	dynamicPlugin   map[string]bool
	targetedPlugins map[string]bool
	targetedSymbols map[string]map[string]bool
}

func extractPluginNameFromPath(rawPath string) (string, bool) {
	norm := strings.ReplaceAll(rawPath, "\\", "/")
	if !strings.HasPrefix(norm, "<plugin:") {
		return "", false
	}
	rest := strings.TrimPrefix(norm, "<plugin:")
	if slash := strings.Index(rest, "/"); slash != -1 {
		name := strings.TrimSpace(rest[:slash])
		return name, name != ""
	}
	name := strings.TrimSpace(strings.TrimSuffix(rest, ">"))
	return name, name != ""
}

func sanitizePluginIRIdent(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "plugin"
	}
	return b.String()
}

func isPluginDispatchCallee(callee string) bool {
	switch callee {
	case "Plugin_call", "Plugin_stream", "Plugin_load",
		"__joss_host_Plugin_call", "__joss_host_Plugin_stream", "__joss_host_Plugin_load":
		return true
	default:
		return false
	}
}

func (l *Lowerer) collectDeclaredPluginIRFunctions() map[string]bool {
	out := make(map[string]bool)
	if l.prep == nil || l.prog == nil {
		return out
	}
	recordIfPresent := func(name string) {
		if name != "" && l.prog.Functions[name] != nil {
			out[name] = true
		}
	}
	for _, unit := range l.prep.Units {
		pluginName, isPlugin := extractPluginNameFromPath(unit.Path)
		if !isPlugin || unit.Program == nil {
			continue
		}
		prefix := "__joss_plugin_" + sanitizePluginIRIdent(pluginName) + "_"
		for _, stmt := range unit.Program.Statements {
			switch s := stmt.(type) {
			case *parser.MethodStatement:
				if s.Name != nil {
					recordIfPresent(s.Name.Value)
					recordIfPresent(prefix + s.Name.Value)
				}
			case *parser.ClassStatement:
				if s.Name == nil || s.Body == nil {
					continue
				}
				for _, member := range s.Body.Statements {
					if m, ok := member.(*parser.MethodStatement); ok && m.Name != nil {
						irName := s.Name.Value + "_" + m.Name.Value
						recordIfPresent(irName)
						recordIfPresent(prefix + irName)
					} else if initStmt, ok := member.(*parser.InitStatement); ok {
						mName := "Init"
						if initStmt.Name != nil && initStmt.Name.Value != "" {
							mName = initStmt.Name.Value
						}
						irName := s.Name.Value + "_" + mName
						recordIfPresent(irName)
						recordIfPresent(prefix + irName)
					}
				}
			}
		}
	}
	return out
}

func (l *Lowerer) detectPluginCallUsage() pluginCallUsage {
	usage := pluginCallUsage{
		dynamicPlugin:   make(map[string]bool),
		targetedPlugins: make(map[string]bool),
		targetedSymbols: make(map[string]map[string]bool),
	}
	if l.reachGraph != nil && len(l.reachGraph.LivePluginSymbols) > 0 {
		usage.hasPluginCall = true
		for pName, syms := range l.reachGraph.LivePluginSymbols {
			usage.targetedPlugins[pName] = true
			if usage.targetedSymbols[pName] == nil {
				usage.targetedSymbols[pName] = make(map[string]bool)
			}
			for sym := range syms {
				usage.targetedSymbols[pName][sym] = true
			}
		}
	}
	if l.prog == nil {
		return usage
	}
	recordCallArgs := func(method string, args []Value) {
		usage.hasPluginCall = true
		if method == "load" {
			usage.dynamicAll = true
			return
		}
		if len(args) == 0 {
			usage.dynamicAll = true
			return
		}
		plugLit, okPlug := args[0].(*ConstString)
		if !okPlug || plugLit.Val == "" {
			usage.dynamicAll = true
			return
		}
		pName := plugLit.Val
		usage.targetedPlugins[pName] = true
		if len(args) < 2 {
			usage.dynamicPlugin[pName] = true
			return
		}
		fnLit, okFn := args[1].(*ConstString)
		if !okFn || fnLit.Val == "" {
			usage.dynamicPlugin[pName] = true
			return
		}
		if usage.targetedSymbols[pName] == nil {
			usage.targetedSymbols[pName] = make(map[string]bool)
		}
		usage.targetedSymbols[pName][fnLit.Val] = true
	}

	var scanBlocks func([]*BasicBlock)
	scanBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *CallHostServiceInst:
					if i.ClassName == "Plugin" && (i.MethodName == "call" || i.MethodName == "stream" || i.MethodName == "load") {
						recordCallArgs(i.MethodName, i.Args)
					}
				case *CallInst:
					if isPluginDispatchCallee(i.Callee) {
						method := "call"
						if strings.HasSuffix(i.Callee, "_load") {
							method = "load"
						} else if strings.HasSuffix(i.Callee, "_stream") {
							method = "stream"
						}
						recordCallArgs(method, i.Args)
					}
				case *TryCatchInst:
					scanBlocks(i.TryBlocks)
					scanBlocks(i.CatchBlocks)
				}
			}
		}
	}

	fnNames := make([]string, 0, len(l.prog.Functions))
	for fnName := range l.prog.Functions {
		fnNames = append(fnNames, fnName)
	}
	sort.Strings(fnNames)
	for _, fnName := range fnNames {
		if fn := l.prog.Functions[fnName]; fn != nil {
			scanBlocks(fn.Blocks)
		}
	}
	return usage
}

func pluginClassConstructorInfo(cs *parser.ClassStatement) (bool, *parser.MethodStatement) {
	if cs == nil || cs.Body == nil {
		return false, nil
	}
	requiresCtorArgs := false
	var ctor *parser.MethodStatement
	for _, member := range cs.Body.Statements {
		switch m := member.(type) {
		case *parser.InitStatement:
			req := 0
			for _, p := range m.Parameters {
				if p != nil && p.DefaultValue == nil {
					req++
				}
			}
			if req > 0 {
				requiresCtorArgs = true
			}
			mName := "Init"
			if m.Name != nil && m.Name.Value != "" {
				mName = m.Name.Value
			}
			if ctor == nil {
				ctor = &parser.MethodStatement{
					Token:      m.Token,
					Name:       &parser.Identifier{Value: mName},
					Parameters: m.Parameters,
					Body:       m.Body,
					ReturnType: parser.Token{Literal: "void"},
				}
			}
		case *parser.MethodStatement:
			if m.Name == nil || (m.Name.Value != "Init" && m.Name.Value != "constructor") {
				continue
			}
			req := 0
			for _, p := range m.Parameters {
				if p != nil && p.DefaultValue == nil {
					req++
				}
			}
			if req > 0 {
				requiresCtorArgs = true
			}
			if ctor == nil && m.Body != nil {
				ctor = m
			}
		}
	}
	return requiresCtorArgs, ctor
}

func (l *Lowerer) collectPluginDeclarations() []*pluginCallableDecl {
	if l.prep == nil {
		return nil
	}
	var decls []*pluginCallableDecl
	seenAliasPerPlugin := make(map[string]map[string]bool)

	for _, unit := range l.prep.Units {
		pluginName, isPlugin := extractPluginNameFromPath(unit.Path)
		if !isPlugin || unit.Program == nil {
			continue
		}
		if seenAliasPerPlugin[pluginName] == nil {
			seenAliasPerPlugin[pluginName] = make(map[string]bool)
		}
		unitProcessed := l.reachGraph == nil || l.reachGraph.IsFileReachable(unit.Path)

		// Collect top-level functions first so short-name aliases prefer them over class methods.
		for _, stmt := range unit.Program.Statements {
			m, ok := stmt.(*parser.MethodStatement)
			if !ok || m.Name == nil || m.IsAbstract || m.Body == nil {
				continue
			}
			fnName := m.Name.Value
			seenAliasPerPlugin[pluginName][fnName] = true
			decls = append(decls, &pluginCallableDecl{
				pluginName:       pluginName,
				unitPath:         unit.Path,
				unitWasProcessed: unitProcessed,
				aliases:          []string{fnName},
				rawIRName:        fnName,
				method:           m,
			})
		}

		for _, stmt := range unit.Program.Statements {
			cs, ok := stmt.(*parser.ClassStatement)
			if !ok || cs.Name == nil || cs.Body == nil {
				continue
			}
			requiresCtorArgs, ctorMethod := pluginClassConstructorInfo(cs)
			for _, member := range cs.Body.Statements {
				m, ok := member.(*parser.MethodStatement)
				if !ok || m.Name == nil || m.IsAbstract || m.Body == nil {
					continue
				}
				if m.Name.Value == "Init" || m.Name.Value == "constructor" {
					continue
				}
				qualAlias := cs.Name.Value + "::" + m.Name.Value
				aliases := []string{qualAlias}
				if !seenAliasPerPlugin[pluginName][m.Name.Value] {
					seenAliasPerPlugin[pluginName][m.Name.Value] = true
					aliases = append(aliases, m.Name.Value)
				}
				seenAliasPerPlugin[pluginName][qualAlias] = true
				decls = append(decls, &pluginCallableDecl{
					pluginName:       pluginName,
					unitPath:         unit.Path,
					unitWasProcessed: unitProcessed,
					aliases:          aliases,
					rawIRName:        cs.Name.Value + "_" + m.Name.Value,
					method:           m,
					classStmt:        cs,
					className:        cs.Name.Value,
					isStatic:         m.IsStatic,
					requiresCtorArgs: requiresCtorArgs,
					ctorMethod:       ctorMethod,
				})
			}
		}
	}
	return decls
}

func (l *Lowerer) lowerPluginDeclSafely(decl *pluginCallableDecl, forceUnique bool) (string, error) {
	if decl == nil || decl.method == nil {
		return "", nil
	}
	if !forceUnique && decl.actualIRName != "" && l.prog.Functions[decl.actualIRName] != nil {
		return decl.actualIRName, nil
	}
	if !forceUnique && decl.unitWasProcessed && l.prog.Functions[decl.rawIRName] != nil {
		decl.actualIRName = decl.rawIRName
		return decl.rawIRName, nil
	}

	savedFn := l.currentFn
	savedBlock := l.currBlock
	savedLocals := l.varLocals
	savedLoops := l.loopStack
	defer func() {
		l.currentFn = savedFn
		l.currBlock = savedBlock
		l.varLocals = savedLocals
		l.loopStack = savedLoops
	}()

	existing := l.prog.Functions[decl.rawIRName]
	var err error
	if decl.className != "" {
		err = l.lowerClassMethod(decl.className, decl.method)
	} else {
		err = l.lowerMethod(decl.method)
	}
	if err != nil {
		if existing != nil {
			l.prog.Functions[decl.rawIRName] = existing
		}
		return "", err
	}

	lowered := l.prog.Functions[decl.rawIRName]
	if lowered == nil {
		return "", nil
	}
	if existing != nil {
		// Avoid overwriting an existing function/native owner from another unit or plugin.
		l.prog.Functions[decl.rawIRName] = existing
		uniqueName := "__joss_plugin_" + sanitizePluginIRIdent(decl.pluginName) + "_" + decl.rawIRName
		lowered.Name = uniqueName
		l.prog.Functions[uniqueName] = lowered
		decl.actualIRName = uniqueName
		return uniqueName, nil
	}
	decl.actualIRName = decl.rawIRName
	return decl.rawIRName, nil
}

func (l *Lowerer) collectSameUnitPluginCallees(fn *Function) ([]string, []string) {
	if fn == nil {
		return nil, nil
	}
	var callees []string
	var ctors []string
	var scan func([]*BasicBlock)
	scan = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *CallInst:
					callees = append(callees, i.Callee)
					for _, arg := range i.Args {
						if fp, ok := arg.(*ConstFnPtr); ok {
							callees = append(callees, fp.FnName)
						}
					}
				case *CallHostServiceInst:
					callees = append(callees, i.ClassName+"_"+i.MethodName)
				case *NewObjectInst:
					ctors = append(ctors, i.ClassName+"_Init", i.ClassName+"_constructor")
				case *TryCatchInst:
					scan(i.TryBlocks)
					scan(i.CatchBlocks)
				}
			}
		}
	}
	scan(fn.Blocks)
	return callees, ctors
}

func declMatchesPluginUsage(decl *pluginCallableDecl, usage pluginCallUsage) bool {
	if decl.unitWasProcessed && decl.rawIRName != "" {
		// Already lowered directly by LowerProgram (e.g. direct call or reachGraph == nil).
		return true
	}
	if !usage.hasPluginCall || usage.dynamicAll {
		return true
	}
	if !usage.targetedPlugins[decl.pluginName] {
		return false
	}
	if usage.dynamicPlugin[decl.pluginName] {
		return true
	}
	syms := usage.targetedSymbols[decl.pluginName]
	for _, alias := range decl.aliases {
		if syms[alias] {
			return true
		}
	}
	if syms[decl.rawIRName] {
		return true
	}
	if decl.method != nil && decl.method.Name != nil && syms[decl.method.Name.Value] {
		return true
	}
	return false
}

// synthesizePluginDispatchFunction lowers reachable plugin entrypoints from
// `<plugin:...>` units, synthesizes `__joss_plugin_dispatch(plugin, fn, args)`
// compatible with `JossPluginDispatchFn` in `runtime/native/joss_web_rt.c`, and
// registers it at the start of `main` and `__joss_http_dispatch`.
func (l *Lowerer) synthesizePluginDispatchFunction() error {
	if l.prog == nil || l.prog.Functions["__joss_plugin_dispatch"] != nil {
		return nil
	}

	usage := l.detectPluginCallUsage()
	allDecls := l.collectPluginDeclarations()
	if len(allDecls) == 0 && !usage.hasPluginCall {
		return nil
	}

	// Index declarations by unitPath + rawIRName for transitive closure lowering.
	byUnitAndRaw := make(map[string]map[string]*pluginCallableDecl)
	ctorsByUnitAndName := make(map[string]map[string]*pluginCallableDecl)
	for _, d := range allDecls {
		if byUnitAndRaw[d.unitPath] == nil {
			byUnitAndRaw[d.unitPath] = make(map[string]*pluginCallableDecl)
		}
		byUnitAndRaw[d.unitPath][d.rawIRName] = d
		if d.className != "" && d.ctorMethod != nil {
			if ctorsByUnitAndName[d.unitPath] == nil {
				ctorsByUnitAndName[d.unitPath] = make(map[string]*pluginCallableDecl)
			}
			ctorRaw := d.className + "_" + d.ctorMethod.Name.Value
			if ctorsByUnitAndName[d.unitPath][ctorRaw] == nil {
				ctorsByUnitAndName[d.unitPath][ctorRaw] = &pluginCallableDecl{
					pluginName:       d.pluginName,
					unitPath:         d.unitPath,
					unitWasProcessed: d.unitWasProcessed,
					rawIRName:        ctorRaw,
					method:           d.ctorMethod,
					classStmt:        d.classStmt,
					className:        d.className,
				}
			}
		}
	}

	var dispatchDecls []*pluginCallableDecl
	loweredQueue := make([]*pluginCallableDecl, 0)
	queued := make(map[*pluginCallableDecl]bool)

	enqueueDecl := func(d *pluginCallableDecl) {
		if d == nil || queued[d] {
			return
		}
		queued[d] = true
		loweredQueue = append(loweredQueue, d)
	}

	for _, d := range allDecls {
		if declMatchesPluginUsage(d, usage) || (d.unitWasProcessed && l.prog.Functions[d.rawIRName] != nil) {
			if d.className != "" && !d.isStatic && d.requiresCtorArgs {
				continue
			}
			dispatchDecls = append(dispatchDecls, d)
			enqueueDecl(d)
			if d.className != "" && !d.isStatic && d.ctorMethod != nil && !d.requiresCtorArgs {
				if ctors := ctorsByUnitAndName[d.unitPath]; ctors != nil {
					enqueueDecl(ctors[d.className+"_"+d.ctorMethod.Name.Value])
				}
			}
		}
	}

	if len(dispatchDecls) == 0 && !usage.hasPluginCall {
		return nil
	}

	// Lower selected plugin declarations and their transitive callees within each plugin unit.
	for head := 0; head < len(loweredQueue); head++ {
		d := loweredQueue[head]
		irName, err := l.lowerPluginDeclSafely(d, false)
		if err != nil {
			return err
		}
		if irName == "" {
			continue
		}
		fn := l.prog.Functions[irName]
		callees, ctorNames := l.collectSameUnitPluginCallees(fn)
		unitMap := byUnitAndRaw[d.unitPath]
		ctorMap := ctorsByUnitAndName[d.unitPath]
		for _, cName := range callees {
			if targetDecl := unitMap[cName]; targetDecl != nil {
				enqueueDecl(targetDecl)
			}
		}
		for _, cName := range ctorNames {
			if ctorDecl := ctorMap[cName]; ctorDecl != nil {
				enqueueDecl(ctorDecl)
			}
		}
	}

	fn := NewFunction("__joss_plugin_dispatch", TypeMixed)
	pluginParam := fn.AddParam("plugin", TypeString)
	fnParam := fn.AddParam("fn", TypeString)
	argsParam := fn.AddParam("args", ArrayType(TypeMixed))

	curr := fn.EntryBlock

	for idx, d := range dispatchDecls {
		irFnName := d.actualIRName
		if irFnName == "" {
			irFnName = d.rawIRName
		}
		targetFn := l.prog.Functions[irFnName]
		if targetFn == nil {
			continue
		}
		if d.className != "" && !d.isStatic && d.requiresCtorArgs {
			continue
		}

		plugCmp := fn.NewTemp(TypeBool, fmt.Sprintf("pcmp_%d", idx))
		curr.AddInstruction(&CompareInst{
			Op:    OpCmpEq,
			Dest:  plugCmp,
			Left:  pluginParam,
			Right: NewConstString(d.pluginName),
		})

		var fnMatch Value
		for aIdx, alias := range d.aliases {
			fc := fn.NewTemp(TypeBool, fmt.Sprintf("fcmp_%d_%d", idx, aIdx))
			curr.AddInstruction(&CompareInst{
				Op:    OpCmpEq,
				Dest:  fc,
				Left:  fnParam,
				Right: NewConstString(alias),
			})
			if fnMatch == nil {
				fnMatch = fc
			} else {
				orTmp := fn.NewTemp(TypeBool, fmt.Sprintf("for_%d_%d", idx, aIdx))
				curr.AddInstruction(&BinaryInst{
					Op:    OpOr,
					Dest:  orTmp,
					Left:  fnMatch,
					Right: fc,
				})
				fnMatch = orTmp
			}
		}
		if fnMatch == nil {
			continue
		}

		bothCmp := fn.NewTemp(TypeBool, fmt.Sprintf("pfcmp_%d", idx))
		curr.AddInstruction(&BinaryInst{
			Op:    OpAnd,
			Dest:  bothCmp,
			Left:  plugCmp,
			Right: fnMatch,
		})

		matchBlk := fn.NewBlock(fmt.Sprintf("plugin_match_%d", idx))
		nextBlk := fn.NewBlock(fmt.Sprintf("plugin_next_%d", idx))
		curr.SetTerminator(&BranchTerminator{
			Cond:       bothCmp,
			TrueBlock:  matchBlk,
			FalseBlock: nextBlk,
		})

		var callArgs []Value
		paramStartIdx := 0
		if d.className != "" && !d.isStatic && len(targetFn.Params) > 0 &&
			(targetFn.Params[0].Name == "this" || targetFn.Params[0].Name == "$this") {
			objType := PtrType(StructType(d.className, nil))
			objTemp := fn.NewTemp(objType, fmt.Sprintf("pobj_%d", idx))
			matchBlk.AddInstruction(&NewObjectInst{
				Dest:      objTemp,
				ClassName: d.className,
			})
			l.emitPluginDefaultFields(matchBlk, objTemp, d.classStmt)
			if d.ctorMethod != nil {
				ctorKey := d.className + "_" + d.ctorMethod.Name.Value
				ctorIR := ctorKey
				if ctorDecl := ctorsByUnitAndName[d.unitPath][ctorKey]; ctorDecl != nil && ctorDecl.actualIRName != "" {
					ctorIR = ctorDecl.actualIRName
				}
				if ctorFn := l.prog.Functions[ctorIR]; ctorFn != nil && len(ctorFn.Params) <= 1 {
					var ctorArgs []Value
					if len(ctorFn.Params) == 1 {
						ctorArgs = []Value{objTemp}
					}
					matchBlk.AddInstruction(&CallInst{
						Callee: ctorIR,
						Args:   ctorArgs,
					})
				}
			}
			callArgs = append(callArgs, objTemp)
			paramStartIdx = 1
		}

		execBlk := matchBlk
		for pIdx := paramStartIdx; pIdx < len(targetFn.Params); pIdx++ {
			argIdx := pIdx - paramStartIdx
			paramType := targetFn.Params[pIdx].Type()
			var defVal Value
			if pIdx < len(targetFn.DefaultArgs) {
				defVal = targetFn.DefaultArgs[pIdx]
			}
			argVal, nextExecBlk := l.emitUnpackPluginDispatchArg(fn, execBlk, argsParam, idx, argIdx, paramType, defVal)
			execBlk = nextExecBlk
			callArgs = append(callArgs, argVal)
		}

		if targetFn.ReturnType.Kind == TypeKindVoid {
			execBlk.AddInstruction(&CallInst{
				Callee: irFnName,
				Args:   callArgs,
			})
			execBlk.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeMixed)})
		} else {
			resTemp := fn.NewTemp(targetFn.ReturnType, fmt.Sprintf("pres_%d", idx))
			execBlk.AddInstruction(&CallInst{
				Dest:   resTemp,
				Callee: irFnName,
				Args:   callArgs,
			})
			execBlk.SetTerminator(&ReturnTerminator{Val: resTemp})
		}

		curr = nextBlk
	}

	curr.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeMixed)})
	l.prog.AddFunction(fn)

	for _, entryName := range []string{"main", "__joss_http_dispatch"} {
		if entryFn := l.prog.Functions[entryName]; entryFn != nil && entryFn.EntryBlock != nil {
			regInst := &CallRuntimeInst{
				Func: "joss_register_plugin_dispatcher",
				Args: []Value{NewConstFnPtr("__joss_plugin_dispatch", PtrType(TypeVoid))},
			}
			entryFn.EntryBlock.Instructions = append([]Instruction{regInst}, entryFn.EntryBlock.Instructions...)
		}
	}
	return nil
}

func (l *Lowerer) emitPluginDefaultFields(blk *BasicBlock, objTemp Value, cs *parser.ClassStatement) {
	if blk == nil || cs == nil || cs.Body == nil {
		return
	}
	for _, member := range cs.Body.Statements {
		letStmt, ok := member.(*parser.LetStatement)
		if !ok || letStmt.IsStatic || letStmt.Name == nil || letStmt.Value == nil {
			continue
		}
		propType := l.mapType(letStmt.Token.Literal)
		val := l.lowerConstantDefault(letStmt.Value, propType)
		if val != nil && !isZeroInitConstant(val) {
			blk.AddInstruction(&StoreFieldInst{
				Val:       val,
				Obj:       objTemp,
				FieldName: cleanVarName(letStmt.Name.Value),
			})
		}
	}
}

func hasNonZeroPluginDefault(defVal Value) bool {
	if defVal == nil || isZeroInitConstant(defVal) {
		return false
	}
	if cs, ok := defVal.(*ConstString); ok && cs.Val == "" {
		return false
	}
	return true
}

func (l *Lowerer) emitUnpackPluginDispatchArg(fn *Function, blk *BasicBlock, argsParam Value, branchIdx, argIdx int, paramType Type, defVal Value) (Value, *BasicBlock) {
	extractArg := func(targetBlk *BasicBlock) Value {
		if paramType.Kind == TypeKindString {
			argStr := fn.NewTemp(TypeString, fmt.Sprintf("parg_%d_%d", branchIdx, argIdx))
			targetBlk.AddInstruction(&ArrayGetInst{
				Dest:  argStr,
				Array: argsParam,
				Index: NewConstInt(int64(argIdx), TypeI64),
			})
			return argStr
		}
		raw := fn.NewTemp(TypeI64, fmt.Sprintf("parg_raw_%d_%d", branchIdx, argIdx))
		targetBlk.AddInstruction(&ArrayGetInst{
			Dest:  raw,
			Array: argsParam,
			Index: NewConstInt(int64(argIdx), TypeI64),
		})
		if paramType.Kind == TypeKindMixed {
			return raw
		}
		typedVal := fn.NewTemp(paramType, fmt.Sprintf("parg_%d_%d", branchIdx, argIdx))
		targetBlk.AddInstruction(&UnboxValueInst{
			Dest: typedVal,
			Val:  raw,
		})
		return typedVal
	}

	if !hasNonZeroPluginDefault(defVal) {
		return extractArg(blk), blk
	}

	argPtr := fn.NewTemp(PtrType(paramType), fmt.Sprintf("parg_ptr_%d_%d", branchIdx, argIdx))
	fn.EntryBlock.Instructions = append([]Instruction{&AllocaInst{Dest: argPtr, AllocType: paramType}}, fn.EntryBlock.Instructions...)

	lenTmp := fn.NewTemp(TypeI64, fmt.Sprintf("pargs_len_%d_%d", branchIdx, argIdx))
	blk.AddInstruction(&CallRuntimeInst{
		Dest: lenTmp,
		Func: "joss_arr_len",
		Args: []Value{argsParam},
	})
	hasArg := fn.NewTemp(TypeBool, fmt.Sprintf("phas_arg_%d_%d", branchIdx, argIdx))
	blk.AddInstruction(&CompareInst{
		Op:    OpCmpGt,
		Dest:  hasArg,
		Left:  lenTmp,
		Right: NewConstInt(int64(argIdx), TypeI64),
	})

	haveBlk := fn.NewBlock(fmt.Sprintf("parg_have_%d_%d", branchIdx, argIdx))
	defBlk := fn.NewBlock(fmt.Sprintf("parg_def_%d_%d", branchIdx, argIdx))
	contBlk := fn.NewBlock(fmt.Sprintf("parg_cont_%d_%d", branchIdx, argIdx))
	blk.SetTerminator(&BranchTerminator{
		Cond:       hasArg,
		TrueBlock:  haveBlk,
		FalseBlock: defBlk,
	})

	extracted := extractArg(haveBlk)
	haveBlk.AddInstruction(&StoreInst{Val: extracted, Ptr: argPtr})
	haveBlk.SetTerminator(&JumpTerminator{Target: contBlk})

	defBlk.AddInstruction(&StoreInst{Val: defVal, Ptr: argPtr})
	defBlk.SetTerminator(&JumpTerminator{Target: contBlk})

	loaded := fn.NewTemp(paramType, fmt.Sprintf("parg_val_%d_%d", branchIdx, argIdx))
	contBlk.AddInstruction(&LoadInst{Dest: loaded, Ptr: argPtr})
	return loaded, contBlk
}
