package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
)

const (
	macho64Magic   uint32 = 0xfeedfacf // MH_MAGIC_64
	machoCpuAmd64  uint32 = 0x01000007 // CPU_TYPE_X86_64
	machoCpuArm64  uint32 = 0x0100000c // CPU_TYPE_ARM64
	machoCpuSubAll uint32 = 0x80000003 // CPU_SUBTYPE_LIB64 | CPU_SUBTYPE_X86_ALL
	machoFileType  uint32 = 0x00000002 // MH_EXECUTE
	machoPageAlign uint32 = 0x1000
	machoBaseAddr  uint64 = 0x0000000100000000
)

// MachOImageLayout holds the computed RVAs for a 64-bit Mach-O binary (macOS amd64/arm64).
type MachOImageLayout struct {
	TextRVA          uint32
	RODataRVA        uint32
	DataRVA          uint32
	DynamicIATRVAs   map[string]uint32
	DynamicImportEnd uint32
}

func machoPageAlignForArch(arch string) uint32 {
	if arch == "arm64" {
		return 0x4000
	}
	return machoPageAlign
}

// PrepareMachOLayout computes section layouts for a 64-bit Mach-O executable.
func PrepareMachOLayout(textLen int, rodataLen int) *MachOImageLayout {
	return PrepareMachOLayoutWithImports(textLen, rodataLen, 0, nil)
}

// PrepareMachOLayoutWithImports reserves non-lazy pointer slots in __DATA for
// dyld-bound extern symbols. Keys intentionally match PE/ELF import keys so the
// ISA relocation paths can share their dynamic-import registry.
func PrepareMachOLayoutWithImports(textLen int, rodataLen int, dataSize uint32, imports []PEImportSpec) *MachOImageLayout {
	return PrepareMachOLayoutWithImportsForArch(textLen, rodataLen, dataSize, imports, "amd64")
}

// PrepareMachOLayoutWithImportsForArch computes section layouts using the target
// architecture's Mach-O VM page alignment (4 KiB on amd64, 16 KiB on arm64).
func PrepareMachOLayoutWithImportsForArch(textLen int, rodataLen int, dataSize uint32, imports []PEImportSpec, arch string) *MachOImageLayout {
	pageAlign := machoPageAlignForArch(arch)
	rodataRel := alignUpU32(uint32(textLen), 16)
	rodataRVA := pageAlign + rodataRel
	dataRVA := alignUpU32(rodataRVA+uint32(rodataLen)+16, pageAlign)
	layout := &MachOImageLayout{
		TextRVA:        pageAlign,
		RODataRVA:      rodataRVA,
		DataRVA:        dataRVA,
		DynamicIATRVAs: make(map[string]uint32, len(imports)),
	}
	gotRVA := dataRVA + alignUpU32(dataSize, 8)
	for index, spec := range imports {
		layout.DynamicIATRVAs[PEImportKey(spec.DLL, spec.Symbol)] = gotRVA + uint32(index*8)
	}
	layout.DynamicImportEnd = gotRVA + uint32(len(imports)*8)
	return layout
}

// EmitMachO64Executable serializes a 64-bit Mach-O executable image for macOS (amd64/arm64)
// with __PAGEZERO, __TEXT, __DATA, LC_LOAD_DYLINKER, LC_LOAD_DYLIB (libSystem.B.dylib), and LC_MAIN.
func EmitMachO64Executable(layout *MachOImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, arch string) []byte {
	return EmitMachO64ExecutableWithDylibs(layout, textBytes, rodataBytes, dataSize, nil, arch)
}

// EmitMachO64ExecutableWithDylibs serializes a 64-bit Mach-O executable image with additional LC_LOAD_DYLIB commands.
func EmitMachO64ExecutableWithDylibs(layout *MachOImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, extraDylibs []string, arch string) []byte {
	return emitMachO64Executable(layout, textBytes, rodataBytes, dataSize, extraDylibs, nil, arch)
}

// EmitMachO64DynamicExecutable emits dyld bind metadata for the import pointer
// slots reserved by PrepareMachOLayoutWithImports.
func EmitMachO64DynamicExecutable(layout *MachOImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, imports []PEImportSpec, arch string) []byte {
	return emitMachO64Executable(layout, textBytes, rodataBytes, dataSize, nil, imports, arch)
}

