package native

import (
	"bytes"
	"encoding/binary"
	"strings"
)

const (
	peImageBase        uint64 = 0x0000000140000000
	peSectionAlignment uint32 = 0x1000
	peFileAlignment    uint32 = 0x0200
	peTextRVA          uint32 = 0x1000
)

// WinImportSlot identifies the KERNEL32.dll IAT slots in the PE32+ binary.
type WinImportSlot int

const (
	IATGetStdHandle WinImportSlot = iota
	IATWriteFile
	IATGetProcessHeap
	IATHeapAlloc
	IATExitProcess
	IATLoadLibraryA
	IATGetProcAddress
	IATJITHostBridge // Slot 7: In-memory HostBridge callback in JIT mode
	iatSlotCount
)

// PEImportSpec identifies a dynamic DLL function import for PE32+ binaries.
type PEImportSpec struct {
	DLL    string
	Symbol string
}

// PEImportKey returns the canonical lookup key for a DLL + symbol pair.
func PEImportKey(dll, symbol string) string {
	return strings.ToLower(strings.TrimSpace(dll)) + ":" + symbol
}

// PEImageLayout holds the computed RVAs and binary buffers for a Windows PE32+ executable.
type PEImageLayout struct {
	TextRVA        uint32
	RDataRVA       uint32
	DataRVA        uint32
	IATRVAs        [iatSlotCount]uint32
	DynamicIATRVAs map[string]uint32
	IDTOffset      uint32
	IDTSize        uint32
	IATOffset      uint32
	IATSize        uint32
	RODataRVA      uint32
	RDataBuf       []byte
}

// PreparePERData constructs the .rdata section containing the Import Table
// (IAT, Import Directory Table, ILT, Hint/Name table) followed by read-only program data (rodata).
func PreparePERData(textLen int, rodata []byte, withHostBridge bool) *PEImageLayout {
	return PreparePERDataWithImports(textLen, rodata, withHostBridge, nil)
}

