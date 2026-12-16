package native

import (
	"strconv"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

func hasProgramFunction(program *ir.Program, name string) bool {
	if program == nil {
		return false
	}
	name = strings.TrimPrefix(name, "fn_")
	return program.Functions[name] != nil
}

func isProductShimWithoutJossOwner(name string) bool {
	name = strings.TrimPrefix(name, "fn_")
	return strings.HasPrefix(name, "Auth_") ||
		strings.HasPrefix(name, "SEO_") ||
		strings.HasPrefix(name, "Turnstile_") ||
		strings.HasPrefix(name, "Markdown_")
}

func programHasJossHostService(program *ir.Program, className, methodName string) bool {
	if program == nil {
		return false
	}
	for _, name := range []string{className + "_" + methodName, "fn_" + className + "_" + methodName} {
		if program.Functions[name] != nil {
			return true
		}
	}
	return false
}

func hasJossHostServiceImplementation(program *ir.Program, className, methodName string) bool {
	if programHasJossHostService(program, className, methodName) {
		return true
	}
	if program != nil && (program.Functions["__joss_host_"+className+"_"+methodName] != nil || program.Functions["__joss_native_"+className+"_"+methodName] != nil) {
		return true
	}
	// Legacy Server::start delegates to the canonical Pure Joss HTTP server.
	return className == "Server" && methodName == "start" && programHasJossHostService(program, "HttpServer", "start")
}

func jossHostServiceFunctionName(program *ir.Program, className, methodName string) string {
	if program != nil {
		// Older prepared programs can reference the facade without including it.
		// Bind the existing Joss owner directly, without an ISA trampoline.
		if className == "Server" && methodName == "start" && !programHasJossHostService(program, className, methodName) && programHasJossHostService(program, "HttpServer", "start") {
			return "HttpServer_start"
		}
		owner := "__joss_host_" + className + "_" + methodName
		if program.Functions[owner] != nil {
			return owner
		}
		nativeOwner := "__joss_native_" + className + "_" + methodName
		if program.Functions[nativeOwner] != nil {
			return nativeOwner
		}
	}
	return className + "_" + methodName
}

// isUnimplementedFrameworkTarget identifies class-method-shaped framework
// references that have no source or native implementation. They must fail
// capability validation; emitting a pass-through/no-op stub hides missing work.
func isUnimplementedFrameworkTarget(label string) bool {
	return strings.HasPrefix(label, "fn_Router_") ||
		strings.HasPrefix(label, "fn_Schema_") ||
		strings.HasPrefix(label, "fn_Plugin_") ||
		strings.HasPrefix(label, "fn_GranDB_") ||
		strings.HasPrefix(label, "fn_HttpServer_")
}

// The source ABI requires a string port. Older direct IR clients also
// provide integer literals. Normalize them before passing them as pointers.
func hostServiceArguments(call *ir.CallHostServiceInst) []ir.Value {
	if call.ClassName == "Socket" && call.MethodName == "listen" && len(call.Args) == 2 {
		if port, ok := call.Args[1].(*ir.ConstInt); ok {
			return []ir.Value{call.Args[0], ir.NewConstString(strconv.FormatInt(port.Val, 10))}
		}
	}
	return call.Args
}
