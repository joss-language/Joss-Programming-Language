package native

import (
	"math"
	"os"
	"testing"
)

func TestJITImageLayout(t *testing.T) {
	page := os.Getpagesize()
	for _, constants := range []int{0, 1, page, page + 1} {
		ro, data, total, err := jitImageLayout(page+1, constants, 3, 2)
		if err != nil || int(ro) != page*2 || int(data) != page*(2+(constants+page-1)/page) || total != data+dataFixedSize+40 {
			t.Fatalf("constants=%d: %d %d %d %v", constants, ro, data, total, err)
		}
	}
	for _, v := range [][4]int{{0, 0, 0, 0}, {1, -1, 0, 0}, {1, 0, -1, 0}, {1, 0, 0, -1}, {math.MaxInt, 0, 0, 0}, {1, math.MaxInt, 0, 0}, {1, 0, 0, math.MaxInt}, {1, 0, 1, math.MaxUint32 / 8}} {
		if _, _, _, err := jitImageLayout(v[0], v[1], v[2], v[3]); err == nil {
			t.Errorf("accepted invalid layout %v", v)
		}
	}
}
