package native

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
)

// ValidateAOTCapabilities performs the same capability check as the native
// emitter without producing an artifact. The CLI uses it before optional
// project preparation that can touch external services, so unsupported AOT
// features fail before those side effects occur.
func ValidateAOTCapabilities(program *ir.Program, target Target) error {
	return ValidateAOTCapabilitiesForBackend(program, target, BackendNative)
}

// ValidateAOTCapabilitiesForBackend validates AOT capabilities for a specific
// backend kind.
func ValidateAOTCapabilitiesForBackend(program *ir.Program, target Target, backend BackendKind) error {
	if target.OS == "" {
		target = HostTarget()
	}
	if program == nil {
		return fmt.Errorf("backend nativo: programa IR nulo")
	}
	linked, err := linkImageLibraries(program, target)
	if err != nil {
		return err
	}
	return validateSharedBackendCapabilitiesForBackend(linked, target, false, backend)
}

func isDatabaseHostBridgeRuntime(name string) bool {
	switch name {
	case "__joss_db_is_connected", "__joss_db_query", "__joss_db_execute":
		return true
	default:
		return false
	}
}

func validateSharedBackendCapabilities(program *ir.Program, target Target, jitMode bool) error {
	return validateSharedBackendCapabilitiesForBackend(program, target, jitMode, BackendNative)
}

// validateSharedBackendCapabilitiesForBackend reports runtime capabilities that do not
// have a native implementation for this execution sink. It is shared by both
// ISA emitters so an unsupported feature fails before relocation or loading.
func validateSharedBackendCapabilitiesForBackend(program *ir.Program, target Target, jitMode bool, backend BackendKind) error {
	if program == nil {
		return fmt.Errorf("backend nativo: programa IR nulo")
	}
	var gaps []string
	seen := make(map[string]bool)
	report := func(name string) {
		if !seen[name] {
			seen[name] = true
			gaps = append(gaps, name)
		}
	}
	checkDatabaseCall := func(name string) {
		if !isDatabaseHostBridgeRuntime(name) {
			return
		}
		if hasProgramFunction(program, name) {
			return
		}
		if jitMode && jit.SupportsInProcessHostBridge() && jit.HasHostBridgeHandler(name) {
			return
		}
		report("database runtime " + name + " (no native implementation or available JIT callback)")
	}
	checkHostService := func(className, methodName string) {
		if hasJossHostServiceImplementation(program, className, methodName) || hasProgramFunction(program, className+"_"+methodName) || isSupportedHostService(target, className, methodName) {
			return
		}
		service := className + "::" + methodName
		if jitMode && jit.SupportsInProcessHostBridge() && jit.HasHostBridgeHandler(service) {
			return
		}
		report("host service " + service + " (no Joss implementation or native platform ABI)")
	}
	checkProductShim := func(name string) {
		if strings.HasPrefix(strings.TrimPrefix(name, "fn_"), "SEO_") {
			method := strings.TrimPrefix(strings.TrimPrefix(name, "fn_"), "SEO_")
			if program.Functions["__joss_host_SEO_"+method] != nil {
				return
			}
		}
		if isProductShimWithoutJossOwner(name) && !hasProgramFunction(program, name) {
			report("product service " + strings.TrimPrefix(name, "fn_") + " (missing Joss implementation; placeholder emission is disabled)")
		}
	}
	// HTTP helpers are ordinary linked Joss calls on every architecture.
	// A remaining raw builtin would otherwise reach an undefined ABI.
	checkBuiltinOwner := func(name string) {
		clean := strings.TrimPrefix(name, "fn_")
		switch clean {
		case "__joss_zip_extract", "joss_zip_extract":
			if !hasProgramFunction(program, clean) {
				report("Zip::extract (native archive extraction is unavailable)")
			}
		case "file_get_contents", "__joss_file_get_bytes", "env", "mkdir", "is_dir", "is_file", "file_exists":
			if !hasProgramFunction(program, clean) {
				report(clean + " (missing Joss implementation)")
			}
		case "redirect", "response", "json", "session":
			if !hasProgramFunction(program, clean) {
				report("HTTP helper " + clean + " (missing Joss implementation)")
			}
		}
	}
	// Rendering is verified in the linked executable on Linux ARM64.
	if jitMode && target.OS == "linux" && target.Arch == "arm64" && hasProgramFunction(program, "Markdown_toHtml") {
		report("Markdown rendering on Linux ARM64 requires a linked native executable")
	}
	checkTargetBuiltin := func(name string) {
		clean := strings.TrimPrefix(name, "fn_")
		if jitMode && target.OS != "windows" && (clean == "async" || clean == "await") {
			report("native threads (pthread imports require a linked executable on this host)")
		}
		if target.OS == "windows" && target.Arch == "arm64" {
			switch clean {
			case "__joss_syscall":
				report("builtin __joss_syscall (POSIX syscall ABI is unavailable on Windows ARM64)")
			}
		}
	}
	var scanBlocks func([]*ir.BasicBlock)
	scanBlocks = func(blocks []*ir.BasicBlock) {
		for _, block := range blocks {
			for _, instruction := range block.Instructions {
				switch call := instruction.(type) {
				case *ir.CallBuiltinInst:
					checkTargetBuiltin(call.BuiltinID)
					checkProductShim(call.BuiltinID)
					checkBuiltinOwner(call.BuiltinID)
					if call.BuiltinID == "json_decode" {
						if !hasProgramFunction(program, "__joss_host_JSON_decode") && (!jitMode || !jit.SupportsInProcessHostBridge() || !jit.HasHostBridgeHandler("json_decode")) {
							report("builtin json_decode (native implementation unavailable; JIT host callback unavailable)")
						}
					}
					checkDatabaseCall(call.BuiltinID)
				case *ir.CallRuntimeInst:
					checkTargetBuiltin(call.Func)
					checkDatabaseCall(call.Func)
					checkProductShim(call.Func)
					checkBuiltinOwner(call.Func)
				case *ir.CallInst:
					checkTargetBuiltin(call.Callee)
					checkDatabaseCall(call.Callee)
					checkProductShim(call.Callee)
					checkBuiltinOwner(call.Callee)
					if program.Functions[call.Callee] == nil && isUnimplementedFrameworkTarget("fn_"+call.Callee) {
						report("framework method " + call.Callee + " (missing Joss implementation; placeholder emission is disabled)")
					}
				case *ir.CallHostServiceInst:
					checkProductShim(call.ClassName + "_" + call.MethodName)
					checkHostService(call.ClassName, call.MethodName)
				case *ir.TryCatchInst:
					scanBlocks(call.TryBlocks)
					scanBlocks(call.CatchBlocks)
				}
			}
		}
	}
	for _, function := range program.Functions {
		scanBlocks(function.Blocks)
	}
	if len(gaps) == 0 {
		return nil
	}
	sort.Strings(gaps)
	return fmt.Errorf("%s\n\nConstructos sin implementación nativa: %v", analyzer.FormatCapabilityError(gaps[0]), gaps)
}

