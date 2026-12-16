package native

import (
	"bytes"
	"encoding/binary"
	"fmt"

	leaf "github.com/jossecurity/joss/std/compiler/native"
)

const (
	elfBaseAddr  uint64 = 0x00400000
	elfPageAlign uint32 = 0x1000
	elfTextRVA   uint32 = 0x1000
)

// ELFImageLayout holds the computed RVAs for a Linux x86_64 static ELF64 executable.
type ELFImageLayout struct {
	TextRVA   uint32
	RODataRVA uint32
	DataRVA   uint32
}

// PrepareELFLayout computes the section virtual offsets for a Linux x86_64 ELF64 binary.
func PrepareELFLayout(textLen int, rodataLen int) *ELFImageLayout {
	rodataRVA := alignUpU32(elfTextRVA+uint32(textLen), 16)
	dataRVA := alignUpU32(rodataRVA+uint32(rodataLen)+16, elfPageAlign)
	return &ELFImageLayout{
		TextRVA:   elfTextRVA,
		RODataRVA: rodataRVA,
		DataRVA:   dataRVA,
	}
}

// PrepareDynamicELFLayout reserves space for .interp, .dynstr, .dynsym, .hash, .rela.dyn, and .dynamic
// before aligning DataRVA so text relocations and the emitted RW segment always agree.
func PrepareDynamicELFLayout(textLen int, rodataLen int, dynamicImportCount int) *ELFImageLayout {
	rodataRVA := alignUpU32(elfTextRVA+uint32(textLen), 16)
	reserve := uint32(512 + dynamicImportCount*128)
	dataRVA := alignUpU32(rodataRVA+uint32(rodataLen)+16+reserve, elfPageAlign)
	return &ELFImageLayout{
		TextRVA:   elfTextRVA,
		RODataRVA: rodataRVA,
		DataRVA:   dataRVA,
	}
}

// EmitELF64Executable serializes a Linux x86_64 or arm64 ELF64 executable.
func EmitELF64Executable(layout *ELFImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, arch ...string) []byte {
	var out bytes.Buffer

	// ELF64 Header (64 bytes) + 2 Program Headers (2 * 56 = 112 bytes) = 176 bytes, padded to 0x1000
	codeSegmentEnd := layout.RODataRVA + uint32(len(rodataBytes))
	if len(rodataBytes) == 0 {
		codeSegmentEnd = layout.RODataRVA + 1
	}
	codeSegmentFileSize := codeSegmentEnd

	dataFileOffset := layout.DataRVA

	eMachine := uint16(0x3E) // EM_X86_64
	if len(arch) > 0 && (arch[0] == "arm64" || arch[0] == "aarch64") {
		eMachine = 0xB7 // EM_AARCH64
	} else if len(arch) > 0 && arch[0] == "arm" {
		eMachine = 0x28 // EM_ARM
	}

	// 1. ELF64 Header (64 bytes)
	out.Write([]byte{0x7F, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})      // e_ident (ELF64, Little-Endian, SYSV)
	_ = binary.Write(&out, binary.LittleEndian, uint16(2))                          // e_type = ET_EXEC
	_ = binary.Write(&out, binary.LittleEndian, eMachine)                           // e_machine
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))                          // e_version = EV_CURRENT
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(layout.TextRVA)) // e_entry
	_ = binary.Write(&out, binary.LittleEndian, uint64(64))                         // e_phoff = 64
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))                          // e_shoff = 0
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                          // e_flags = 0
	_ = binary.Write(&out, binary.LittleEndian, uint16(64))                         // e_ehsize = 64
	_ = binary.Write(&out, binary.LittleEndian, uint16(56))                         // e_phentsize = 56
	_ = binary.Write(&out, binary.LittleEndian, uint16(2))                          // e_phnum = 2 (Code+ROData, Data)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                          // e_shentsize = 0
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                          // e_shnum = 0
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                          // e_shstrndx = 0

	// 2. Program Header 0: PT_LOAD (PF_R | PF_X = 5) covering headers + .text + .rodata
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))                   // p_type = PT_LOAD
	_ = binary.Write(&out, binary.LittleEndian, uint32(5))                   // p_flags = PF_R | PF_X
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))                   // p_offset = 0
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr)                 // p_vaddr
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr)                 // p_paddr
	_ = binary.Write(&out, binary.LittleEndian, uint64(codeSegmentFileSize)) // p_filesz
	_ = binary.Write(&out, binary.LittleEndian, uint64(codeSegmentFileSize)) // p_memsz
	_ = binary.Write(&out, binary.LittleEndian, uint64(elfPageAlign))        // p_align

	// 3. Program Header 1: PT_LOAD (PF_R | PF_W = 6) covering .data
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))                          // p_type = PT_LOAD
	_ = binary.Write(&out, binary.LittleEndian, uint32(6))                          // p_flags = PF_R | PF_W
	_ = binary.Write(&out, binary.LittleEndian, uint64(dataFileOffset))             // p_offset
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(layout.DataRVA)) // p_vaddr
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(layout.DataRVA)) // p_paddr
	_ = binary.Write(&out, binary.LittleEndian, uint64(dataSize))                   // p_filesz
	_ = binary.Write(&out, binary.LittleEndian, uint64(dataSize))                   // p_memsz
	_ = binary.Write(&out, binary.LittleEndian, uint64(elfPageAlign))               // p_align

	// Pad up to .text offset (0x1000)
	if uint32(out.Len()) < layout.TextRVA {
		out.Write(make([]byte, int(layout.TextRVA)-out.Len()))
	}

	// Write .text
	out.Write(textBytes)

	// Pad up to .rodata offset
	if uint32(out.Len()) < layout.RODataRVA {
		out.Write(make([]byte, int(layout.RODataRVA)-out.Len()))
	}

	// Write .rodata
	out.Write(rodataBytes)
	if len(rodataBytes) == 0 {
		out.WriteByte(0)
	}

	// Pad up to .data offset
	if uint32(out.Len()) < dataFileOffset {
		out.Write(make([]byte, int(dataFileOffset)-out.Len()))
	}

	// Write .data (zero-initialized)
	out.Write(make([]byte, dataSize))

	return out.Bytes()
}

