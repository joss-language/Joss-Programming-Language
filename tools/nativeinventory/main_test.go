package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInventoryUsesSourceStructure(t *testing.T) {
	root := t.TempDir()
	file := func(name, text string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	inv := inventory{Operations: map[string]*operation{}}
	amd := file("machine_code_x86_64.go", `package native
 import ("unsafe"; "github.com/jossecurity/joss/pkg/pluginruntime")
 func(b *MachineCodeBuilder) emitProbe(){ b.defineLabel("fn_Probe"); b.emitBytes(1); b.emitCallLabel("fn_Leaf"); b.emitCallLabel(target); b.patch() }
 func(b *MachineCodeBuilder) patch(){ /* b.emitBytes(42) */ }
 func Entry(){ NewMachineCodeBuilder(); _=&ir.CallRuntimeInst{Func:"Probe"}; _=&other.CallRuntimeInst{Func:"Leaf"} }
 func NewMachineCodeBuilder(){}
 `)
	arm := file("machine_code_aarch64.go", `package native
 func(b *ARM64Builder) emitProbe(){ b.defineLabel("Probe"); b.emitInst(1) }
 `)
	for _, path := range []string{amd, arm} {
		if err := inv.scanGo("pkg/backend/native", path); err != nil {
			t.Fatal(err)
		}
	}
	ir := file("lower.go", `package ir
 func synth(){ NewFunction("dispatch",TypeVoid); _=CallRuntimeInst{Func:"Probe"}; _=CallIndirectInst{CalleeVal:closure} }
 `)
	if err := inv.scanGo("pkg/ir", ir); err != nil {
		t.Fatal(err)
	}
	asm := file("call_unix_amd64.s", "TEXT ·bridge(SB), NOSPLIT, $0-16\n")
	if err := inv.scanAssembly(asm); err != nil {
		t.Fatal(err)
	}
	joss := file("library.joss", `extern "C" library "demo" {
 private func external(): int
 }
 public func Leaf(): int { return 4 }
 public func consume(): int { unsafe { Plugin::call("demo","test") } return Probe() }
 `)
	owners, uses := map[string][]string{}, map[string][]string{}
	if err := inv.scanStd(joss, owners, uses); err != nil {
		t.Fatal(err)
	}
	if err := inv.resolve(owners, uses, nil); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"go.plugin", "go.unsafe", "joss.plugin", "joss.unsafe", "joss.extern"} {
		if len(inv.Privileges[kind]) != 1 {
			t.Fatalf("expected one privileged source for %s", kind)
		}
	}
	want := func(id string) *operation {
		t.Helper()
		op := inv.Operations[id]
		if op == nil {
			t.Fatalf("missing %s", id)
		}
		return op
	}
	if !slices.Equal(want("native:Entry").Variants[0].Refs, []string{"Probe"}) {
		t.Fatal("qualified IR call lost or foreign type indexed")
	}
	op := want("symbol:Probe")
	if len(op.Variants) != 2 || !slices.Contains(op.Callers, "ir:synth") || !slices.Contains(op.Callers, joss+":consume") {
		t.Fatalf("unexpected symbol: %+v", op)
	}
	if len(want("symbol:Leaf").Owners) != 1 || len(want("ir:synth").Variants[0].Dynamic) != 1 {
		t.Fatal("missing owner or dynamic call")
	}
	want("symbol:dispatch")
	if want("jit:bridge").Variants[0].Platform != "unix/amd64" || want("extern:external").Variants[0].Library != "demo" {
		t.Fatal("platform or library lost")
	}
	if !slices.Contains(want("native:NewMachineCodeBuilder").Callers, "native:Entry") {
		t.Fatal("constructor not tracked")
	}
	if len(want("native:Builder.patch").Variants[0].Emission) != 0 {
		t.Fatal("comment treated as code")
	}
	if len(want("native:Builder.emitProbe").Variants) != 2 {
		t.Fatal("architectures not grouped")
	}
}

