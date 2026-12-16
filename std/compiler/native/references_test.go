package nativeleaf

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestBranchAndReferencePlans(t *testing.T) {
	for _, tc := range []struct {
		op      string
		variant uint32
		delta   int64
		want    string
	}{
		{"amd64.address", 8, 8, "4c8d0504000000"}, {"amd64.load", 2, -1, "488b15fbffffff"},
		{"amd64.store", 0, 4, "48890500000000"}, {"amd64.import", 0, 4, "ff1500000000"},
		{"amd64.call", 0, 4, "e800000000"}, {"amd64.jump", 0, -1, "e9fbffffff"},
		{"amd64.condition", 0, 12, "0f8408000000"}, {"amd64.condition", 3, -2, "0f82faffffff"},
		{"arm64.call", 0, -4, "ffffff97"}, {"arm64.jump", 0, 8, "02000014"},
		{"arm64.condition", 1, -4, "e1ffff54"}, {"arm64.zero", 16, 8, "500000b4"},
	} {
		p, err := Reference(tc.op, tc.variant)
		if err != nil {
			t.Fatal(err)
		}
		code := []byte(p.Text())
		if err := p.Patch(tc.op[:5], code, len(code)-4, tc.delta); err != nil || hex.EncodeToString(code) != tc.want {
			t.Errorf("%+v: got %x, %v", tc, code, err)
		}
		for i := range code {
			bad := []byte(p.Text())
			bad[i] ^= 1
			saved := bytes.Clone(bad)
			if err := p.Patch(tc.op[:5], bad, len(bad)-4, tc.delta); err == nil || !bytes.Equal(saved, bad) {
				t.Fatalf("%s: accepted stale byte %d", tc.op, i)
			}
		}
	}
}
func TestBranchRejectsUnknownForms(t *testing.T) {
	for _, tc := range []struct {
		op      string
		variant uint32
	}{{"arm64.call", 1}, {"amd64.condition", 4}, {"arm64.condition", 15}, {"arm64.zero", 31}, {"amd64.zero", 0}, {"arm64.fake", 0}} {
		if _, err := Reference(tc.op, tc.variant); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}
