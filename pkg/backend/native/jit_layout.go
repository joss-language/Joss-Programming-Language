package native

import (
	"fmt"
	"math"
	"os"
)

// jitImageLayoutWithData validates section sizes with an explicit .data payload size
// (at least dataFixedSize) before narrowing to the 32-bit relocation format.
func jitImageLayoutWithData(text, constants, dataBytes, fixedSlots, imports int) (rodataRVA, dataRVA, size uint32, err error) {
	page := uint64(os.Getpagesize())
	aligned := func(n uint64) uint64 { return (n + page - 1) / page * page }
	if text <= 0 || constants < 0 || dataBytes < 0 || fixedSlots < 0 || imports < 0 ||
		uint64(text) > math.MaxUint32 || uint64(constants) > math.MaxUint32 ||
		uint64(dataBytes) > math.MaxUint32 ||
		uint64(fixedSlots) > math.MaxUint32/8 || uint64(imports) > math.MaxUint32/8 {
		return 0, 0, 0, fmt.Errorf("invalid JIT section sizes: text=%d constants=%d data=%d slots=%d imports=%d", text, constants, dataBytes, fixedSlots, imports)
	}
	effData := uint64(dataBytes)
	if effData < uint64(dataFixedSize) {
		effData = uint64(dataFixedSize)
	}
	ro := aligned(uint64(text))
	data := aligned(ro + uint64(constants))
	total := data + effData + (uint64(fixedSlots)+uint64(imports))*8
	if total > math.MaxUint32 || total > math.MaxInt {
		return 0, 0, 0, fmt.Errorf("JIT image exceeds addressable layout: %d bytes", total)
	}
	return uint32(ro), uint32(data), uint32(total), nil
}

// Validate all offsets before narrowing to the 32-bit relocation format.
// Both ISAs share the same page boundaries for RX text, R constants and RW data.
func jitImageLayout(text, constants, fixedSlots, imports int) (rodataRVA, dataRVA, size uint32, err error) {
	return jitImageLayoutWithData(text, constants, int(dataFixedSize), fixedSlots, imports)
}