// validateWindowsARM64JITCapabilities prevents the Windows ARM64 memory sink
// from running Linux syscall-based runtime helpers. Until their Windows ABI is
// emitted, only arithmetic/control flow and direct Joss function calls are safe.
func validateWindowsARM64JITCapabilities(program *ir.Program) error {
	if program == nil {
		return fmt.Errorf("JIT Windows ARM64: programa IR nulo")
	}
	var gaps []string
	seen := make(map[string]bool)
	report := func(name string) {
		if !seen[name] {
			seen[name] = true
			gaps = append(gaps, name)
		}
	}
	var scan func([]*ir.BasicBlock)
	scan = func(blocks []*ir.BasicBlock) {
		for _, block := range blocks {
			for _, instruction := range block.Instructions {
				switch call := instruction.(type) {
				case *ir.CallBuiltinInst:
					report("builtin " + call.BuiltinID + " (Windows ARM64 JIT runtime primitive is not implemented)")
				case *ir.CallRuntimeInst:
					report("runtime call " + call.Func + " (Windows ARM64 JIT runtime primitive is not implemented)")
				case *ir.CallHostServiceInst:
					report("host service " + call.ClassName + "::" + call.MethodName + " (Windows ARM64 JIT host service is not implemented)")
				case *ir.CallPrimitiveMethodInst:
					report("primitive method " + call.TypeKind + "::" + call.MethodName + " (Windows ARM64 JIT primitive is not implemented)")
				case *ir.CallInst:
					if program.Functions[call.Callee] == nil {
						report("call " + call.Callee + " (no Windows ARM64 JIT implementation)")
					}
				case *ir.CallIndirectInst:
					report("indirect call (Windows ARM64 JIT runtime primitive is not implemented)")
				case *ir.TryCatchInst:
					report("try/catch (Windows ARM64 JIT exception runtime is not implemented)")
					scan(call.TryBlocks)
					scan(call.CatchBlocks)
				case *ir.AllocaInst, *ir.StoreInst, *ir.LoadInst,
					*ir.GlobalLoadInst, *ir.GlobalStoreInst, *ir.MoveInst,
					*ir.BinaryInst, *ir.UnaryInst, *ir.CompareInst:
					// These instructions operate only on stack slots, static data,
					// or registers and do not enter OS-specific runtime helpers.
				default:
					report(fmt.Sprintf("IR instruction %T (Windows ARM64 JIT support is not implemented)", instruction))
				}
			}
		}
	}
	for _, function := range program.Functions {
		scan(function.Blocks)
	}
	if len(gaps) == 0 {
		return nil
	}
	sort.Strings(gaps)
	return fmt.Errorf("%s\n\nConstructos sin implementación JIT para Windows ARM64: %s", analyzer.FormatCapabilityError(gaps[0]), strings.Join(gaps, ", "))
}
