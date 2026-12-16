package native

import (
	"bytes"
	"testing"
)

func TestRelocationRejectsMalformedAMD64Targets(t *testing.T) {
	l := imageRelocations{text: 4, data: ^uint32(0), rodata: ^uint32(0), labels: map[string]int{"before": -1, "after": 5}, iat: []uint32{16}}
	for _, r := range []machineReloc{
		{kind: 255}, {kind: relocIAT, iatSlot: -1}, {kind: relocIAT, iatSlot: 1},
		{kind: relocData, targetOff: 1}, {kind: relocROData, targetOff: 1},
		{kind: relocTextLabel, targetLabel: "before"}, {kind: relocTextLabel, targetLabel: "after"},
		{kind: relocDynamicIAT, dynamicIATKey: "missing"}, {kind: relocData, patchOffset: -1}, {kind: relocData, patchOffset: 1},
		{kind: relocBranch, targetLabel: "before"},
	} {
		code := make([]byte, 4)
		if err := l.apply(code, []machineReloc{r}); err == nil || !bytes.Equal(code, make([]byte, 4)) {
			t.Errorf("invalid relocation accepted or changed text: %+v", r)
		}
	}
	l.text = ^uint32(0)
	if l.apply(make([]byte, 4), []machineReloc{{kind: relocIAT}}) == nil {
		t.Fatal("text overflow")
	}
}

func TestELFAMD64ImportSlots(t *testing.T) {
	imports := []ELFImportSpec{{Library: "c", Symbol: "puts"}}
	patch := ELFRelocPatch{TextOffset: 2, Symbol: "puts"}
	code := []byte{0xff, 0x15, 0, 0, 0, 0}
	layout := PrepareDynamicELFLayout(len(code), 0, 1)
	image, err := emitELF64DynamicExecutable(layout, code, nil, 0, imports, []ELFRelocPatch{patch}, "amd64")
	if err != nil || len(image) == 0 {
		t.Fatalf("valid import: %v", err)
	}
	for _, tc := range []struct {
		p       ELFRelocPatch
		code    []byte
		imports []ELFImportSpec
		size    uint32
	}{
		{patch, code, nil, 0},
		{patch, code, imports, ^uint32(0)},
		{patch, code[:5], imports, 0},
		{patch, make([]byte, 6), imports, 0},
		{patch, []byte{0xff, 0x15, 1, 0, 0, 0}, imports, 0},
		{ELFRelocPatch{Symbol: "unknown", TextOffset: 2}, code, imports, 0},
		{ELFRelocPatch{Symbol: "puts", TextOffset: 2, IsARM64: true}, code, imports, 0},
		{ELFRelocPatch{Symbol: "puts", TextOffset: ^uint32(0)}, code, imports, 0},
	} {
		got, err := emitELF64DynamicExecutable(layout, tc.code, nil, tc.size, tc.imports, []ELFRelocPatch{tc.p}, "amd64")
		if err == nil || got != nil {
			t.Errorf("published invalid import %+v", tc)
		}
	}
	if !bytes.Equal(code, []byte{0xff, 0x15, 0, 0, 0, 0}) {
		t.Fatal("modified input text")
	}
}
