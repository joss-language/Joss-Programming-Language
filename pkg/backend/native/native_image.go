package native

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

// Each compilation owns one image. File and memory publishers consume
// the same labels, constants, imports and relocation records.
type nativeImage struct {
	prog              *ir.Program
	symbols           imageSymbols
	registers         registerWriter
	text, rodata      bytes.Buffer
	labels            map[string]int
	stringPool        map[string]uint32
	relocs            []machineReloc
	dynamicImports    []PEImportSpec
	dynamicImportSeen map[string]bool
	dynamicIATRVAs    map[string]uint32
	elfRelocs         []ELFRelocPatch
	asmListing        strings.Builder
}

func newNativeImage() nativeImage {
	image := nativeImage{labels: make(map[string]int), stringPool: make(map[string]uint32)}
	for _, s := range []string{"", "\n", "null", "true", "false", "Panic: "} {
		image.internString(s)
	}
	return image
}

func (b *nativeImage) registerDynamicImport(dll, symbol string) string {
	key := PEImportKey(dll, symbol)
	if b.dynamicImportSeen == nil {
		b.dynamicImportSeen = make(map[string]bool)
	}
	if !b.dynamicImportSeen[key] {
		b.dynamicImportSeen[key] = true
		b.dynamicImports = append(b.dynamicImports, PEImportSpec{DLL: dll, Symbol: symbol})
	}
	return key
}

func (b *nativeImage) internString(s string) uint32 {
	if off, exists := b.stringPool[s]; exists {
		return off
	}
	off := uint32(b.rodata.Len())
	b.rodata.WriteString(s)
	b.rodata.WriteByte(0)
	b.stringPool[s] = off
	return off
}

func (b *nativeImage) defineLabel(name string) {
	b.labels[name] = b.text.Len()
	b.asmListing.WriteString(fmt.Sprintf("%s: ; [offset 0x%04x]\n", name, b.text.Len()))
}

func (b *nativeImage) emitPlannedBranch(op string, variant uint32, label string) {
	if b.registers.err != nil {
		return
	}
	plan := b.registers.reference(&b.text, op, variant)
	if plan == nil {
		return
	}
	b.relocs = append(b.relocs, machineReloc{kind: relocBranch, reference: plan, patchOffset: b.text.Len() - 4, targetLabel: label})
	if op == "arm64.zero" {
		fmt.Fprintf(&b.asmListing, "    %s x%d, %s\n", plan.Mnemonic(), variant, label)
	} else {
		fmt.Fprintf(&b.asmListing, "    %s %s\n", plan.Mnemonic(), label)
	}
}
