package native

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// BackendSeedReloc captures an unresolved JIT relocation carried in the compressed seed artifact.
type BackendSeedReloc struct {
	RefOp         string
	RefVariant    int
	Kind          uint32
	PatchOffset   int
	TargetLabel   string
	TargetOff     uint32
	IATSlot       int
	DynamicIATKey string
}

// BackendSeedImport records a dynamic DLL/dylib import needed by the compiled seed image.
type BackendSeedImport struct {
	DLL    string
	Symbol string
}

// BackendSeedPayload holds a position-independent JIT seed image for one (OS, Arch) target
// alongside exact .data offsets of JossBackendMailbox fields.
type BackendSeedPayload struct {
	OS             string
	Arch           string
	Text           []byte
	ROData         []byte
	PendingRelocs  []BackendSeedReloc
	DynamicImports []BackendSeedImport
	ModeOff        int
	ReqPtrOff      int
	ReqLenOff      int
	OutPtrOff      int
	OutCapOff      int
	OutLenOff      int
	HeldPtrOff     int
	HeldLenOff     int
}

// StripMailboxStaticInit removes zero-initializations for JossBackendMailbox::$* from
// __joss_init_static_globals so the host Go process can populate the mailbox before CallFunc0.
func StripMailboxStaticInit(prog *ir.Program) {
	if prog == nil {
		return
	}
	initFn := prog.Functions["__joss_init_static_globals"]
	if initFn == nil {
		return
	}
	for _, blk := range initFn.Blocks {
		kept := make([]ir.Instruction, 0, len(blk.Instructions))
		for _, inst := range blk.Instructions {
			if st, ok := inst.(*ir.GlobalStoreInst); ok && strings.HasPrefix(st.GlobalName, "JossBackendMailbox::$") {
				continue
			}
			kept = append(kept, inst)
		}
		blk.Instructions = kept
	}
}

func capturePendingSeedReloc(r machineReloc) BackendSeedReloc {
	op := ""
	variant := 0
	if r.reference != nil {
		if refOp, refVar, ok := leaf.ReferenceKeyOf(r.reference); ok {
			op = refOp
			variant = int(refVar)
		}
	}
	return BackendSeedReloc{
		RefOp:         op,
		RefVariant:    variant,
		Kind:          uint32(r.kind),
		PatchOffset:   r.patchOffset,
		TargetLabel:   r.targetLabel,
		TargetOff:     r.targetOff,
		IATSlot:       int(r.iatSlot),
		DynamicIATKey: r.dynamicIATKey,
	}
}

func resolveLocalTextRelocsAndCaptureRest(text []byte, relocs []machineReloc, labels map[string]int, arm64 bool, darwin bool) ([]BackendSeedReloc, error) {
	var textOnly []machineReloc
	var pending []BackendSeedReloc
	for _, r := range relocs {
		if r.kind == relocBranch || (r.kind == relocTextLabel && (!arm64 || darwin)) {
			textOnly = append(textOnly, r)
		} else if r.kind == relocTextLabel && arm64 && !darwin {
			off, ok := labels[r.targetLabel]
			if !ok {
				return nil, fmt.Errorf("símbolo nativo no resuelto: %s", r.targetLabel)
			}
			deferred := r
			deferred.targetOff = uint32(off)
			deferred.targetLabel = ""
			pending = append(pending, capturePendingSeedReloc(deferred))
		} else {
			pending = append(pending, capturePendingSeedReloc(r))
		}
	}
	if err := (imageRelocations{
		text:   0,
		labels: labels,
		arm64:  arm64,
		pie:    darwin,
	}).apply(text, textOnly); err != nil {
		return nil, err
	}
	return pending, nil
}

// EmitBackendSeedPayload lowers and compiles a seed program in JIT mode for any target (OS, Arch),
// resolving internal text transfers and returning unresolved section/import relocations plus mailbox offsets.
func EmitBackendSeedPayload(prog *ir.Program, target Target) (*BackendSeedPayload, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil seed program")
	}
	var textBytes, rodataBytes []byte
	var rawRelocs []machineReloc
	var labels map[string]int
	var dynImports []PEImportSpec
	isARM64 := target.Arch == "arm64"
	if isARM64 {
		b := NewARM64Builder(target, false)
		if err := b.emitProgram(prog, true); err != nil {
			return nil, err
		}
		textBytes = append([]byte(nil), b.text.Bytes()...)
		rodataBytes = append([]byte(nil), b.rodata.Bytes()...)
		rawRelocs = b.relocs
		labels = b.labels
		dynImports = b.dynamicImports
	} else {
		b := NewMachineCodeBuilder(target, false)
		b.isJITMode = true
		if err := b.emitSharedCode(prog); err != nil {
			return nil, err
		}
		textBytes = append([]byte(nil), b.text.Bytes()...)
		rodataBytes = append([]byte(nil), b.rodata.Bytes()...)
		rawRelocs = b.relocs
		labels = b.labels
		dynImports = b.dynamicImports
	}

	pending, err := resolveLocalTextRelocsAndCaptureRest(textBytes, rawRelocs, labels, isARM64, target.OS == "darwin")
	if err != nil {
		return nil, fmt.Errorf("seed local text relocation failed for %s: %w", target, err)
	}

	readGlobalOff := func(field string) (int, error) {
		g := prog.Globals["JossBackendMailbox::$"+field]
		if g == nil || g.DataOffset < nativeGlobalDataStart || g.DataOffset+8 > nativeGlobalDataEnd {
			return 0, fmt.Errorf("mailbox field %q missing or unmapped in %s globals", field, target)
		}
		return int(g.DataOffset), nil
	}
	modeOff, err := readGlobalOff("mode")
	if err != nil {
		return nil, err
	}
	reqPtrOff, err := readGlobalOff("reqPtr")
	if err != nil {
		return nil, err
	}
	reqLenOff, err := readGlobalOff("reqLen")
	if err != nil {
		return nil, err
	}
	outPtrOff, err := readGlobalOff("outPtr")
	if err != nil {
		return nil, err
	}
	outCapOff, err := readGlobalOff("outCap")
	if err != nil {
		return nil, err
	}
	outLenOff, err := readGlobalOff("outLen")
	if err != nil {
		return nil, err
	}
	heldPtrOff, err := readGlobalOff("heldPtr")
	if err != nil {
		return nil, err
	}
	heldLenOff, err := readGlobalOff("heldLen")
	if err != nil {
		return nil, err
	}

	imports := make([]BackendSeedImport, len(dynImports))
	for i, imp := range dynImports {
		imports[i] = BackendSeedImport{DLL: imp.DLL, Symbol: imp.Symbol}
	}

	return &BackendSeedPayload{
		OS:             target.OS,
		Arch:           target.Arch,
		Text:           textBytes,
		ROData:         rodataBytes,
		PendingRelocs:  pending,
		DynamicImports: imports,
		ModeOff:        modeOff,
		ReqPtrOff:      reqPtrOff,
		ReqLenOff:      reqLenOff,
		OutPtrOff:      outPtrOff,
		OutCapOff:      outCapOff,
		OutLenOff:      outLenOff,
		HeldPtrOff:     heldPtrOff,
		HeldLenOff:     heldLenOff,
	}, nil
}
