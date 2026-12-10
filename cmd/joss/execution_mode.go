package main

import (
	"fmt"
	"reflect"
	"strings"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
)

func preparedProgramUsesHTTPServer(prepared *semanticanalyzer.PreparedProgram) bool {
	if prepared == nil || prepared.Facts == nil {
		return false
	}
	for _, unit := range prepared.Units {
		// Standard Library definitions include their own Server::start call;
		// only project code that invokes a server selects the HTTP server supervisor.
		if strings.HasPrefix(strings.ReplaceAll(unit.Path, `\`, "/"), "<std/") {
			continue
		}
		if programHasCall(unit.Program, func(call *parser.CallExpression) bool {
			fact, exists := prepared.ResolvedCall(call)
			return exists && isHTTPServerStartTarget(fact.TargetID)
		}) {
			return true
		}
	}
	return false
}

func mayCallHTTPServer(call *parser.CallExpression) bool {
	// The analyzer's method TargetID ends with the parsed member name,
	// including indirect receiver expressions and qualified class names.
	member, ok := call.Function.(*parser.MemberExpression)
	if !ok || member.Property == nil {
		return false
	}
	return isHTTPServerStartTarget("HttpServer::" + member.Property.Value)
}

func programHasCall(program *parser.Program, matches func(*parser.CallExpression) bool) bool {
	if program == nil {
		return false
	}
	seen := make(map[uintptr]struct{})
	var visit func(reflect.Value) bool
	visit = func(value reflect.Value) bool {
		if !value.IsValid() {
			return false
		}
		switch value.Kind() {
		case reflect.Interface:
			if value.IsNil() {
				return false
			}
			return visit(value.Elem())
		case reflect.Pointer:
			if value.IsNil() {
				return false
			}
			pointer := value.Pointer()
			if _, exists := seen[pointer]; exists {
				return false
			}
			seen[pointer] = struct{}{}
			if call, ok := value.Interface().(*parser.CallExpression); ok && matches(call) {
				return true
			}
			return visit(value.Elem())
		case reflect.Struct:
			for i := 0; i < value.NumField(); i++ {
				if visit(value.Field(i)) {
					return true
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < value.Len(); i++ {
				if visit(value.Index(i)) {
					return true
				}
			}
		case reflect.Map:
			iter := value.MapRange()
			for iter.Next() {
				if visit(iter.Value()) {
					return true
				}
			}
		}
		return false
	}
	return visit(reflect.ValueOf(program))
}

func isHTTPServerStartTarget(target string) bool {
	return target == "Server::start" || target == "HttpServer::start" || target == "HttpServer::run" ||
		strings.HasSuffix(target, ":Server::start") || strings.HasSuffix(target, ":HttpServer::start") || strings.HasSuffix(target, ":HttpServer::run")
}

// sanitizeNativeExecutionArgs strips optional --native (no-op) and rejects
// retired interpreted/Go execution flags with JOSS-EXEC-001.
func sanitizeNativeExecutionArgs(args []string) ([]string, error) {
	filtered := make([]string, 0, len(args))
	for _, arg := range args {
		if strings.EqualFold(arg, "--native") {
			continue
		}
		if strings.EqualFold(arg, "--anterior") ||
			strings.EqualFold(arg, "--go") ||
			strings.EqualFold(arg, "--interpret") ||
			strings.EqualFold(arg, "--interpreter") {
			return nil, fmt.Errorf("JOSS-EXEC-001: el modo interpretado/Go fue eliminado permanentemente; Joss ejecuta exclusivamente mediante JIT o AOT nativo (flag no soportado: %s)", arg)
		}
		filtered = append(filtered, arg)
	}
	return filtered, nil
}

func isNativeCapabilityGap(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "JOSS-NATIVE-001") || strings.Contains(message, "capacidades AOT no disponibles")
}
