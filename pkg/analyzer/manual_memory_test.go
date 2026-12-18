package analyzer

import (
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
)

func TestResourceSafety(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{"var $b=new ByteBuffer(8)", diagnostics.CodeManualLeak},
		{"var $b=new JossRegion(8)", diagnostics.CodeManualLeak},
		{"var $b=new JossRawArena(4096)\n$b->free()", ""},
		{"var $b=new JossRawVec(4)", diagnostics.CodeManualLeak},
		{"unsafe { explicit * int $p=null\nexplicit * int $q=$p\necho * $q }", diagnostics.CodeInvalidPointer},
		{"unsafe { int $n=1\nexplicit * int $p=&$n\n($flag) ? { $p=null }\necho * $p }", diagnostics.CodeUncertainMemory},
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

func TestRawAllocationLifetime(t *testing.T) {
	const prelude = `extern "C" library "sample" {
 public func malloc(int $n): int;
 public func free(int $p): void;
 }
 public func probe(): void { unsafe {
 int $ptr=malloc(8)
 int $alias=$ptr
 `
	for _, tc := range []struct{ body, code string }{
		{"free($ptr)", ""},
		{"echo $alias", diagnostics.CodeManualLeak},
		{"free($ptr)\nfree($alias)", diagnostics.CodeReleasedMemory},
		{"free($ptr)\nexplicit * int $p=$alias\necho * $p", diagnostics.CodeReleasedMemory},
	} {
		items := analyzeSource(t, prelude+tc.body+"\n} }", NewEnvironment())
		for _, code := range []string{diagnostics.CodeManualLeak, diagnostics.CodeReleasedMemory} {
			if hasCode(items, code) != (code == tc.code) {
				t.Errorf("%s expected %s got %v", tc.body, tc.code, items)
			}
		}
	}
}

func TestResizeOwnership(t *testing.T) {
	const source = `public func probe(): void {
 int $p=JossOS::allocRaw(16)
 int $alias=$p
 int $next=JossOS::reallocRaw($p,32)
 guard ($next != 0) : { JossOS::freeRaw($p)
 return }
 `
	for _, tc := range []struct{ body, code string }{
		{"JossOS::freeRaw($next)", ""},
		{"JossOS::freeRaw($alias)\nJossOS::freeRaw($next)", diagnostics.CodeReleasedMemory},
		{"echo $next", diagnostics.CodeManualLeak},
	} {
		items := analyzeSource(t, source+tc.body+"\n}", NewEnvironment())
		for _, code := range []string{diagnostics.CodeManualLeak, diagnostics.CodeReleasedMemory} {
			if hasCode(items, code) != (code == tc.code) {
				t.Errorf("%s expected %s got %v", tc.body, tc.code, items)
			}
		}
	}
}
