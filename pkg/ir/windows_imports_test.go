package ir

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

func TestWindowsImportContracts(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			seen := map[string]int{}
			for _, unit := range std.GetStdlibUnitsForTarget("windows", arch) {
				for _, node := range unit.Program.Statements {
					block, ok := node.(*parser.ExternLibraryStatement)
					if !ok {
						continue
					}
					for _, fn := range block.Functions {
						alias := fn.Name.Value
						if _, ok := windowsImports[alias]; !ok {
							continue
						}
						seen[alias]++
						export, err := externExportName(unit, block, fn)
						if err != nil || export == alias || winImportPrefix+export != alias {
							t.Errorf("%s in %s: export %q, error %v", alias, unit.Path, export, err)
						}
					}
				}
			}
			for alias := range windowsImports {
				if seen[alias] != 1 {
					t.Errorf("expected one private declaration for %s, got %d", alias, seen[alias])
				}
			}
		})
	}
}

// A forged path or damaged signature may not claim a platform import.
// Mutate copies only; the standard library AST is shared between compilations.
func TestWindowsImportRejectsInvalidDeclarations(t *testing.T) {
	for _, unit := range std.GetStdlibUnitsForTarget("windows", "amd64") {
		if unit.Path != socketWindowsEvents {
			continue
		}
		for _, node := range unit.Program.Statements {
			block, ok := node.(*parser.ExternLibraryStatement)
			if !ok {
				continue
			}
			for _, fn := range block.Functions {
				if fn.Name.Value != "__joss_win_CreateEventW" {
					continue
				}
				reject := func(u analyzer.SourceUnit, b parser.ExternLibraryStatement, m parser.MethodStatement) {
					t.Helper()
					if _, err := externExportName(u, &b, &m); err == nil {
						t.Fatal("accepted a forged Windows import")
					}
				}
				cloned := unit
				cloned.Program = &parser.Program{}
				reject(cloned, *block, *fn)
				cloned = unit
				cloned.Path = "app.joss"
				reject(cloned, *block, *fn)
				badLib := *block
				badLib.ABI = "C"
				reject(unit, badLib, *fn)
				badLib = *block
				badLib.LibraryPath = "other.dll"
				reject(unit, badLib, *fn)
				badFn := *fn
				badFn.Visibility = "public"
				reject(unit, *block, badFn)
				badFn = *fn
				badFn.ReturnType.Literal = "string"
				reject(unit, *block, badFn)
				badFn = *fn
				badFn.Parameters = badFn.Parameters[:1]
				reject(unit, *block, badFn)
				for _, kind := range []string{"type", "ref", "default"} {
					badFn = *fn
					badFn.Parameters = append([]*parser.Parameter(nil), fn.Parameters...)
					first := *fn.Parameters[0]
					switch kind {
					case "type":
						first.Type.Literal = "string"
					case "ref":
						first.ByReference = true
					case "default":
						first.DefaultValue = fn.Name
					}
					badFn.Parameters[0] = &first
					reject(unit, *block, badFn)
				}
				return
			}
		}
	}
	t.Fatal("missing private socket event import")
}

// Private Win32 operations must leave ordinary application names
// available. Calls, references and shadowing of private names remain forbidden.
func TestWindowsSocketImportVisibility(t *testing.T) {
	var units []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnitsForTarget("windows", "amd64") {
		switch unit.Path {
		case socketWindowsEvents, socketTLSWindows, socketTLSSource, "<std/sys/win32.joss>", "<std/system/events.joss>", "<std/mem/byte_view.joss>":
			units = append(units, unit)
		}
	}
	analyze := func(source string) *analyzer.PreparedProgram {
		t.Helper()
		p := parser.NewParser(parser.NewLexer(source))
		app := analyzer.SourceUnit{Path: "app.joss", Program: p.ParseProgram()}
		if len(p.Errors()) != 0 {
			t.Fatal(p.Errors())
		}
		env := analyzer.NewEnvironment()
		env.Builtins["check_cancellation"] = analyzer.Callable{Name: "check_cancellation", ReturnType: typesystem.Type{Kind: typesystem.Void}}
		env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		return analyzer.PrepareProgram(append(units, app), env)
	}
	for name, imp := range windowsImports {
		if imp.source != socketWindowsEvents {
			continue
		}
		export := strings.TrimPrefix(name, winImportPrefix)
		t.Run(export, func(t *testing.T) {
			ordinary := fmt.Sprintf("public func %s(): int { return 1 }\nint $value = %s()", export, export)
			if prep := analyze(ordinary); prep.HasErrors() {
				t.Fatalf("application name collision: %v", prep.Diagnostics)
			}
			args := strings.TrimSuffix(strings.Repeat("0,", len(imp.params)), ",")
			for _, test := range []struct{ source, code string }{
				{fmt.Sprintf("unsafe { %s(%s) }", name, args), "JOSS-ACCESS-001"},
				{fmt.Sprintf("public func expose(): mixed { return %s }", name), "JOSS-MEM-006"},
				{fmt.Sprintf("public func %s(): int { return 1 }", name), "JOSS-DECL-001"},
			} {
				prep := analyze(test.source)
				found := false
				for _, diag := range prep.Diagnostics {
					if diag.File == "app.joss" && string(diag.Code) == test.code {
						found = true
					}
				}
				if !found {
					t.Errorf("expected %s in %q, got %v", test.code, test.source, prep.Diagnostics)
				}
			}
		})
	}
}

func TestWindowsSocketImportBinding(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		p := NewProgram("events")
		seen := map[string]int{}
		for name, imp := range windowsImports {
			if imp.source != socketWindowsEvents {
				continue
			}
			export := strings.TrimPrefix(name, winImportPrefix)
			p.Functions[export] = NewFunction(export, TypeI64)
		}
		err := EmitWindowsSocketOperations(p, arch, func(f *Function) error {
			for _, block := range f.Blocks {
				for _, inst := range block.Instructions {
					if call, ok := inst.(*ExternCallInst); ok {
						if _, leaked := windowsImports[call.Symbol]; leaked {
							t.Errorf("%s emitted private export %s", arch, call.Symbol)
						}
						seen[call.LibraryPath+"!"+call.Symbol]++
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for name, imp := range windowsImports {
			if imp.source != socketWindowsEvents {
				continue
			}
			export := strings.TrimPrefix(name, winImportPrefix)
			if seen[imp.dll+"!"+export] == 0 {
				t.Fatalf("%s missing %s import", arch, export)
			}
			for _, key := range []string{name, "fn_" + name} {
				p.Functions[key] = NewFunction(key, TypeI64)
				if err := EmitWindowsSocketOperations(p, arch, func(*Function) error { t.Fatal("emitted a shadowed import"); return nil }); err == nil {
					t.Errorf("%s allowed a shadow of %s", arch, key)
				}
				delete(p.Functions, key)
			}
		}
	}
}
