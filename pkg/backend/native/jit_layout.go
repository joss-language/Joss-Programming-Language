package native

import (
	"fmt"
	"math"
	"os"
)

// Validate all offsets before narrowing to the 32-bit relocation format.
// Both ISAs share the same page boundaries for RX text, R constants and RW data.
func jitImageLayout(text, constants, fixedSlots, imports int) (rodataRVA, dataRVA, size uint32, err error) {
	page := uint64(os.Getpagesize())
	aligned := func(n uint64) uint64 { return (n + page - 1) / page * page }
	if text <= 0 || constants < 0 || fixedSlots < 0 || imports < 0 ||
		uint64(text) > math.MaxUint32 || uint64(constants) > math.MaxUint32 ||
		uint64(fixedSlots) > math.MaxUint32/8 || uint64(imports) > math.MaxUint32/8 {
		return 0, 0, 0, fmt.Errorf("invalid JIT section sizes: text=%d constants=%d slots=%d imports=%d", text, constants, fixedSlots, imports)
	}
	ro := aligned(uint64(text))
	data := aligned(ro + uint64(constants))
	total := data + uint64(dataFixedSize) + (uint64(fixedSlots)+uint64(imports))*8
	if total > math.MaxUint32 || total > math.MaxInt {
		return 0, 0, 0, fmt.Errorf("JIT image exceeds addressable layout: %d bytes", total)
	}
	return uint32(ro), uint32(data), uint32(total), nil
}