func TestInventoryRejectsUnreviewedOrRetiredEmission(t *testing.T) {
	for _, test := range []struct {
		id      string
		v       variant
		retired string
	}{
		{"native:old", variant{}, "native:old"},
		{"native:caller", variant{Calls: []string{"native:old"}}, "native:old"},
		{"native:caller", variant{Refs: []string{"fn_old"}}, "symbol:old"},
	} {
		inv := inventory{Operations: map[string]*operation{}}
		inv.add(test.id, &test.v)
		err := inv.resolve(nil, nil, map[string]review{test.retired: {Family: "instructions", Status: "retired", Evidence: []string{"fixture"}}})
		if err == nil || !strings.Contains(err.Error(), "retired") {
			t.Errorf("accepted retired path: %+v", test)
		}
	}
	inv := inventory{Operations: map[string]*operation{}}
	inv.add("native:new", &variant{Source: "new.go:emit", Emission: map[string]int{"emitBytes": 2}})
	if inv.checkEmission(nil) == nil {
		t.Fatal("unclassified emission accepted")
	}
	if inv.checkEmission(map[string]map[string]int{"new.go:emit": {"emitBytes": 1}}) == nil {
		t.Fatal("extra raw call accepted")
	}
	if err := inv.checkEmission(map[string]map[string]int{"new.go:emit": {"emitBytes": 2}}); err != nil {
		t.Fatal(err)
	}
}
func TestFrozenReferenceMetadata(t *testing.T) {
	data, err := os.ReadFile("../../migration/native-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Source, Compiler, Build, SHA256 string
		Probe                           struct{ Expected struct{ Stdout string } }
	}
	if err = json.Unmarshal(data, &ref); err != nil {
		t.Fatal(err)
	}
	if len(ref.Source) != 40 || len(ref.SHA256) != 64 || ref.Compiler == "" || ref.Build == "" || ref.Probe.Expected.Stdout != "42\n4\ntwo\n" {
		t.Fatal("incomplete reference metadata")
	}
}

func TestSelectionIsSeparateFromManualEmission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "select.go")
	const source = `package native
 func Select(){
 b.emitX64Form("A")
 b.emitX64Form("B")
 b.emitX64MoveInt(0,1)
 b.emitX64Choice("Push",1)
 b.registers.selectForm(&b.text,"arm64.CmpImm",1,4096)
 b.registers.write(&b.text,"arm64.Add")
 b.registers.block(&b.text,"copy")
 b.registers.frame(&b.text,&b.asmListing,"arm64",32,true)
 other.write()
 b.emitBytes(1)
 }`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	inv := inventory{Operations: map[string]*operation{}}
	if err := inv.scanGo("pkg/backend/native", path); err != nil {
		t.Fatal(err)
	}
	v := inv.Operations["native:Select"].Variants[0]
	if !maps.Equal(v.Selection, map[string]int{"emitX64Form": 2, "emitX64Choice": 1, "emitX64MoveInt": 1, "registers.selectForm": 1, "registers.write": 1, "registers.block": 1, "registers.frame": 1}) || !maps.Equal(v.Emission, map[string]int{"emitBytes": 1}) {
		t.Fatalf("unexpected classification: %+v", v)
	}
}

func TestPlanDependenciesAndConditionalReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plans.go")
	const source = `package native
 func (b *MachineCodeBuilder) build(){
   out := &b.text
   b.registers.futurePlan(out, b.emitCallLabel)
   b.registers.fail(err)
   b.emitJeLabel("fn_skip")
   b.emitJneLabel(target)
 }
 func (b *MachineCodeBuilder) emitCallLabel(label string){}
 func (w *registerWriter) futurePlan(out any, invoke func(string)){ invoke("fn_run"); call("unrelated") }
 func (w *registerWriter) fail(err error){}
 `
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	inv := inventory{Operations: map[string]*operation{}}
	if err := inv.scanGo("pkg/backend/native", path); err != nil {
		t.Fatal(err)
	}
	if err := inv.resolve(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	build := inv.Operations["native:Builder.build"].Variants[0]
	if !maps.Equal(build.Selection, map[string]int{"registers.futurePlan": 1}) ||
		!slices.Equal(build.Calls, []string{"native:Builder.emitCallLabel", "native:registerWriter.fail", "native:registerWriter.futurePlan"}) ||
		!slices.Equal(build.Refs, []string{"fn_skip"}) || !slices.Contains(build.Dynamic, "emitJneLabel(target)") {
		t.Fatalf("missing caller dependencies: %+v", build)
	}
	plan := inv.Operations["native:registerWriter.futurePlan"]
	if !slices.Equal(plan.Callers, []string{"native:Builder.build"}) || !slices.Equal(plan.Variants[0].Refs, []string{"fn_run"}) {
		t.Fatalf("missing callback dependencies: %+v", plan)
	}
}

