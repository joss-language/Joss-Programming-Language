package main

import (
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/jossecurity/joss/pkg/parser"
)

// The parser AST contains slices, interface nodes and maps of expression keys.
// Walk its data fields to retain call sites in closures, default arguments and
// both halves of map literals. Do not tokenize source a second time.
func walkCalls(v reflect.Value, visit func(any)) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			if v.Kind() == reflect.Pointer {
				visit(v.Interface())
			}
			walkCalls(v.Elem(), visit)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(parser.Token{}) {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanInterface() {
				walkCalls(v.Field(i), visit)
			}
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			walkCalls(v.Index(i), visit)
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			walkCalls(it.Key(), visit)
			walkCalls(it.Value(), visit)
		}
	}
}
func (inv *inventory) scanStd(path string, owners, uses map[string][]string) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	p := parser.NewParser(parser.NewLexer(string(src)))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) > 0 {
		return fmt.Errorf("%s: %s", path, errs[0])
	}
	record := func(symbol string, node parser.Node) {
		source := path + ":" + symbol
		owners[symbol] = append(owners[symbol], source)
		if strings.HasPrefix(symbol, "__joss_host_Plugin_") {
			inv.recordPrivilege("joss.plugin", source)
		}
		walkCalls(reflect.ValueOf(node), func(n any) {
			if _, ok := n.(*parser.UnsafeBlockStatement); ok {
				inv.recordPrivilege("joss.unsafe", source)
			}
			call, ok := n.(*parser.CallExpression)
			if !ok {
				return
			}
			switch fn := call.Function.(type) {
			case *parser.Identifier:
				uses[fn.Value] = append(uses[fn.Value], source)
			case *parser.MemberExpression:
				id, ok := fn.Left.(*parser.Identifier)
				if ok && fn.Property != nil && fn.Token.Literal == "::" {
					name := id.Value + "_" + fn.Property.Value
					if id.Value == "Plugin" {
						inv.recordPrivilege("joss.plugin", source)
					}
					uses[name] = append(uses[name], source)
				}
			}
		})
	}
	for _, stmt := range program.Statements {
		switch s := stmt.(type) {
		case *parser.ExternLibraryStatement:
			for _, fn := range s.Functions {
				name := fn.Name.Value
				inv.recordPrivilege("joss.extern", path+":"+name)
				inv.add("extern:"+name, &variant{Source: path + ":" + name, Platform: platform(path, ""), Mode: "JIT+AOT", ABI: s.ABI, Library: s.LibraryPath, Labels: []string{name}})
			}
		case *parser.MethodStatement:
			if s.Name != nil {
				record(s.Name.Value, s)
			}
		case *parser.ClassStatement:
			if s.Name == nil || s.Body == nil {
				continue
			}
			for _, member := range s.Body.Statements {
				if fn, ok := member.(*parser.MethodStatement); ok && fn.Name != nil {
					record(s.Name.Value+"_"+fn.Name.Value, fn)
				}
			}
		}
	}
	return nil
}

// Materialize a node for each non-local runtime label. Normalize the native
// prefix so that aliases from both architectures meet the same source owner.
func (inv *inventory) indexSymbols(owners map[string][]string) {
	nodes := map[string][]*variant{}
	for id, op := range inv.Operations {
		for _, v := range op.Variants {
			if v.Binding != "" {
				continue
			}
			seen := map[string]bool{}
			for _, name := range v.Labels {
				name = strings.TrimPrefix(name, "fn_")
				if seen[name] || strings.HasPrefix(id, "extern:") {
					continue
				}
				seen[name] = true
				nodes[name] = append(nodes[name], &variant{Source: v.Source, Platform: v.Platform, Mode: v.Mode, Calls: []string{id}, Labels: []string{name}})
			}
			for _, ref := range v.Refs {
				name := strings.TrimPrefix(ref, "fn_")
				if len(owners[name]) > 0 && nodes[name] == nil {
					nodes[name] = []*variant{}
				}
			}
		}
	}
	for name, variants := range nodes {
		for _, v := range variants {
			inv.add("symbol:"+name, v)
		}
		if bound := inv.Operations["symbol:"+name]; bound != nil && len(bound.Owners) > 0 {
			continue
		}
		for _, src := range owners[name] {
			inv.add("symbol:"+name, &variant{Source: src, Platform: platform(strings.Split(src, ":")[0], ""), Mode: "JIT+AOT", Labels: []string{name}})
		}
	}
}
