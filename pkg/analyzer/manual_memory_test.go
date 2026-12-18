package analyzer

import (
	"github.com/jossecurity/joss/pkg/diagnostics"
	"testing"
)

func TestResourceSafety(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{"var $b=new ByteBuffer(8)", diagnostics.CodeManualLeak},
		{"var $b=new ByteBuffer(8)\n($flag) ? {return}\n$b->free()", diagnostics.CodeUncertainMemory},
		{"var $b=new ByteBuffer(8)\ndefer { $b->free() }\n($flag) ? {return}", ""},
		{"var $b=new ByteBuffer(8)\nvar $x=$b\n$x->free()", ""},
		{"var $b=new ByteBuffer(8)\ndefer { $b->free() }", ""},
		{"var $b=new ByteBuffer(8)\n$b=new ByteBuffer(4)\n$b->free()", diagnostics.CodeManualLeak},
		{"var $b=new ByteBuffer(8)\nvar $x=$b\n$b->free()\n$x->appendByte(1)", diagnostics.CodeReleasedMemory},
		{"var $b=new ByteBuffer(8)\n($flag) ? { $b->free() }", diagnostics.CodeUncertainMemory},
		{"var $b=new ByteBuffer(8)\n($flag) ? { $b->free() } : { $b->free() }", ""},
		{"unsafe { explicit * int $p=null\necho * $p }", diagnostics.CodeInvalidPointer},
	} {
		items := analyzeSource(t, "public func probe(bool $flag): void {\n"+tc.body+"\n}", NewEnvironment())
		for _, code := range []string{diagnostics.CodeManualLeak, diagnostics.CodeReleasedMemory, diagnostics.CodeUncertainMemory, diagnostics.CodeInvalidPointer} {
			if hasCode(items, code) != (code == tc.code) {
				t.Errorf("%s expected %q got %v", tc.body, tc.code, items)
			}
		}
	}
}