func TestPublishedRuntimeBindings(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", manifest))
	if err != nil {
		t.Fatal(err)
	}
	var inv inventory
	if err = json.Unmarshal(data, &inv); err != nil {
		t.Fatal(err)
	}
	for alias, source := range map[string]string{
		"__joss_managed_heap_allocate":  "std/mem/managed_heap.joss:__joss_managed_heap_allocate",
		"__joss_managed_arena_allocate": "std/mem/managed_heap.joss:__joss_managed_arena_allocate",
		"joss_word_equal":               "std/mem/managed_string.joss:__joss_managed_string_word_equal",
		"joss_box_value":                "std/mem/box.joss:__joss_box_value",
		"Socket_accept":                 "std/net/socket_object.joss:__joss_accept_socket",
		"__joss_rt_strlen":              "std/mem/managed_string.joss:__joss_managed_string_length",
	} {
		op := inv.Operations["symbol:"+alias]
		if strings.HasPrefix(source, "std/mem/managed_heap.joss:") && (op == nil || op.Family != "memory") {
			t.Fatalf("missing memory family for %s", alias)
		}
		if op == nil || !slices.Contains(op.Owners, source) || len(op.Callers) == 0 {
			t.Fatalf("missing runtime binding or caller for %s: %+v", alias, op)
		}
	}
	clock := inv.Operations["symbol:time"]
	if clock == nil || len(clock.Owners) != 2 || len(clock.Variants) != 4 {
		t.Fatalf("clock variants lost: %+v", clock)
	}
	for _, key := range []string{"__joss_decimal_truthy", "__joss_decimal_format"} {
		op := inv.Operations["symbol:"+key]
		if op == nil || !slices.ContainsFunc(op.Variants, func(v *variant) bool {
			return v.Binding == "missing-decimal-error" && !slices.Contains(op.Owners, v.Source)
		}) {
			t.Fatalf("decimal error mistaken for owner: %s", key)
		}
		source := "std/math/decimal.joss:" + key
		if !slices.Equal(op.Owners, []string{source}) || !slices.ContainsFunc(op.Variants, func(v *variant) bool {
			return v.Binding == "decimal-library" && v.Source == source && slices.Contains(v.Labels, "fn_"+key)
		}) {
			t.Fatalf("decimal production owner missing: %s", key)
		}
	}
}

func TestMigrationMatrixGeneration(t *testing.T) {
	inv := &inventory{
		Privileges: map[string]map[string]int{
			"joss.unsafe": {"std/mem/arena.joss": 1},
		},
		Families: map[string]family{
			"runtime":  {Category: "Runtime", Phase: "3", Destination: "std/mem", Contract: "Verified memory"},
			"encoding": {Category: "ISA", Phase: "5", Destination: "std/compiler/native/isa", Contract: "Declarative"},
		},
		Operations: map[string]*operation{
			"symbol:foo": {
				Family: "runtime",
				Status: "migrated",
				Variants: []*variant{
					{Platform: "x86-64", Selection: map[string]int{"selectForm": 2}},
					{Platform: "aarch64", Selection: map[string]int{"selectForm": 1}},
				},
			},
			"native:bar": {
				Family: "encoding",
				Status: "pending",
				Variants: []*variant{
					{Platform: "x86-64", Emission: map[string]int{"emitBytes": 3}},
				},
			},
		},
	}
	limits := map[string]map[string]int{
		"pkg/jit/call_unix_amd64.s:callFunc0": {"TEXT": 1},
	}
	out := string(renderMatrix(inv, limits))
	for _, want := range []string{
		"# Joss Native Migration Matrix",
		"| Total tracked operations | 2 |",
		"| Migrated operations | 1 |",
		"| Verified completion (migrated + retired) | 50.00% |",
		"| `runtime` | Runtime | `3` | `std/mem` | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 0 | 3 | 0 | Verified memory |",
		"| `encoding` | ISA | `5` | `std/compiler/native/isa` | 1 | 0 | 0 | 0 | 1 | 1 | 0 | 0 | 0 | 3 | Declarative |",
		"| `pkg/jit/call_unix_amd64.s:callFunc0` | `TEXT=1` |",
		"| `joss.unsafe` | 1 | 1 |",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("matrix output missing %q:\n%s", want, out)
		}
	}
}
