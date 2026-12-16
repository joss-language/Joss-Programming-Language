package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func expr(n ast.Expr) string {
	var b bytes.Buffer
	if err := format.Node(&b, token.NewFileSet(), n); err != nil {
		return "?"
	}
	return b.String()
}
func literal(n ast.Expr) (string, bool) {
	if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
		s, e := strconv.Unquote(l.Value)
		return s, e == nil
	}
	return "", false
}

func platform(path, recv string) string {
	file := strings.ToLower(filepath.Base(path))
	arch := "any"
	switch {
	case strings.Contains(recv, "ARM64") || strings.Contains(file, "aarch64") || strings.Contains(file, "arm64"):
		arch = "arm64"
	case recv == "MachineCodeBuilder" || recv == "JITExecutable" || strings.Contains(file, "x86_64") || strings.Contains(file, "amd64"):
		arch = "amd64"
	}
	for _, os := range []string{"windows", "linux", "darwin", "android", "unix"} {
		if strings.Contains(file, os) {
			return os + "/" + arch
		}
	}
	return "any/" + arch
}

// Group equivalent methods on both native builders. Preserve architecture-
// specific operations with distinct names instead of pretending parity.
func goID(pkg, recv, name string) string {
	switch recv {
	case "MachineCodeBuilder", "ARM64Builder":
		recv = "Builder"
	case "ARM64JITExecutable":
		recv = "JITExecutable"
	}
	if recv != "" {
		recv += "."
	}
	return pkg + ":" + recv + name
}
func (inv *inventory) scanGo(dir, path string) error {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	pkg := filepath.Base(dir)
	for _, spec := range f.Imports {
		dep, _ := literal(spec.Path)
		switch {
		case dep == "unsafe":
			inv.recordPrivilege("go.unsafe", path)
		case dep == "plugin" || strings.HasPrefix(dep, "github.com/jossecurity/joss/pkg/plugin"):
			inv.recordPrivilege("go.plugin", path+" → "+dep)
		}
	}
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.FuncDecl)
		if !ok || d.Body == nil {
			continue
		}
		recv, variable := "", ""
		if d.Recv != nil {
			r := d.Recv.List[0]
			recv = strings.TrimPrefix(expr(r.Type), "*")
			if len(r.Names) > 0 {
				variable = r.Names[0].Name
			}
		}
		id := goID(pkg, recv, d.Name.Name)
		source := path + ":" + strings.TrimPrefix(recv+"."+d.Name.Name, ".")
		mode := "JIT+AOT"
		if pkg == "jit" || strings.Contains(id, "JIT") || strings.Contains(id, "InMemory") {
			mode = "JIT"
		} else if d.Name.Name == "BuildProgram" || d.Name.Name == "buildNativeProgram" || d.Name.Name == "Compile" || strings.Contains(id, "StandaloneBuilder") || strings.Contains(path, "_emitter.go") {
			mode = "AOT"
		}
		v := &variant{Source: source, Platform: platform(path+"."+d.Name.Name, recv), Mode: mode}
		retained := pkg == "native" || pkg == "jit"
		record := func(name string, e ast.Expr, labels *[]string) {
			if s, ok := literal(e); ok {
				if s == "" || strings.HasPrefix(s, ".") {
					return
				}
				*labels = append(*labels, s)
			} else {
				v.Dynamic = append(v.Dynamic, name+"("+expr(e)+")")
			}
		}
		ast.Inspect(d.Body, func(n ast.Node) bool {
			switch obj := n.(type) {
			case *ast.CallExpr:
				var method string
				switch callee := obj.Fun.(type) {
				case *ast.Ident:
					method = callee.Name
					v.Calls = append(v.Calls, goID(pkg, "", method))
				case *ast.SelectorExpr:
					method = callee.Sel.Name
					base, ok := callee.X.(*ast.Ident)
					if ok {
						switch base.Name {
						case variable:
							v.Calls = append(v.Calls, goID(pkg, recv, method))
						case "native", "jit", "backend":
							other := base.Name
							if other == "backend" {
								other = "native"
							}
							v.Calls = append(v.Calls, goID(other, "", method))
							retained = true
						}
					}
					if method == "CompileInMemory" || method == "Compile" && pkg == "native" {
						v.Calls = append(v.Calls, "native:Builder."+method)
						v.Dynamic = append(v.Dynamic, expr(callee))
						retained = true
					}
					if sel, ok := callee.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "text" && strings.HasPrefix(method, "Write") {
						method = "text." + method
					}
				default:
					if pkg == "jit" || pkg == "native" {
						v.Dynamic = append(v.Dynamic, expr(callee))
					}
				}
				// A checked Joss form replaces handwritten bytes, but until the
				// selector itself moves, record the remaining Go decision sites.
				if pkg == "native" {
					selection := ""
					switch method {
					case "emitX64Form", "emitX64Choice", "emitX64MoveInt", "emitX64Memory", "emitX64Register", "emitX64Pair32", "emitWideConstant", "emitConstant", "emitPlannedBranch", "ripReference", "elfImport":
						selection = method
					case "write", "block", "selectForm", "frame", "saved", "frameAccess", "walk", "address", "constant", "reference", "arithmetic", "tryImmediate":
						if callee, ok := obj.Fun.(*ast.SelectorExpr); ok {
							if sel, ok := callee.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "registers" {
								selection = "registers." + method
							}
						}
					}
					if selection != "" {
						if v.Selection == nil {
							v.Selection = map[string]int{}
						}
						v.Selection[selection]++
					}
				}
				switch method {
				case "emitBytes", "emitU32", "emitU64", "emitInst", "text.Write", "text.WriteByte", "text.WriteString":
					if v.Emission == nil {
						v.Emission = map[string]int{}
					}
					v.Emission[method]++
					retained = true
				case "NewFunction", "defineLabel":
					if len(obj.Args) > 0 && (pkg == "native" || pkg == "ir") {
						record(method, obj.Args[0], &v.Labels)
						retained = true
					}
				case "emitCall", "emitCallLabel", "emitBranch", "emitJmpLabel", "emitBranchCond", "emitBranchZero", "emitPlannedBranch", "emitLeaRAXLabel", "emitLeaRCXLabel", "emitLeaRDXLabel", "emitLeaR8Label":
					if len(obj.Args) > 0 {
						record(method, obj.Args[len(obj.Args)-1], &v.Refs)
					}
				case "hasRelocTarget":
					for _, arg := range obj.Args {
						record(method, arg, &v.Refs)
					}
				case "emitCallIndirectWithArgs", "emitCallWithArgs", "emitExternCall":
					v.Dynamic = append(v.Dynamic, expr(obj))
				}
			case *ast.CompositeLit:
				var name string
				switch t := obj.Type.(type) {
				case *ast.Ident:
					name = t.Name
				case *ast.SelectorExpr:
					if pkgName, ok := t.X.(*ast.Ident); ok && pkgName.Name == "ir" {
						name = t.Sel.Name
					}
				}
				switch name {
				case "CallRuntimeInst", "ExternCallInst", "CallInst", "CallBuiltinInst", "CallHostServiceInst", "CallIndirectInst", "machineReloc":
					retained = true
					for _, el := range obj.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key, ok := kv.Key.(*ast.Ident)
						if !ok {
							continue
						}
						switch key.Name {
						case "Callee", "Func", "Symbol", "BuiltinID", "CalleeVal", "targetLabel", "MethodName":
							record(name+"."+key.Name, kv.Value, &v.Refs)
						}
					}
				}
			}
			return true
		})
		if retained {
			inv.add(id, v)
		}
	}
	return nil
}

var assemblyText = regexp.MustCompile("(?m)^TEXT[ \\t]+(?:[^·\\n]*·)?([^ (]+)\\(SB\\)")

func (inv *inventory) scanAssembly(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	matches := assemblyText.FindAllSubmatch(data, -1)
	if len(matches) == 0 {
		return fmt.Errorf("unclassified assembly file %s", path)
	}
	for _, match := range matches {
		name := string(match[1])
		inv.add("jit:"+name, &variant{Source: path + ":" + name, Platform: platform(path, ""), Mode: "JIT", Emission: map[string]int{"TEXT": 1}})
	}
	return nil
}
