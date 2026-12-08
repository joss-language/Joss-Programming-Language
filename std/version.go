package std

import (
	"fmt"
	"strings"
	"sync"

	"github.com/jossecurity/joss/pkg/parser"
)

var compilerIdentity = sync.OnceValue(func() struct{ name, version string } {
	var identity struct{ name, version string }
	const path = "cli/version.joss"
	source, err := stdlibFS.ReadFile(path)
	if err != nil {
		panic(err)
	}

	p := parser.NewParser(parser.NewLexer(string(source)))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) > 0 {
		panic(fmt.Sprintf("std/%s: %s", path, strings.Join(errs, "; ")))
	}
	for _, stmt := range program.Statements {
		class, ok := stmt.(*parser.ClassStatement)
		if !ok || class.Name.Value != "JossVersion" {
			continue
		}
		for _, member := range class.Body.Statements {
			field, ok := member.(*parser.LetStatement)
			if !ok || !field.IsStatic {
				continue
			}
			literal, ok := field.Value.(*parser.StringLiteral)
			if !ok {
				continue
			}
			switch strings.TrimPrefix(field.Name.Value, "$") {
			case "name":
				identity.name = literal.Value
			case "version":
				identity.version = literal.Value
			}
		}
	}
	if identity.name == "" || identity.version == "" {
		panic("std/cli/version.joss must declare a literal name and version")
	}
	return identity
})

// CompilerName returns the name declared by JossVersion in the embedded standard library.
func CompilerName() string { return compilerIdentity().name }

// CompilerVersion returns the version declared by JossVersion in the embedded standard library.
func CompilerVersion() string { return compilerIdentity().version }
