package nativeleaf

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestEmbeddedLeafSeedInputs(t *testing.T) {
	meta, err := os.ReadFile("../../../migration/native-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct{ SHA256 string }
	if err = json.Unmarshal(meta, &ref); err != nil {
		t.Fatal(err)
	}
	driver, err := os.ReadFile("../../../tools/leafseed/testdata/project.joss")
	if err != nil {
		t.Fatal(err)
	}
	if err = Verify(ref.SHA256, driver); err != nil {
		t.Fatal(err)
	}
	windows := bytes.ReplaceAll(CanonicalSource(driver), []byte("\n"), []byte("\r\n"))
	if err = Verify(ref.SHA256, windows); err != nil {
		t.Fatalf("CRLF driver: %v", err)
	}
	if err = Verify(ref.SHA256, append(windows, ' ')); err == nil {
		t.Fatal("accepted altered driver")
	}
	if got := string(CanonicalSource([]byte("a\r\nb\rc\n"))); got != "a\nb\rc\n" {
		t.Fatalf("source changed: %q", got)
	}
	src, err := Source()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = readSeed(append(src, ' '), artifact.Encoded, artifact.Source, artifact.Payload); err == nil {
		t.Fatal("accepted stale source digest")
	}
	if _, err = readSeed(src, artifact.Encoded[:len(artifact.Encoded)-4], artifact.Source, artifact.Payload); err == nil {
		t.Fatal("accepted truncated image")
	}
}

func TestSeedLeafDomains(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, op := range []string{"add", "sub", "return"} {
			for i := int64(0); i < 256; i++ {
				left, right := i/16, i%16
				if op == "return" {
					left, right = i, 0
				}
				image, selected, err := Lookup(arch, op, left, right)
				if err != nil || !selected || len(image) == 0 {
					t.Fatalf("missing %s %s %d %d: %v", arch, op, left, right, err)
				}
			}
		}
	}
	for _, c := range []struct {
		op          string
		left, right int64
	}{{"return", 5, 1}, {"mul", 2, 3}} {
		if _, selected, _ := Lookup("amd64", c.op, c.left, c.right); selected {
			t.Fatalf("unexpected selection %+v", c)
		}
	}
}

func TestRejectMalformedLeafPlans(t *testing.T) {
	for _, data := range []string{
		"0",                          // empty return plan
		"5 0 1 0 32 0",               // fragment exceeds 32 bits
		"4 1 1 0 32 0",               // operand overlaps opcode
		"4 0 1 40 32 0",              // out of range source field
		"4 0 1 0 32 1",               // out of range destination
		"4 0 1 0 32 0 4 0 1 16 32 0", // overlapping source bits
		"4 0 3 0 32 0",               // third operand
		"4 0 1",                      // truncated
	} {
		if err := Validate([]byte(data)); err == nil {
			t.Fatalf("accepted malformed seed %q", data)
		}
	}
}
