package ir

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestLowerPointer_NullAndUnalignedGuards(t *testing.T) {
	const src = `
public func rw(): int {
	int $out = 0
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		(*$p) = 42
		$out = *$p
	}
	return $out
}
int $r = rw()
`
	p := parser.NewParser(parser.NewLexer(src))
	astProg := p.ParseProgram()
	if errs := p.Errors(); len(errs) > 0 {
		t.Fatalf("parse errors: %v", errs)
	}
	prep := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "ptr_guard.joss", Program: astProg}}, analyzer.NewEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analysis errors: %v", prep.Diagnostics)
	}

	prog, err := LowerAndVerify(prep, "ptr_guard", nil)
	if err != nil {
		t.Fatalf("LowerAndVerify failed: %v", err)
	}
	fn := prog.Functions["fn_rw"]
	if fn == nil {
		fn = prog.Functions["rw"]
	}
	if fn == nil {
		t.Fatalf("function rw missing from lowered IR: %s", prog.Dump())
	}

	assertSplitGuards := func(t *testing.T, fn *Function, expectedMinGuards int) {
		t.Helper()
		const requiredSubstr = "Invalid or unaligned native word address"
		var nullBlocks, alignBlocks, nonnullBlocks, wordBlocks int
		for _, blk := range fn.Blocks {
			switch {
			case strings.HasPrefix(blk.Label, "null_pointer_deref"):
				nullBlocks++
				if len(blk.Instructions) != 1 {
					t.Fatalf("expected 1 instruction in %s, got %d", blk.Label, len(blk.Instructions))
				}
				th, ok := blk.Instructions[0].(*ThrowInst)
				if !ok {
					t.Fatalf("expected ThrowInst in %s, got %T", blk.Label, blk.Instructions[0])
				}
				cs, ok := th.Val.(*ConstString)
				if !ok || !strings.Contains(cs.Val, "JOSS-MEM-011") || !strings.Contains(cs.Val, requiredSubstr) {
					t.Fatalf("unexpected null throw in %s: %#v", blk.Label, th.Val)
				}
				if _, ok := blk.Terminator.(*UnreachableTerminator); !ok {
					t.Fatalf("expected UnreachableTerminator in %s, got %T", blk.Label, blk.Terminator)
				}
			case strings.HasPrefix(blk.Label, "unaligned_pointer_deref"):
				alignBlocks++
				if len(blk.Instructions) != 1 {
					t.Fatalf("expected 1 instruction in %s, got %d", blk.Label, len(blk.Instructions))
				}
				th, ok := blk.Instructions[0].(*ThrowInst)
				if !ok {
					t.Fatalf("expected ThrowInst in %s, got %T", blk.Label, blk.Instructions[0])
				}
				cs, ok := th.Val.(*ConstString)
				if !ok || !strings.Contains(cs.Val, "JOSS-MEM-011") || !strings.Contains(cs.Val, requiredSubstr) {
					t.Fatalf("unexpected unaligned throw in %s: %#v", blk.Label, th.Val)
				}
				if _, ok := blk.Terminator.(*UnreachableTerminator); !ok {
					t.Fatalf("expected UnreachableTerminator in %s, got %T", blk.Label, blk.Terminator)
				}
			case strings.HasPrefix(blk.Label, "nonnull_pointer"):
				nonnullBlocks++
				var hasMask, hasEqZero bool
				for _, inst := range blk.Instructions {
					if bin, ok := inst.(*BinaryInst); ok && bin.Op == OpAnd {
						if c, ok := bin.Right.(*ConstInt); ok && c.Val == 7 {
							hasMask = true
						}
					}
					if cmp, ok := inst.(*CompareInst); ok && cmp.Op == OpCmpEq {
						if c, ok := cmp.Right.(*ConstInt); ok && c.Val == 0 {
							hasEqZero = true
						}
					}
				}
				if !hasMask || !hasEqZero {
					t.Fatalf("missing (ptr & 7) == 0 check in %s", blk.Label)
				}
				br, ok := blk.Terminator.(*BranchTerminator)
				if !ok || !strings.HasPrefix(br.TrueBlock.Label, "word_access") || !strings.HasPrefix(br.FalseBlock.Label, "unaligned_pointer_deref") {
					t.Fatalf("unexpected branch terminator in %s: %#v", blk.Label, blk.Terminator)
				}
			case strings.HasPrefix(blk.Label, "word_access"):
				wordBlocks++
			}
			if br, ok := blk.Terminator.(*BranchTerminator); ok && strings.HasPrefix(br.TrueBlock.Label, "nonnull_pointer") {
				if !strings.HasPrefix(br.FalseBlock.Label, "null_pointer_deref") {
					t.Fatalf("expected null_pointer_deref false target in %s, got %s", blk.Label, br.FalseBlock.Label)
				}
				hasNullCheck := false
				for _, inst := range blk.Instructions {
					if cmp, ok := inst.(*CompareInst); ok && cmp.Op == OpCmpGe {
						if c, ok := cmp.Right.(*ConstInt); ok && c.Val == 4096 {
							hasNullCheck = true
						}
					}
				}
				if !hasNullCheck {
					t.Fatalf("missing ptr >= 4096 check in %s", blk.Label)
				}
			}
		}
		if nullBlocks < expectedMinGuards || alignBlocks < expectedMinGuards || nonnullBlocks < expectedMinGuards || wordBlocks < expectedMinGuards {
			t.Fatalf("expected at least %d split guards, got null=%d nonnull=%d align=%d word=%d", expectedMinGuards, nullBlocks, nonnullBlocks, alignBlocks, wordBlocks)
		}
	}

	// Both the write ((*$p) = 42) and the read (*$p) must emit split guards.
	assertSplitGuards(t, fn, 2)
	if err := NewVerifier().Verify(prog); err != nil {
		t.Fatalf("IR verification failed: %v", err)
	}

	// Direct check for guardTypedPointer on a struct layout with AllocSize > 0.
	const allocSize = uint32(32)
	structProg := NewProgram("ptr_struct_guard")
	structProg.ClassLayouts["Pair"] = &ClassLayout{
		Name:         "Pair",
		IsStruct:     true,
		AllocSize:    allocSize,
		FieldOffsets: map[string]int32{"__joss_cls": 0, "x": 8, "y": 16},
		FieldTypes:   map[string]typesystem.Type{"x": typesystem.Parse("int"), "y": typesystem.Parse("int")},
	}
	elemType := StructType("Pair", nil)
	sfn := NewFunction("check_struct", TypeVoid)
	param := sfn.AddParam("p", PtrType(elemType))
	structProg.AddFunction(sfn)

	l := &Lowerer{prog: structProg, currentFn: sfn, currBlock: sfn.EntryBlock}
	l.guardTypedPointer(param, elemType, 12)
	l.currBlock.AddInstruction(&LoadFieldInst{Dest: sfn.NewTemp(TypeI64, "x"), Obj: param, FieldName: "x"})
	l.currBlock.SetTerminator(&ReturnTerminator{})

	assertSplitGuards(t, sfn, 1)
	if err := NewVerifier().Verify(structProg); err != nil {
		t.Fatalf("struct guard IR verification failed: %v", err)
	}

	foundUpperBound := false
	wantLimit := int64((1 << 48) - int64(allocSize))
	for _, blk := range sfn.Blocks {
		if !strings.HasPrefix(blk.Label, "nonnull_pointer") {
			continue
		}
		for _, inst := range blk.Instructions {
			if cmp, ok := inst.(*CompareInst); ok && cmp.Op == OpCmpLe {
				if c, ok := cmp.Right.(*ConstInt); ok && c.Val == wantLimit {
					foundUpperBound = true
				}
			}
		}
	}
	if !foundUpperBound {
		t.Fatalf("expected upper bound check ptr <= %d in nonnull_pointer block:\n%s", wantLimit, structProg.Dump())
	}
}
