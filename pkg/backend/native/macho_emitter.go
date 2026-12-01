package native

import (
	"bytes"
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
	TextRVA   uint32
	RODataRVA uint32
	DataRVA   uint32
}

// PrepareMachOLayout computes section layouts for a 64-bit Mach-O executable.
func PrepareMachOLayout(textLen int, rodataLen int) *MachOImageLayout {
	rodataRel := alignUpU32(uint32(textLen), 16)
	rodataRVA := 0x1000 + rodataRel
	dataRVA := alignUpU32(rodataRVA+uint32(rodataLen)+16, machoPageAlign)
	return &MachOImageLayout{
		TextRVA:   0x1000,
		RODataRVA: rodataRVA,
		DataRVA:   dataRVA,
	}
}

// EmitMachO64Executable serializes a 64-bit Mach-O executable image for macOS (amd64/arm64)
// with __PAGEZERO, __TEXT, __DATA, LC_LOAD_DYLINKER, LC_LOAD_DYLIB (libSystem.B.dylib), and LC_MAIN.
func EmitMachO64Executable(layout *MachOImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, arch string) []byte {
	return EmitMachO64ExecutableWithDylibs(layout, textBytes, rodataBytes, dataSize, nil, arch)
}

// EmitMachO64ExecutableWithDylibs serializes a 64-bit Mach-O executable image with additional LC_LOAD_DYLIB commands.
func EmitMachO64ExecutableWithDylibs(layout *MachOImageLayout, textBytes []byte, rodataBytes []byte, dataSize uint32, extraDylibs []string, arch string) []byte {
	var out bytes.Buffer

	cpuType := machoCpuAmd64
	cpuSubType := machoCpuSubAll
	if arch == "arm64" {
		cpuType = machoCpuArm64
		cpuSubType = 0x00000000 // CPU_SUBTYPE_ARM64_ALL
	}

	textSegSize := uint64(layout.DataRVA)
	if textSegSize < 0x2000 {
		textSegSize = 0x2000
	}
	dataSegSize := uint64(alignUpU32(dataSize, machoPageAlign))
	if dataSegSize < 0x1000 {
		dataSegSize = 0x1000
	}

	const (
		lcSegment64    uint32 = 0x19
		lcLoadDylib    uint32 = 0x0C
		lcLoadDylinker uint32 = 0x0E
		lcMain         uint32 = 0x80000028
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
	var totalDylibCmdSize uint32
	for _, d := range dylibs {
		totalDylibCmdSize += alignUpU32(24+uint32(len(d)+1), 8)
	}
	const mainCmdSize uint32 = 24

	ncmds := uint32(5 + len(dylibs))
	sizeofcmds := uint32(72 + 152 + 152 + dylinkerCmdSize + totalDylibCmdSize + mainCmdSize)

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

	// 7. Load Command 6: LC_MAIN (24 bytes)
	_ = binary.Write(&out, binary.LittleEndian, lcMain)
	_ = binary.Write(&out, binary.LittleEndian, mainCmdSize)
	_ = binary.Write(&out, binary.LittleEndian, uint64(layout.TextRVA)) // entryoff
	_ = binary.Write(&out, binary.LittleEndian, uint64(0))              // stacksize

	// Pad header to 0x1000
	if out.Len() < int(machoPageAlign) {
		out.Write(make([]byte, int(machoPageAlign)-out.Len()))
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

	return out.Bytes()
}