// PreparePERDataWithImports constructs the .rdata section with both the core
// KERNEL32.dll IAT slots and any dynamic DLL/symbol imports declared via `extern`.
func PreparePERDataWithImports(textLen int, rodata []byte, withHostBridge bool, extraImports []PEImportSpec) *PEImageLayout {
	rdataRVA := alignUpU32(peTextRVA+uint32(textLen), peSectionAlignment)

	funcNames := [7]string{
		"GetStdHandle",
		"WriteFile",
		"GetProcessHeap",
		"HeapAlloc",
		"ExitProcess",
		"LoadLibraryA",
		"GetProcAddress",
	}
	builtinK32Index := make(map[string]int, 7)
	for i, n := range funcNames {
		builtinK32Index[n] = i
	}

	type dllGroup struct {
		dllName string
		symbols []string
		seen    map[string]bool
	}
	var extraGroups []*dllGroup
	groupByKey := make(map[string]*dllGroup)
	for _, spec := range extraImports {
		dll := strings.TrimSpace(spec.DLL)
		sym := strings.TrimSpace(spec.Symbol)
		if dll == "" || sym == "" {
			continue
		}
		lowerDLL := strings.ToLower(dll)
		if lowerDLL == "kernel32.dll" {
			if _, isCore := builtinK32Index[sym]; isCore {
				continue
			}
		}
		grp, ok := groupByKey[lowerDLL]
		if !ok {
			grp = &dllGroup{dllName: dll, seen: make(map[string]bool)}
			groupByKey[lowerDLL] = grp
			extraGroups = append(extraGroups, grp)
		}
		if !grp.seen[sym] {
			grp.seen[sym] = true
			grp.symbols = append(grp.symbols, sym)
		}
	}

	// Calculate section offsets inside .rdata:
	// [IAT blocks] -> [IDT (1 + len(extraGroups) + 1)*20] -> [ILT blocks] -> [Strings/HintNames] -> [rodata]
	baseIATSlots := uint32(8) // 7 KERNEL32 + 1 terminator/JIT bridge
	totalIATBytes := baseIATSlots * 8
	for _, grp := range extraGroups {
		totalIATBytes += uint32(len(grp.symbols)+1) * 8
	}
	idtOffset := totalIATBytes
	idtSize := uint32(1+len(extraGroups)+1) * 20
	iltOffset := idtOffset + idtSize
	totalILTBytes := totalIATBytes
	strOffset := iltOffset + totalILTBytes

	var tail bytes.Buffer
	dll1NameRVA := rdataRVA + strOffset
	tail.WriteString("KERNEL32.dll\x00")
	if tail.Len()%2 != 0 {
		tail.WriteByte(0)
	}

	var hintNameRVAs [7]uint32
	for i := 0; i < 7; i++ {
		if tail.Len()%2 != 0 {
			tail.WriteByte(0)
		}
		hintNameRVAs[i] = rdataRVA + strOffset + uint32(tail.Len())
		_ = binary.Write(&tail, binary.LittleEndian, uint16(0))
		tail.WriteString(funcNames[i])
		tail.WriteByte(0)
	}

	extraDLLNameRVAs := make([]uint32, len(extraGroups))
	extraHintRVAs := make([][]uint32, len(extraGroups))
	for gi, grp := range extraGroups {
		if tail.Len()%2 != 0 {
			tail.WriteByte(0)
		}
		extraDLLNameRVAs[gi] = rdataRVA + strOffset + uint32(tail.Len())
		tail.WriteString(grp.dllName)
		tail.WriteByte(0)

		extraHintRVAs[gi] = make([]uint32, len(grp.symbols))
		for si, sym := range grp.symbols {
			if tail.Len()%2 != 0 {
				tail.WriteByte(0)
			}
			extraHintRVAs[gi][si] = rdataRVA + strOffset + uint32(tail.Len())
			_ = binary.Write(&tail, binary.LittleEndian, uint16(0))
			tail.WriteString(sym)
			tail.WriteByte(0)
		}
	}

	for tail.Len()%8 != 0 {
		tail.WriteByte(0)
	}

	rodataOffset := strOffset + uint32(tail.Len())
	rodataRVA := rdataRVA + rodataOffset

	var rdata bytes.Buffer
	var iatRVAs [iatSlotCount]uint32
	dynamicIATRVAs := make(map[string]uint32)

	// 1. IAT blocks
	for i := 0; i < 7; i++ {
		iatRVAs[i] = rdataRVA + uint32(i*8)
		_ = binary.Write(&rdata, binary.LittleEndian, uint64(hintNameRVAs[i]))
	}
	iatRVAs[IATJITHostBridge] = rdataRVA + uint32(int(IATJITHostBridge)*8)
	_ = binary.Write(&rdata, binary.LittleEndian, uint64(0))

	for i, name := range funcNames {
		dynamicIATRVAs[PEImportKey("KERNEL32.dll", name)] = iatRVAs[i]
	}

	extraIATOffsets := make([]uint32, len(extraGroups))
	for gi, grp := range extraGroups {
		extraIATOffsets[gi] = uint32(rdata.Len())
		for si, sym := range grp.symbols {
			slotRVA := rdataRVA + uint32(rdata.Len())
			dynamicIATRVAs[PEImportKey(grp.dllName, sym)] = slotRVA
			_ = binary.Write(&rdata, binary.LittleEndian, uint64(extraHintRVAs[gi][si]))
		}
		_ = binary.Write(&rdata, binary.LittleEndian, uint64(0))
	}

	// 2. Import Directory Table (IDT)
	_ = binary.Write(&rdata, binary.LittleEndian, rdataRVA+iltOffset) // OriginalFirstThunk
	_ = binary.Write(&rdata, binary.LittleEndian, uint32(0))          // TimeDateStamp
	_ = binary.Write(&rdata, binary.LittleEndian, uint32(0))          // ForwarderChain
	_ = binary.Write(&rdata, binary.LittleEndian, dll1NameRVA)        // Name RVA
	_ = binary.Write(&rdata, binary.LittleEndian, rdataRVA)           // FirstThunk (IAT RVA at 0x00)

	curILTOff := iltOffset + baseIATSlots*8
	extraILTOffsets := make([]uint32, len(extraGroups))
	for gi, grp := range extraGroups {
		extraILTOffsets[gi] = curILTOff
		_ = binary.Write(&rdata, binary.LittleEndian, rdataRVA+curILTOff)
		_ = binary.Write(&rdata, binary.LittleEndian, uint32(0))
		_ = binary.Write(&rdata, binary.LittleEndian, uint32(0))
		_ = binary.Write(&rdata, binary.LittleEndian, extraDLLNameRVAs[gi])
		_ = binary.Write(&rdata, binary.LittleEndian, rdataRVA+extraIATOffsets[gi])
		curILTOff += uint32(len(grp.symbols)+1) * 8
	}
	rdata.Write(make([]byte, 20)) // Null terminator IDT entry

	// 3. ILT blocks
	for i := 0; i < 7; i++ {
		_ = binary.Write(&rdata, binary.LittleEndian, uint64(hintNameRVAs[i]))
	}
	_ = binary.Write(&rdata, binary.LittleEndian, uint64(0))
	for gi, grp := range extraGroups {
		for si := range grp.symbols {
			_ = binary.Write(&rdata, binary.LittleEndian, uint64(extraHintRVAs[gi][si]))
		}
		_ = binary.Write(&rdata, binary.LittleEndian, uint64(0))
	}

	// 4. Strings + Hint/Name table
	rdata.Write(tail.Bytes())

	// 5. Read-only string literals pool (rodata)
	rdata.Write(rodata)
	if len(rodata) == 0 {
		rdata.WriteByte(0)
	}

	dataRVA := alignUpU32(rdataRVA+uint32(rdata.Len()), peSectionAlignment)

	return &PEImageLayout{
		TextRVA:        peTextRVA,
		RDataRVA:       rdataRVA,
		DataRVA:        dataRVA,
		IATRVAs:        iatRVAs,
		DynamicIATRVAs: dynamicIATRVAs,
		IDTOffset:      idtOffset,
		IDTSize:        idtSize,
		IATOffset:      0,
		IATSize:        totalIATBytes,
		RODataRVA:      rodataRVA,
		RDataBuf:       rdata.Bytes(),
	}
}

