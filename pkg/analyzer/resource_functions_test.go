package analyzer

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestResourceFunctions(t *testing.T) {
	unit := func(path, src string) SourceUnit {
		p := parser.NewParser(parser.NewLexer(src))
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatal(p.Errors())
		}
		return SourceUnit{Path: path, Program: program}
	}
	providers := unit("lib.joss", `public func makeBuffer(): ByteBuffer { return new ByteBuffer(8) }
public func wrapBuffer(): ByteBuffer { var $b=makeBuffer()
return $b }
public func passBuffer(ByteBuffer $b): ByteBuffer { return $b }
public func dropBuffer(ByteBuffer $b): void { $b->free() }
public func dropSecond(int $n, ByteBuffer $b): void { dropBuffer($b) }
public func deferredDrop(ByteBuffer $b): void { defer { $b->free() } }
public func maybeDrop(ByteBuffer $b,bool $ok): void { ($ok) ? { $b->free() } }
public func recursive(ByteBuffer $b): void { recursive($b) }
public func free(ByteBuffer $b): void { echo $b->len() }`)
	for _, tc := range []struct{ body, code string }{
		{"echo $item->len()", diagnostics.CodeManualLeak},
		{"dropSecond(1,$item)", ""},
		{"free($item)", diagnostics.CodeManualLeak},
		{"recursive($item)", diagnostics.CodeUncertainMemory},
		{"maybeDrop($item,true)", diagnostics.CodeUncertainMemory},
		{"deferredDrop($item)", ""},
		{"defer { dropBuffer($item) }", ""},
		{"var $copy=passBuffer($item)\ndropBuffer($copy)\n$item->appendByte(1)", diagnostics.CodeReleasedMemory},
		{"dropBuffer($item)\npassBuffer($item)->appendByte(1)", diagnostics.CodeReleasedMemory},
	} {
		main := unit("main.joss", "var $item=wrapBuffer()\n"+tc.body)
		for _, units := range [][]SourceUnit{{main, providers}, {providers, main}} {
			p := PrepareProgram(units, NewEnvironment())
			for _, code := range []string{diagnostics.CodeManualLeak, diagnostics.CodeReleasedMemory, diagnostics.CodeUncertainMemory} {
				want := 0
				if code == tc.code {
					want = 1
				}
				if countCode(p.Diagnostics, code) != want {
					t.Errorf("%s expected %q got %v", tc.body, tc.code, p.Diagnostics)
				}
			}
			for _, d := range p.Diagnostics {
				if d.Code == tc.code && (d.File != "main.joss" || !strings.Contains(d.Message, "lib.joss:1")) {
					t.Errorf("missing origin %v", d)
				}
			}
		}
	}
}

func TestDeferredReleaseBeforeReturn(t *testing.T) {
	items := analyzeSource(t, `public func produce(): ByteBuffer {
 var $b=new ByteBuffer(4)
 var $alias=$b
 defer { $alias->free() }
 return $b
 }`, NewEnvironment())
	if countCode(items, diagnostics.CodeReleasedMemory) != 1 || hasCode(items, diagnostics.CodeManualLeak) {
		t.Fatal(items)
	}
}
