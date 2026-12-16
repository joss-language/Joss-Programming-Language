package nativeleaf_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
	"github.com/jossecurity/joss/pkg/mobile"
	"github.com/jossecurity/joss/pkg/parser"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// Construct the same verified, typed leaf used by both targets. This adapter
// belongs to the test only. The production selector remains unchanged.
func verifiedLeaf(t *testing.T, op ir.Opcode, left, right int64) string {
	t.Helper()
	p := ir.NewProgram("leaf")
	f := ir.NewFunction("leaf", ir.TypeI64)
	p.AddFunction(f)
	a, b := ir.NewConstInt(left, ir.TypeI64), ir.NewConstInt(right, ir.TypeI64)
	if op == ir.OpReturn {
		ret := &ir.ReturnTerminator{Val: a}
		f.EntryBlock.SetTerminator(ret)
		if err := ir.NewVerifier().Verify(p); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`64, "%s", %d, 0`, ret.Opcode(), a.Val)
	}
	result := f.NewTemp(ir.TypeI64, "result")
	add := &ir.BinaryInst{Dest: result, Op: op, Left: a, Right: b}
	f.EntryBlock.AddInstruction(add)
	f.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
	if err := ir.NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`64, "%s", %d, %d`, add.Opcode(), a.Val, b.Val)
}

func TestNativeLeafVectors(t *testing.T) {
	checkLeafVectors(t, runLeafEncoder)
}

func TestRegenerateLeafPlans(t *testing.T) {
	driver, err := os.ReadFile("../../../tools/leafseed/testdata/project.joss")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(strings.Join(strings.Fields(runLeafEncoder(t, string(driver))), " "))
	if err := leaf.VerifyPlans(payload); err != nil {
		t.Fatal(err)
	}
}

func TestNativeLeafJIT(t *testing.T) {
	checkLeafVectors(t, func(t *testing.T, source string) string {
		ref := mobile.RunDirect(source, 30000)
		if !ref.Success {
			t.Fatalf("core: %s %s", ref.Error, ref.Stderr)
		}
		return ref.Stdout
	})
}

func checkLeafVectors(t *testing.T, emit func(*testing.T, string) string) {
	var src strings.Builder
	vectors := []struct {
		arch        string
		op          ir.Opcode
		left, right int64
		expected    []byte
	}{
		{"amd64", ir.OpReturn, 42, 0, []byte{0x48, 0xb8, 0x2a, 0, 0, 0, 0, 0, 0, 0, 0xc3}},
		{"arm64", ir.OpReturn, 42, 0, []byte{0x40, 0x5, 0x80, 0xd2, 0, 0, 0xa0, 0xf2, 0, 0, 0xc0, 0xf2, 0, 0, 0xe0, 0xf2, 0xc0, 0x3, 0x5f, 0xd6}},
		{"amd64", ir.OpAdd, 39, 3, []byte{0x48, 0xb8, 0x27, 0, 0, 0, 0, 0, 0, 0, 0x48, 0xb9, 0x3, 0, 0, 0, 0, 0, 0, 0, 0x48, 0x1, 0xc8, 0xc3}},
		{"arm64", ir.OpAdd, 39, 3, []byte{0xe0, 0x4, 0x80, 0xd2, 0, 0, 0xa0, 0xf2, 0, 0, 0xc0, 0xf2, 0, 0, 0xe0, 0xf2, 0x61, 0, 0x80, 0xd2, 0x1, 0, 0xa0, 0xf2, 0x1, 0, 0xc0, 0xf2, 0x1, 0, 0xe0, 0xf2, 0, 0, 0x1, 0x8b, 0xc0, 0x3, 0x5f, 0xd6}},
		{"amd64", ir.OpSub, 65535, 4095, []byte{0x48, 0xb8, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0x48, 0xb9, 0xff, 0xf, 0, 0, 0, 0, 0, 0, 0x48, 0x29, 0xc8, 0xc3}},
		{"arm64", ir.OpSub, 65535, 4095, []byte{0xe0, 0xff, 0x9f, 0xd2, 0, 0, 0xa0, 0xf2, 0, 0, 0xc0, 0xf2, 0, 0, 0xe0, 0xf2, 0xe1, 0xff, 0x81, 0xd2, 0x1, 0, 0xa0, 0xf2, 0x1, 0, 0xc0, 0xf2, 0x1, 0, 0xe0, 0xf2, 0, 0, 0x1, 0xcb, 0xc0, 0x3, 0x5f, 0xd6}},
		{"amd64", ir.OpReturn, -1, 0, []byte{0x48, 0xb8, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xc3}},
		{"arm64", ir.OpReturn, -1, 0, []byte{0xe0, 0xff, 0x9f, 0xd2, 0xe0, 0xff, 0xbf, 0xf2, 0xe0, 0xff, 0xdf, 0xf2, 0xe0, 0xff, 0xff, 0xf2, 0xc0, 0x3, 0x5f, 0xd6}},
		{"amd64", ir.OpAdd, 4294967296, 9999999, []byte{0x48, 0xb8, 0, 0, 0, 0, 0x1, 0, 0, 0, 0x48, 0xb9, 0x7f, 0x96, 0x98, 0, 0, 0, 0, 0, 0x48, 0x1, 0xc8, 0xc3}},
		{"arm64", ir.OpAdd, 4294967296, 9999999, []byte{0, 0, 0x80, 0xd2, 0, 0, 0xa0, 0xf2, 0x20, 0, 0xc0, 0xf2, 0, 0, 0xe0, 0xf2, 0xe1, 0xcf, 0x92, 0xd2, 0x1, 0x13, 0xa0, 0xf2, 0x1, 0, 0xc0, 0xf2, 0x1, 0, 0xe0, 0xf2, 0, 0, 0x1, 0x8b, 0xc0, 0x3, 0x5f, 0xd6}},
	}
	for i, v := range vectors {
		fmt.Fprintf(&src, `NativeLeafRequest $r%d = new NativeLeafRequest(1, "linux", "%s", %s)
NativeImage $im%d = NativeLeafEncoder::emit($r%d)
foreach ($im%d->bytes as $b%d) { echo $b%d }
`, i, v.arch, verifiedLeaf(t, v.op, v.left, v.right), i, i, i, i, i)
	}
	source := src.String()
	output := emit(t, source)
	fields := strings.Fields(output)
	for _, v := range vectors {
		if len(fields) < len(v.expected) {
			t.Fatalf("short output for %s: %v", v.arch, fields)
		}
		code := make([]byte, len(v.expected))
		for i := range code {
			n, err := strconv.ParseUint(fields[i], 10, 8)
			if err != nil {
				t.Fatal(err)
			}
			code[i] = byte(n)
		}
		fields = fields[len(code):]
		projected, selected, err := leaf.Lookup(v.arch, string(v.op), v.left, v.right)
		if err != nil || !selected || projected != string(code) {
			t.Fatalf("projection differs for %s %s: %x vs %x (%v)", v.arch, v.op, projected, code, err)
		}
		if !bytes.Equal(code, v.expected) {
			t.Fatalf("%s %s: got %x want %x", v.arch, v.op, code, v.expected)
		}
		if v.arch == runtime.GOARCH {
			block, err := jit.AllocateExecutable(code)
			if err != nil {
				t.Fatal(err)
			}
			defer block.Free()
			value, err := block.WithEntry(jit.CallFunc0)
			expected := v.left + v.right
			if v.op == ir.OpSub {
				expected = v.left - v.right
			}
			if err != nil || value != uintptr(expected) {
				t.Fatalf("result %d, expected %d (%v)", value, expected, err)
			}
		}
	}
	if len(fields) != 0 {
		t.Fatalf("unexpected trailing output %v", fields)
	}
}