func emitMachO64Executable(layout *MachOImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, extraDylibs []string, imports []PEImportSpec, arch string) []byte {
	var out bytes.Buffer

	cpuType := machoCpuAmd64
	cpuSubType := machoCpuSubAll
	if arch == "arm64" {
		cpuType = machoCpuArm64
		cpuSubType = 0x00000000 // CPU_SUBTYPE_ARM64_ALL
	}

	pageAlign := machoPageAlignForArch(arch)
	textSegSize := uint64(layout.DataRVA)
	if minText := uint64(pageAlign) * 2; textSegSize < minText {
		textSegSize = minText
	}
	requiredDataSize := dataSize
	if layout.DynamicImportEnd > layout.DataRVA && layout.DynamicImportEnd-layout.DataRVA > requiredDataSize {
		requiredDataSize = layout.DynamicImportEnd - layout.DataRVA
	}
	dataSegSize := uint64(alignUpU32(requiredDataSize, pageAlign))
	if dataSegSize < uint64(pageAlign) {
		dataSegSize = uint64(pageAlign)
	}

	const (
		lcSegment64     uint32 = 0x19
		lcLoadDylib     uint32 = 0x0C
		lcLoadDylinker  uint32 = 0x0E
		lcMain          uint32 = 0x80000028
		lcDyldInfoOnly  uint32 = 0x80000022
		lcCodeSignature uint32 = 0x1D
	)

	dylinkerPath := "/usr/lib/dyld\x00"
	dylinkerCmdSize := alignUpU32(12+uint32(len(dylinkerPath)), 8)

	dylibs := []string{"/usr/lib/libSystem.B.dylib"}
	dylibSeen := map[string]bool{"/usr/lib/libSystem.B.dylib": true}
	for _, d := range extraDylibs {
		if d == "" || d == "c" || d == "libc" || dylibSeen[d] {
			continue
		}
		if d == "sqlite3" || d == "libsqlite3" {
			d = "/usr/lib/libsqlite3.dylib"
		}
		if dylibSeen[d] {
			continue
		}
		dylibSeen[d] = true
		dylibs = append(dylibs, d)
	}
	normalizedImportLibraries := make([]string, len(imports))
	for index, imp := range imports {
		d := normalizeMachODylib(imp.DLL)
		normalizedImportLibraries[index] = d
		if !dylibSeen[d] {
			dylibSeen[d] = true
			dylibs = append(dylibs, d)
		}
	}
	dylibOrdinals := make(map[string]uint64, len(dylibs))
	for index, dylib := range dylibs {
		dylibOrdinals[dylib] = uint64(index + 1)
	}
	bindInfo := buildMachOBindInfo(layout, imports, normalizedImportLibraries, dylibOrdinals)
	var totalDylibCmdSize uint32
	for _, d := range dylibs {
		totalDylibCmdSize += alignUpU32(24+uint32(len(d)+1), 8)
	}
	const mainCmdSize uint32 = 24

	linkEditFileOff := uint64(textSegSize) + dataSegSize
	signatureOff := alignUpU32(uint32(linkEditFileOff)+uint32(len(bindInfo)), 16)
	signatureSize := adHocSignatureSize(signatureOff)
	linkEditSize := uint64(signatureOff) - linkEditFileOff + uint64(signatureSize)

	ncmds := uint32(8 + len(dylibs)) // includes LC_DYLD_INFO_ONLY for every image
	sizeofcmds := uint32(72 + 152 + 152 + dylinkerCmdSize + totalDylibCmdSize + mainCmdSize + 72 + 48 + 16)

	// 1. Mach-O 64 Header (32 bytes)
	_ = binary.Write(&out, binary.LittleEndian, macho64Magic)
	_ = binary.Write(&out, binary.LittleEndian, cpuType)
	_ = binary.Write(&out, binary.LittleEndian, cpuSubType)
	_ = binary.Write(&out, binary.LittleEndian, machoFileType)
	_ = binary.Write(&out, binary.LittleEndian, ncmds)              // ncmds
	_ = binary.Write(&out, binary.LittleEndian, sizeofcmds)         // sizeofcmds
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x00200085)) // flags: MH_NOUNDEFS | MH_DYLDLINK | MH_TWOLEVEL | MH_PIE
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))          // reserved

	// 2. Load Command 1: LC_SEGMENT_64 __PAGEZERO (72 bytes)
	_ = binary.Write(&out, binary.LittleEndian, lcSegment64)
	_ = binary.Write(&out, binary.LittleEndian, uint32(72))
	var segZeroName [16]byte
	copy(segZeroName[:], "__PAGEZERO")
	out.Write(segZeroName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))
	_ = binary.Write(&out, binary.LittleEndian, machoBaseAddr)
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))

	// 3. Load Command 2: LC_SEGMENT_64 __TEXT (152 bytes = 72 + 80)
	_ = binary.Write(&out, binary.LittleEndian, lcSegment64)
	_ = binary.Write(&out, binary.LittleEndian, uint32(152))
	var segTextName [16]byte
	copy(segTextName[:], "__TEXT")
	out.Write(segTextName[:])
	_ = binary.Write(&out, binary.LittleEndian, machoBaseAddr)
	_ = binary.Write(&out, binary.LittleEndian, textSegSize)
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))
	_ = binary.Write(&out, binary.LittleEndian, textSegSize)
	_ = binary.Write(&out, binary.LittleEndian, uint32(7)) // maxprot: rwx
	_ = binary.Write(&out, binary.LittleEndian, uint32(5)) // initprot: r-x
	_ = binary.Write(&out, binary.LittleEndian, uint32(1)) // nsects: 1 (__text)
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))

	var sectTextName [16]byte
	copy(sectTextName[:], "__text")
	out.Write(sectTextName[:])
	out.Write(segTextName[:])
	_ = binary.Write(&out, binary.LittleEndian, machoBaseAddr+uint64(layout.TextRVA))
	_ = binary.Write(&out, binary.LittleEndian, uint64(len(textBytes)))
	_ = binary.Write(&out, binary.LittleEndian, layout.TextRVA)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4)) // align: 2^4 = 16
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x80000400))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))

	// 4. Load Command 3: LC_SEGMENT_64 __DATA (152 bytes = 72 + 80)
	_ = binary.Write(&out, binary.LittleEndian, lcSegment64)
	_ = binary.Write(&out, binary.LittleEndian, uint32(152))
	var segDataName [16]byte
	copy(segDataName[:], "__DATA")
	out.Write(segDataName[:])
	_ = binary.Write(&out, binary.LittleEndian, machoBaseAddr+textSegSize)
	_ = binary.Write(&out, binary.LittleEndian, dataSegSize)
	_ = binary.Write(&out, binary.LittleEndian, textSegSize)
	_ = binary.Write(&out, binary.LittleEndian, dataSegSize)
	_ = binary.Write(&out, binary.LittleEndian, uint32(3)) // maxprot: rw-
	_ = binary.Write(&out, binary.LittleEndian, uint32(3)) // initprot: rw-
	_ = binary.Write(&out, binary.LittleEndian, uint32(1)) // nsects: 1 (__data)
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))

	var sectDataName [16]byte
	copy(sectDataName[:], "__data")
	out.Write(sectDataName[:])
	out.Write(segDataName[:])
	_ = binary.Write(&out, binary.LittleEndian, machoBaseAddr+uint64(layout.DataRVA))
	_ = binary.Write(&out, binary.LittleEndian, dataSegSize)
	_ = binary.Write(&out, binary.LittleEndian, uint32(textSegSize))
	_ = binary.Write(&out, binary.LittleEndian, uint32(3)) // align: 2^3 = 8
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))

	// 5. Load Command 4: LC_LOAD_DYLINKER (/usr/lib/dyld)
	_ = binary.Write(&out, binary.LittleEndian, lcLoadDylinker)
	_ = binary.Write(&out, binary.LittleEndian, dylinkerCmdSize)
	_ = binary.Write(&out, binary.LittleEndian, uint32(12)) // name offset
	out.WriteString(dylinkerPath)
	if pad := int(dylinkerCmdSize) - 12 - len(dylinkerPath); pad > 0 {
		out.Write(make([]byte, pad))
	}

	// 6. Load Command(s): LC_LOAD_DYLIB (libSystem.B.dylib + external dylibs)
	for _, d := range dylibs {
		dp := d + "\x00"
		cmdSz := alignUpU32(24+uint32(len(dp)), 8)
		_ = binary.Write(&out, binary.LittleEndian, lcLoadDylib)
		_ = binary.Write(&out, binary.LittleEndian, cmdSz)
		_ = binary.Write(&out, binary.LittleEndian, uint32(24))         // name offset
		_ = binary.Write(&out, binary.LittleEndian, uint32(2))          // timestamp
		_ = binary.Write(&out, binary.LittleEndian, uint32(0x05280000)) // current_version
		_ = binary.Write(&out, binary.LittleEndian, uint32(0x00010000)) // compatibility_version
		out.WriteString(dp)
		if pad := int(cmdSz) - 24 - len(dp); pad > 0 {
			out.Write(make([]byte, pad))
		}
	}

	// __LINKEDIT contains dyld bind opcodes (when needed) and the ad-hoc code signature.
	_ = binary.Write(&out, binary.LittleEndian, lcSegment64)
	_ = binary.Write(&out, binary.LittleEndian, uint32(72))
	var linkEditName [16]byte
	copy(linkEditName[:], "__LINKEDIT")
	out.Write(linkEditName[:])
	_ = binary.Write(&out, binary.LittleEndian, machoBaseAddr+linkEditFileOff)
	_ = binary.Write(&out, binary.LittleEndian, uint64(alignUpU32(uint32(linkEditSize), pageAlign)))
	_ = binary.Write(&out, binary.LittleEndian, linkEditFileOff)
	_ = binary.Write(&out, binary.LittleEndian, linkEditSize)
	_ = binary.Write(&out, binary.LittleEndian, uint32(1)) // maxprot: r--
	_ = binary.Write(&out, binary.LittleEndian, uint32(1)) // initprot: r--
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))

	// Use a single dyld binding format, including programs with no imports.
	_ = binary.Write(&out, binary.LittleEndian, lcDyldInfoOnly)
	_ = binary.Write(&out, binary.LittleEndian, uint32(48))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // rebase_off
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // rebase_size
	_ = binary.Write(&out, binary.LittleEndian, uint32(linkEditFileOff))
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(bindInfo)))
	for index := 0; index < 6; index++ {
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))
	}

	_ = binary.Write(&out, binary.LittleEndian, lcCodeSignature)
	_ = binary.Write(&out, binary.LittleEndian, uint32(16))
	_ = binary.Write(&out, binary.LittleEndian, signatureOff)
	_ = binary.Write(&out, binary.LittleEndian, signatureSize)

	// 7. Load Command 6: LC_MAIN (24 bytes)
	_ = binary.Write(&out, binary.LittleEndian, lcMain)
	_ = binary.Write(&out, binary.LittleEndian, mainCmdSize)
	_ = binary.Write(&out, binary.LittleEndian, uint64(layout.TextRVA)) // entryoff
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))              // stacksize

	// Pad header to TextRVA (0x1000 on amd64, 0x4000 on arm64)
	if out.Len() < int(layout.TextRVA) {
		out.Write(make([]byte, int(layout.TextRVA)-out.Len()))
	}

	// Write .text
	out.Write(textBytes)

	// Pad to RODataRVA and write rodata
	if uint32(out.Len()) < layout.RODataRVA {
		out.Write(make([]byte, int(layout.RODataRVA)-out.Len()))
	}
	out.Write(rodataBytes)

	// Pad to textSegSize and write __DATA
	if uint64(out.Len()) < textSegSize {
		out.Write(make([]byte, int(textSegSize)-out.Len()))
	}
	out.Write(make([]byte, int(dataSegSize)))
	out.Write(bindInfo)
	if out.Len() < int(signatureOff) {
		out.Write(make([]byte, int(signatureOff)-out.Len()))
	}
	out.Write(buildAdHocSignature(out.Bytes(), signatureOff, textSegSize))

	return out.Bytes()
}