// ELFImportSpec describes a dynamic shared library symbol imported via .dynsym/.rela.dyn/.got.
type ELFImportSpec struct {
	Library string
	Symbol  string
}

// ELFRelocPatch records a 32-bit PC-relative or GOT-slot patch offset in .text for ELF64 dynamic imports.
type ELFRelocPatch struct {
	TextOffset uint32
	Symbol     string
	IsARM64    bool
}

// EmitELF64DynamicExecutable serializes a Linux x86_64 or arm64 ELF64 executable with
// PT_INTERP, PT_DYNAMIC, .dynsym, .dynstr, .hash, .rela.dyn, and .got for dynamic ExternCallInst linking.
// This compatibility API panics on invalid relocations. Compiler callers
// use the checked implementation and propagate the error before publication.
func EmitELF64DynamicExecutable(layout *ELFImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, imports []ELFImportSpec, patches []ELFRelocPatch, arch string) []byte {
	image, err := emitELF64DynamicExecutable(layout, textBytes, rodataBytes, dataSize, imports, patches, arch)
	if err != nil {
		panic(err)
	}
	return image
}

func emitELF64DynamicExecutable(layout *ELFImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, imports []ELFImportSpec, patches []ELFRelocPatch, arch string) ([]byte, error) {
	if len(imports) == 0 && len(patches) > 0 {
		return nil, fmt.Errorf("ELF patches require imports")
	}
	if len(imports) == 0 {
		return EmitELF64Executable(layout, textBytes, rodataBytes, dataSize, arch), nil
	}

	isARM64 := (arch == "arm64" || arch == "aarch64")
	eMachine := uint16(0x3E) // EM_X86_64
	interpStr := "/lib64/ld-linux-x86-64.so.2\x00"
	relocType := uint64(6) // R_X86_64_GLOB_DAT
	if isARM64 {
		eMachine = 0xB7 // EM_AARCH64
		interpStr = "/lib/ld-linux-aarch64.so.1\x00"
		relocType = 1025 // R_AARCH64_GLOB_DAT
	}

	// Deduplicate libraries and symbols
	var libs []string
	libSeen := make(map[string]bool)
	var syms []string
	symIdxMap := make(map[string]int)
	for _, imp := range imports {
		lib := imp.Library
		if len(lib) >= 4 && (lib[len(lib)-4:] == ".dll" || lib[len(lib)-4:] == ".DLL") {
			continue
		}
		if lib == "" || lib == "c" || lib == "libc" {
			lib = "libc.so.6"
		} else if lib == "sqlite3" || lib == "libsqlite3" {
			lib = "libsqlite3.so.0"
		}
		if !libSeen[lib] {
			libSeen[lib] = true
			libs = append(libs, lib)
		}
		if imp.Symbol != "" {
			if _, ok := symIdxMap[imp.Symbol]; !ok {
				symIdxMap[imp.Symbol] = len(syms) + 1 // 1-based index in .dynsym
				syms = append(syms, imp.Symbol)
			}
		}
	}

	// Build .dynstr
	var dynstr bytes.Buffer
	dynstr.WriteByte(0)
	libNameOff := make([]uint32, len(libs))
	for i, l := range libs {
		libNameOff[i] = uint32(dynstr.Len())
		dynstr.WriteString(l)
		dynstr.WriteByte(0)
	}
	symNameOff := make([]uint32, len(syms))
	for i, s := range syms {
		symNameOff[i] = uint32(dynstr.Len())
		dynstr.WriteString(s)
		dynstr.WriteByte(0)
	}

	// Build .dynsym (null entry + 24 bytes per symbol)
	var dynsym bytes.Buffer
	dynsym.Write(make([]byte, 24))
	for i := range syms {
		_ = binary.Write(&dynsym, binary.LittleEndian, symNameOff[i]) // st_name
		dynsym.WriteByte(0x12)                                        // st_info: STB_GLOBAL(1)<<4 | STT_FUNC(2)
		dynsym.WriteByte(0)                                           // st_other
		_ = binary.Write(&dynsym, binary.LittleEndian, uint16(0))     // st_shndx = SHN_UNDEF
		_ = binary.Write(&dynsym, binary.LittleEndian, uint64(0))     // st_value
		_ = binary.Write(&dynsym, binary.LittleEndian, uint64(0))     // st_size
	}

	// Build .hash (minimal SysV hash: 1 bucket, nchain = len(syms)+1)
	var elfHash bytes.Buffer
	nchain := uint32(len(syms) + 1)
	_ = binary.Write(&elfHash, binary.LittleEndian, uint32(1)) // nbucket
	_ = binary.Write(&elfHash, binary.LittleEndian, nchain)    // nchain
	if len(syms) > 0 {
		_ = binary.Write(&elfHash, binary.LittleEndian, uint32(1))
	} else {
		_ = binary.Write(&elfHash, binary.LittleEndian, uint32(0))
	}
	_ = binary.Write(&elfHash, binary.LittleEndian, uint32(0))
	for i := 1; i < len(syms); i++ {
		_ = binary.Write(&elfHash, binary.LittleEndian, uint32(i+1))
	}
	if len(syms) > 0 {
		_ = binary.Write(&elfHash, binary.LittleEndian, uint32(0))
	}

	// Place dynamic metadata right after .rodata in the RX segment, and .got at the end of .data
	metaBaseRVA := alignUpU32(layout.RODataRVA+uint32(len(rodataBytes))+16, 16)
	interpRVA := metaBaseRVA
	dynstrRVA := alignUpU32(interpRVA+uint32(len(interpStr)), 8)
	dynsymRVA := alignUpU32(dynstrRVA+uint32(dynstr.Len()), 8)
	hashRVA := alignUpU32(dynsymRVA+uint32(dynsym.Len()), 8)
	relaRVA := alignUpU32(hashRVA+uint32(elfHash.Len()), 8)
	relaSize := uint32(len(syms) * 24)
	dynamicRVA := alignUpU32(relaRVA+relaSize, 8)
	numDynEntries := len(libs) + 10
	dynamicSize := uint32(numDynEntries * 16)
	rxEndRVA := dynamicRVA + dynamicSize

	// Ensure DataRVA is page-aligned past rxEndRVA
	dataRVA := layout.DataRVA
	if dataRVA < alignUpU32(rxEndRVA, elfPageAlign) {
		dataRVA = alignUpU32(rxEndRVA, elfPageAlign)
	}
	if uint64(dataRVA)+((uint64(dataSize)+7)&^7)+uint64(len(syms))*8 > 1<<32-1 {
		return nil, fmt.Errorf("GOT exceeds ELF image range")
	}
	gotRVA := dataRVA + alignUpU32(dataSize, 8)
	totalDataSize := (gotRVA - dataRVA) + uint32(len(syms)*8)

	// Build .rela.dyn pointing to GOT slots
	var rela bytes.Buffer
	gotSlotVAddr := make(map[string]uint64, len(syms))
	for i, s := range syms {
		slotVAddr := elfBaseAddr + uint64(gotRVA) + uint64(i*8)
		gotSlotVAddr[s] = slotVAddr
		_ = binary.Write(&rela, binary.LittleEndian, slotVAddr)
		rInfo := (uint64(i+1) << 32) | relocType
		_ = binary.Write(&rela, binary.LittleEndian, rInfo)
		_ = binary.Write(&rela, binary.LittleEndian, int64(0))
	}

	// Patch .text relocations referencing GOT slots
	patchedText := append([]byte(nil), textBytes...)
	for _, p := range patches {
		slotVA, ok := gotSlotVAddr[p.Symbol]
		if !ok || p.IsARM64 != isARM64 {
			return nil, fmt.Errorf("invalid %s ELF relocation for %s", arch, p.Symbol)
		}
		if isARM64 {
			if err := patchARM64Address(patchedText, int(p.TextOffset), slotVA, 0, 0, false); err != nil {
				return nil, fmt.Errorf("ARM64 GOT %s: %w", p.Symbol, err)
			}
			continue
		}
		plan, err := leaf.Reference("amd64.import", 0)
		if err != nil {
			return nil, err
		}
		pc := elfBaseAddr + uint64(layout.TextRVA) + uint64(p.TextOffset)
		if err := plan.Patch("amd64", patchedText, int(p.TextOffset), int64(slotVA)-int64(pc)); err != nil {
			return nil, fmt.Errorf("AMD64 GOT %s: %w", p.Symbol, err)
		}
	}

	// Build .dynamic
	var dynamic bytes.Buffer
	writeDyn := func(tag uint64, val uint64) {
		_ = binary.Write(&dynamic, binary.LittleEndian, tag)
		_ = binary.Write(&dynamic, binary.LittleEndian, val)
	}
	for i := range libs {
		writeDyn(1, uint64(libNameOff[i])) // DT_NEEDED
	}
	writeDyn(4, elfBaseAddr+uint64(hashRVA))   // DT_HASH
	writeDyn(5, elfBaseAddr+uint64(dynstrRVA)) // DT_STRTAB
	writeDyn(6, elfBaseAddr+uint64(dynsymRVA)) // DT_SYMTAB
	writeDyn(7, elfBaseAddr+uint64(relaRVA))   // DT_RELA
	writeDyn(8, uint64(relaSize))              // DT_RELASZ
	writeDyn(9, 24)                            // DT_RELAENT
	writeDyn(10, uint64(dynstr.Len()))         // DT_STRSZ
	writeDyn(11, 24)                           // DT_SYMENT
	writeDyn(0, 0)                             // DT_NULL

	var out bytes.Buffer
	// ELF64 Header (64 bytes) + 4 Program Headers (4 * 56 = 224 bytes)
	out.Write([]byte{0x7F, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	_ = binary.Write(&out, binary.LittleEndian, uint16(2)) // ET_EXEC
	_ = binary.Write(&out, binary.LittleEndian, eMachine)
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(layout.TextRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(64))
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(64))
	_ = binary.Write(&out, binary.LittleEndian, uint16(56))
	_ = binary.Write(&out, binary.LittleEndian, uint16(4)) // 4 PHDRs: PT_LOAD(RX), PT_LOAD(RW), PT_INTERP, PT_DYNAMIC
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))

	// PHDR 0: PT_LOAD (RX)
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))
	_ = binary.Write(&out, binary.LittleEndian, uint32(5))
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr)
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr)
	_ = binary.Write(&out, binary.LittleEndian, uint64(rxEndRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(rxEndRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(elfPageAlign))

	// PHDR 1: PT_LOAD (RW)
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))
	_ = binary.Write(&out, binary.LittleEndian, uint32(6))
	_ = binary.Write(&out, binary.LittleEndian, uint64(dataRVA))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(dataRVA))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(dataRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(totalDataSize))
	_ = binary.Write(&out, binary.LittleEndian, uint64(totalDataSize))
	_ = binary.Write(&out, binary.LittleEndian, uint64(elfPageAlign))

	// PHDR 2: PT_INTERP
	_ = binary.Write(&out, binary.LittleEndian, uint32(3))
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))
	_ = binary.Write(&out, binary.LittleEndian, uint64(interpRVA))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(interpRVA))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(interpRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(len(interpStr)))
	_ = binary.Write(&out, binary.LittleEndian, uint64(len(interpStr)))
	_ = binary.Write(&out, binary.LittleEndian, uint64(1))

	// PHDR 3: PT_DYNAMIC
	_ = binary.Write(&out, binary.LittleEndian, uint32(2))
	_ = binary.Write(&out, binary.LittleEndian, uint32(6))
	_ = binary.Write(&out, binary.LittleEndian, uint64(dynamicRVA))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(dynamicRVA))
	_ = binary.Write(&out, binary.LittleEndian, elfBaseAddr+uint64(dynamicRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(dynamic.Len()))
	_ = binary.Write(&out, binary.LittleEndian, uint64(dynamic.Len()))
	_ = binary.Write(&out, binary.LittleEndian, uint64(8))

	padTo := func(target uint32) {
		if uint32(out.Len()) < target {
			out.Write(make([]byte, int(target)-out.Len()))
		}
	}

	padTo(layout.TextRVA)
	out.Write(patchedText)
	padTo(layout.RODataRVA)
	out.Write(rodataBytes)
	padTo(interpRVA)
	out.WriteString(interpStr)
	padTo(dynstrRVA)
	out.Write(dynstr.Bytes())
	padTo(dynsymRVA)
	out.Write(dynsym.Bytes())
	padTo(hashRVA)
	out.Write(elfHash.Bytes())
	padTo(relaRVA)
	out.Write(rela.Bytes())
	padTo(dynamicRVA)
	out.Write(dynamic.Bytes())
	padTo(dataRVA)
	out.Write(make([]byte, totalDataSize))

	return out.Bytes(), nil
}
