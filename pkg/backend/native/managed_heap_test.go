package native

import "testing"

func TestManagedHeapRecordABI(t *testing.T) {
	// Keep the two records passed to std/mem/managed_heap.joss in sync.
	if dataOffGCObjectsLive != dataOffGCHead+8 || dataOffGCBytesLive != dataOffGCHead+16 ||
		dataOffGCTotalFreed != dataOffGCHead+32 || dataOffGCCollections != dataOffGCHead+40 ||
		dataOffGCBytesReleased != dataOffGCBytesAllocated+48 ||
		dataOffGCTotalAllocs != dataOffGCHead+24 || dataOffGCFreeList != dataOffGCHead+64 ||
		dataOffGCSlabCur != dataOffGCHead+72 || dataOffGCSlabEnd != dataOffGCHead+80 ||
		dataOffGCBytesReserved != dataOffGCBytesAllocated+32 || dataOffGCBytesReusable != dataOffGCBytesAllocated+40 ||
		dataOffArenaEnd != dataOffArenaCur+8 || nativeArenaChunkHeaderBytes != 32 || nativeGCHeaderBytes != 24 {
		t.Fatal("managed heap records differ from the Joss allocator ABI")
	}
}