func adHocSignatureSize(codeLimit uint32) uint32 {
	const (
		codeDirectoryHeaderSize = 88
		identifierSize          = 12 // "joss.native" + NUL
		superBlobHeaderSize     = 20 // header + one index
	)
	hashOffset := alignUpU32(codeDirectoryHeaderSize+identifierSize, 4)
	codeSlots := (codeLimit + machoPageAlign - 1) / machoPageAlign
	return superBlobHeaderSize + hashOffset + codeSlots*sha256.Size
}

func buildAdHocSignature(file []byte, codeLimit uint32, textSegSize uint64) []byte {
	const (
		csMagicEmbeddedSignature = 0xFADE0CC0
		csMagicCodeDirectory     = 0xFADE0C02
		codeDirectoryVersion     = 0x00020400
		csAdhoc                  = 0x00000002
		csExecSegMainBinary      = 0x00000001
		codeDirectoryHeaderSize  = 88
	)
	identifier := []byte("joss.native\x00")
	hashOffset := alignUpU32(codeDirectoryHeaderSize+uint32(len(identifier)), 4)
	codeSlots := (codeLimit + machoPageAlign - 1) / machoPageAlign
	codeDirectorySize := hashOffset + codeSlots*sha256.Size
	totalSize := uint32(20) + codeDirectorySize

	var out bytes.Buffer
	writeBE := func(value any) { _ = binary.Write(&out, binary.BigEndian, value) }
	writeBE(uint32(csMagicEmbeddedSignature))
	writeBE(totalSize)
	writeBE(uint32(1)) // one CodeDirectory slot
	writeBE(uint32(0)) // CSSLOT_CODEDIRECTORY
	writeBE(uint32(20))

	writeBE(uint32(csMagicCodeDirectory))
	writeBE(codeDirectorySize)
	writeBE(uint32(codeDirectoryVersion))
	writeBE(uint32(csAdhoc))
	writeBE(hashOffset)
	writeBE(uint32(codeDirectoryHeaderSize))
	writeBE(uint32(0)) // nSpecialSlots
	writeBE(codeSlots)
	writeBE(codeLimit)
	out.WriteByte(sha256.Size)
	out.WriteByte(2)  // CS_HASHTYPE_SHA256
	out.WriteByte(0)  // platform
	out.WriteByte(12) // 4 KiB pages
	writeBE(uint32(0))
	writeBE(uint32(0))
	writeBE(uint32(0))
	writeBE(uint32(0))
	writeBE(uint64(0))
	writeBE(uint64(0))
	writeBE(textSegSize)
	writeBE(uint64(csExecSegMainBinary))
	out.Write(identifier)
	for out.Len() < 20+int(hashOffset) {
		out.WriteByte(0)
	}
	for slot := uint32(0); slot < codeSlots; slot++ {
		start := slot * machoPageAlign
		end := start + machoPageAlign
		if end > codeLimit {
			end = codeLimit
		}
		digest := sha256.Sum256(file[start:end])
		out.Write(digest[:])
	}
	return out.Bytes()
}