// EmitPE32PlusExecutable serializes a complete Windows x86_64 PE32+ executable (.exe)
// from the assembled .text, .rdata (via PEImageLayout), and .data sections.
func EmitPE32PlusExecutable(layout *PEImageLayout, textBytes []byte, dataSize uint32, guiSubsystem bool, withHostBridge bool) []byte {
	return EmitPE32PlusExecutableForArch(layout, textBytes, dataSize, guiSubsystem, withHostBridge, "amd64")
}

// EmitPE32PlusExecutableForArch serializes a complete Windows PE32+ executable (.exe)
// for the given architecture ("amd64" -> 0x8664, "arm64" -> 0xAA64).
func EmitPE32PlusExecutableForArch(layout *PEImageLayout, textBytes []byte, dataSize uint32, guiSubsystem bool, withHostBridge bool, arch string) []byte {
	const headersFileSize = 0x0200 // 512 bytes (DOS 64 + PE 4 + COFF 20 + Opt 240 + 3*40 SecHdr = 448 <= 512)
	var idtOffsetInRDat, idtSize, iatOffsetInRDat, iatSize uint32
	if layout.IDTSize > 0 {
		idtOffsetInRDat = layout.IDTOffset
		idtSize = layout.IDTSize
		iatOffsetInRDat = layout.IATOffset
		iatSize = layout.IATSize
	} else if withHostBridge {
		idtOffsetInRDat = 0x50
		idtSize = 60
		iatOffsetInRDat = 0x00
		iatSize = 80
	} else {
		idtOffsetInRDat = 0x40
		idtSize = 40
		iatOffsetInRDat = 0x00
		iatSize = 64
	}

	textRawSize := alignUpU32(uint32(len(textBytes)), peFileAlignment)
	rdataRawSize := alignUpU32(uint32(len(layout.RDataBuf)), peFileAlignment)
	dataRawSize := alignUpU32(dataSize, peFileAlignment)

	textFileOffset := uint32(headersFileSize)
	rdataFileOffset := textFileOffset + textRawSize
	dataFileOffset := rdataFileOffset + rdataRawSize

	sizeOfImage := alignUpU32(layout.DataRVA+dataSize, peSectionAlignment)

	var out bytes.Buffer

	// 1. DOS Header (64 bytes)
	dosHeader := make([]byte, 64)
	binary.LittleEndian.PutUint16(dosHeader[0:2], 0x5A4D)   // "MZ"
	binary.LittleEndian.PutUint32(dosHeader[60:64], 0x0040) // e_lfanew = 64
	out.Write(dosHeader)

	// 2. PE Signature (4 bytes)
	out.WriteString("PE\x00\x00")

	// 3. COFF File Header (20 bytes)
	machine := uint16(0x8664) // IMAGE_FILE_MACHINE_AMD64
	if arch == "arm64" || arch == "aarch64" {
		machine = 0xAA64 // IMAGE_FILE_MACHINE_ARM64
	}
	_ = binary.Write(&out, binary.LittleEndian, machine)
	_ = binary.Write(&out, binary.LittleEndian, uint16(3))      // NumberOfSections = 3 (.text, .rdata, .data)
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))      // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))      // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))      // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(240))    // SizeOfOptionalHeader = 240 (PE32+)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x0022)) // Characteristics = EXECUTABLE_IMAGE | LARGE_ADDRESS_AWARE

	// 4. Optional Header PE32+ (240 bytes)
	subsystem := uint16(3) // IMAGE_SUBSYSTEM_WINDOWS_CUI
	if guiSubsystem {
		subsystem = 2 // IMAGE_SUBSYSTEM_WINDOWS_GUI
	}
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x020B))           // Magic = PE32+
	_ = binary.Write(&out, binary.LittleEndian, uint8(1))                 // MajorLinkerVersion
	_ = binary.Write(&out, binary.LittleEndian, uint8(0))                 // MinorLinkerVersion
	_ = binary.Write(&out, binary.LittleEndian, textRawSize)              // SizeOfCode
	_ = binary.Write(&out, binary.LittleEndian, rdataRawSize+dataRawSize) // SizeOfInitializedData
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                // SizeOfUninitializedData
	_ = binary.Write(&out, binary.LittleEndian, layout.TextRVA)           // AddressOfEntryPoint (_start at RVA 0x1000)
	_ = binary.Write(&out, binary.LittleEndian, layout.TextRVA)           // BaseOfCode
	_ = binary.Write(&out, binary.LittleEndian, peImageBase)              // ImageBase
	_ = binary.Write(&out, binary.LittleEndian, peSectionAlignment)       // SectionAlignment
	_ = binary.Write(&out, binary.LittleEndian, peFileAlignment)          // FileAlignment
	_ = binary.Write(&out, binary.LittleEndian, uint16(6))                // MajorOperatingSystemVersion
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                // MinorOperatingSystemVersion
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                // MajorImageVersion
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                // MinorImageVersion
	_ = binary.Write(&out, binary.LittleEndian, uint16(6))                // MajorSubsystemVersion
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                // MinorSubsystemVersion
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                // Win32VersionValue
	_ = binary.Write(&out, binary.LittleEndian, sizeOfImage)              // SizeOfImage
	_ = binary.Write(&out, binary.LittleEndian, uint32(headersFileSize))  // SizeOfHeaders
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                // CheckSum
	_ = binary.Write(&out, binary.LittleEndian, subsystem)                // Subsystem
	dllCharacteristics := uint16(0x0100)                                  // NX_COMPAT
	if machine == 0xAA64 {
		dllCharacteristics |= 0x0040 | 0x0020 // DYNAMIC_BASE | HIGH_ENTROPY_VA
	}
	_ = binary.Write(&out, binary.LittleEndian, dllCharacteristics)
	_ = binary.Write(&out, binary.LittleEndian, uint64(0x00400000)) // SizeOfStackReserve (4 MB)
	_ = binary.Write(&out, binary.LittleEndian, uint64(0x00010000)) // SizeOfStackCommit (64 KB)
	_ = binary.Write(&out, binary.LittleEndian, uint64(0x01000000)) // SizeOfHeapReserve (16 MB)
	_ = binary.Write(&out, binary.LittleEndian, uint64(0x00010000)) // SizeOfHeapCommit (64 KB)
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))          // LoaderFlags
	_ = binary.Write(&out, binary.LittleEndian, uint32(16))         // NumberOfRvaAndSizes

	// Data Directories (16 * 8 = 128 bytes)
	var dataDirs [16][2]uint32
	dataDirs[1] = [2]uint32{layout.RDataRVA + idtOffsetInRDat, idtSize}  // Import Table
	dataDirs[12] = [2]uint32{layout.RDataRVA + iatOffsetInRDat, iatSize} // IAT
	for _, dd := range dataDirs {
		_ = binary.Write(&out, binary.LittleEndian, dd[0])
		_ = binary.Write(&out, binary.LittleEndian, dd[1])
	}

	// 5. Section Headers (3 * 40 = 120 bytes)
	writePESectionHeader(&out, ".text", uint32(len(textBytes)), layout.TextRVA, textRawSize, textFileOffset, 0x60000020)
	writePESectionHeader(&out, ".rdata", uint32(len(layout.RDataBuf)), layout.RDataRVA, rdataRawSize, rdataFileOffset, 0x40000040)
	writePESectionHeader(&out, ".data", dataSize, layout.DataRVA, dataRawSize, dataFileOffset, 0xC0000040)

	// Pad headers to headersFileSize (512 bytes)
	if out.Len() < headersFileSize {
		out.Write(make([]byte, headersFileSize-out.Len()))
	}

	// 6. Write .text section padded to FileAlignment
	out.Write(textBytes)
	if rem := int(textRawSize) - len(textBytes); rem > 0 {
		out.Write(make([]byte, rem))
	}

	// 7. Write .rdata section padded to FileAlignment
	out.Write(layout.RDataBuf)
	if rem := int(rdataRawSize) - len(layout.RDataBuf); rem > 0 {
		out.Write(make([]byte, rem))
	}

	// 8. Write .data section (zero-initialized globals) padded to FileAlignment
	out.Write(make([]byte, dataRawSize))

	return out.Bytes()
}

func writePESectionHeader(out *bytes.Buffer, name string, virtualSize, virtualAddr, rawSize, rawPtr, characteristics uint32) {
	var secName [8]byte
	copy(secName[:], name)
	out.Write(secName[:])
	_ = binary.Write(out, binary.LittleEndian, virtualSize)
	_ = binary.Write(out, binary.LittleEndian, virtualAddr)
	_ = binary.Write(out, binary.LittleEndian, rawSize)
	_ = binary.Write(out, binary.LittleEndian, rawPtr)
	_ = binary.Write(out, binary.LittleEndian, uint32(0)) // PointerToRelocations
	_ = binary.Write(out, binary.LittleEndian, uint32(0)) // PointerToLinenumbers
	_ = binary.Write(out, binary.LittleEndian, uint16(0)) // NumberOfRelocations
	_ = binary.Write(out, binary.LittleEndian, uint16(0)) // NumberOfLinenumbers
	_ = binary.Write(out, binary.LittleEndian, characteristics)
}

func alignUpU32(val, align uint32) uint32 {
	if align == 0 {
		return val
	}
	return (val + align - 1) & ^(align - 1)
}