func runLeafEncoder(t *testing.T, source string) string {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	units := []analyzer.SourceUnit{{Path: "leaf_test_driver.joss", Program: p.ParseProgram()}}
	if len(p.Errors()) > 0 {
		t.Fatal(p.Errors())
	}
	prep := core.AnalyzeSourceUnitsForTarget(units, runtime.GOOS, runtime.GOARCH).Prepared
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	mod, err := ir.LowerAndVerify(prep, "leaf_test_driver", graph)
	if err != nil {
		t.Fatal(err)
	}
	result, err := backend.BuildProgram(mod, backend.BuildOptions{OutputPath: filepath.Join(t.TempDir(), "leaf.exe"), Backend: backend.BackendAuto})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, result.OutputPath).CombinedOutput()
	if err != nil {
		t.Fatalf("encoder: %v, %s", err, out)
	}
	return string(out)
}

func TestNativeLeafRejectsInvalidInput(t *testing.T) {
	bad := []string{
		`2,"linux","arm64",64,"return",1,0`,
		`1,"linux","amd64",32,"return",1,0`,
		`1,"linux","arm64",64,"return",1,1`,
		`1,"android","amd64",64,"return",1,0`,
		`1,"linux","arm64",64,"mul",1,1`,
		`1,"linux","other",64,"return",1,0`,
	}
	var src strings.Builder
	src.WriteString("int $rejected = 0\n")
	for _, args := range bad {
		fmt.Fprintf(&src, "try { NativeLeafEncoder::emit(new NativeLeafRequest(%s)); } catch ($error) { $rejected = $rejected + 1; }\n", args)
		r := mobile.RunDirect("NativeLeafEncoder::emit(new NativeLeafRequest("+args+"));", 10000)
		if r.Success || !strings.Contains(r.Error+r.Stderr, "JOSS-LEAF") {
			t.Fatalf("expected rejection of %s: %+v", args, r)
		}
	}
	src.WriteString("echo $rejected\n")
	if got := strings.TrimSpace(runLeafEncoder(t, src.String())); got != strconv.Itoa(len(bad)) {
		t.Fatalf("native rejected %s of %d", got, len(bad))
	}
}