func normalizeMachODylib(library string) string {
	if library == "" || library == "c" || library == "libc" || library == "libSystem" || library == "/usr/lib/libSystem.B.dylib" {
		return "/usr/lib/libSystem.B.dylib"
	}
	if library == "sqlite3" || library == "libsqlite3" {
		return "/usr/lib/libsqlite3.dylib"
	}
	return library
}

func appendMachOULEB(dst []byte, value uint64) []byte {
	for {
		part := byte(value & 0x7f)
		value >>= 7
		if value != 0 {
			part |= 0x80
		}
		dst = append(dst, part)
		if value == 0 {
			return dst
		}
	}
}

func buildMachOBindInfo(layout *MachOImageLayout, imports []PEImportSpec, libraries []string, ordinals map[string]uint64) []byte {
	// Empty streams still carry BIND_OPCODE_DONE. Without dyld metadata the
	// loader may fall back to legacy symbol tables that Joss never emits.
	bind := make([]byte, 0, len(imports)*32+1)
	for index, imp := range imports {
		ordinal := ordinals[libraries[index]]
		if ordinal <= 15 {
			bind = append(bind, 0x10|byte(ordinal)) // SET_DYLIB_ORDINAL_IMM
		} else {
			bind = append(bind, 0x20) // SET_DYLIB_ORDINAL_ULEB
			bind = appendMachOULEB(bind, ordinal)
		}
		bind = append(bind, 0x40) // SET_SYMBOL_TRAILING_FLAGS_IMM
		bind = append(bind, '_')
		bind = append(bind, imp.Symbol...)
		bind = append(bind, 0)
		bind = append(bind, 0x51) // SET_TYPE_IMM | BIND_TYPE_POINTER
		bind = append(bind, 0x72) // SET_SEGMENT_AND_OFFSET_ULEB | __DATA index
		key := PEImportKey(imp.DLL, imp.Symbol)
		bind = appendMachOULEB(bind, uint64(layout.DynamicIATRVAs[key]-layout.DataRVA))
		bind = append(bind, 0x90) // DO_BIND
	}
	return append(bind, 0x00) // DONE
}
