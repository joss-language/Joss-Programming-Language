package native_test

import (
	"encoding/binary"
	"math"
	"reflect"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

// Assemble JBC1 independently of the Go request writer. Strings and binary
// sections both carry a u32 byte length. Only relocation addends are i64.
func jbc1Packet(status byte, fields ...any) []byte {
	b := append([]byte("JBC1\x01\x00\x00\x00"), status)
	for _, field := range fields {
		switch v := field.(type) {
		case int:
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		case uint32:
			b = binary.LittleEndian.AppendUint32(b, v)
		case int64:
			b = binary.LittleEndian.AppendUint64(b, uint64(v))
		case string:
			b = binary.LittleEndian.AppendUint32(b, uint32(len(v)))
			b = append(b, v...)
		default:
			panic("unsupported JBC1 fixture field")
		}
	}
	return b
}

func jbc1AOT(format string) []byte {
	return jbc1Packet(0, format, 4096, 4112, 8192, 4096, 4096,
		"\x00\xfe\x02\x03\x04\x05\x06\x07", "a\x00b\x00",
		2, "shared", 8, "other", 16,
		1, "shared", 2,
		2, 0, 1, "fn", int64(-0x123456789), 4, 1, "fn", int64(0x123456789),
		2, "one", "read", 0, "two", "read", 0,
		"\xff\x00\x01")
}

func TestDecodeJossBackendResponseAOT(t *testing.T) {
	for _, format := range []string{"elf", "pe", "macho"} {
		t.Run(format, func(t *testing.T) {
			raw := jbc1AOT(format)
			got, err := backend.DecodeJossBackendResponse(raw)
			if err != nil {
				t.Fatal(err)
			}
			clear(raw) // The result must outlive the mailbox buffer.
			want := &backend.JossBackendImageResult{
				Format: format, TextRVA: 4096, RODataRVA: 4112, DataRVA: 8192, DataSize: 4096, PageAlign: 4096,
				Text: []byte{0, 0xfe, 2, 3, 4, 5, 6, 7}, ROData: []byte{'a', 0, 'b', 0},
				DataOffsets:   map[string]uint32{"shared": 8, "other": 16},
				RODataOffsets: map[string]uint32{"shared": 2},
				Relocs: []backend.JossBackendReloc{
					{Offset: 0, Kind: 1, Target: "fn", Addend: -0x123456789},
					{Offset: 4, Kind: 1, Target: "fn", Addend: 0x123456789},
				},
				Imports: []backend.JossBackendImport{
					{Library: "one", Symbol: "read"}, {Library: "two", Symbol: "read"},
				},
				ExecutableBytes: []byte{0xff, 0, 1},
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestDecodeJossBackendResponseTextSymbols(t *testing.T) {
	packet := func(fields ...any) []byte {
		raw := jbc1AOT("elf")
		raw[4] = 2
		return append(raw, jbc1Packet(0, fields...)[9:]...)
	}
	got, err := backend.DecodeJossBackendResponse(packet(2, "fn_first", 0, "fn_last", 7))
	if err != nil || !reflect.DeepEqual(got.TextSymbols, map[string]uint32{"fn_first": 0, "fn_last": 7}) {
		t.Fatalf("unexpected text symbols: %+v, %v", got, err)
	}
	requireJBC1Error(t, packet(1, "fn"), "JOSS-WIRE-007")
	requireJBC1Error(t, packet(1, "fn", 9), "JOSS-WIRE-008")
	requireJBC1Error(t, packet(2, "fn", 0, "fn", 1), "JOSS-WIRE-008")
	requireJBC1Error(t, packet(1, "fn\nother:", 0), "JOSS-WIRE-008")
}

func TestDecodeJossBackendResponseJIT(t *testing.T) {
	raw := jbc1Packet(0, "jit", 0, 4096, 4096, 4112, 4096, "\xc3", "",
		0, 0, 0, 2, "lib", "read", 4096, "lib", "write", 4104, "")
	got, err := backend.DecodeJossBackendResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []backend.JossBackendImport{
		{Library: "lib", Symbol: "read", DataSlotOffset: 4096},
		{Library: "lib", Symbol: "write", DataSlotOffset: 4104},
	}
	if got.Format != "jit" || got.DataSize != 4112 || len(got.Relocs) != 0 || len(got.ExecutableBytes) != 0 || !reflect.DeepEqual(got.Imports, want) {
		t.Fatalf("unexpected PIC image: %+v", got)
	}
}

func requireJBC1Error(t *testing.T, raw []byte, code string) {
	t.Helper()
	got, err := backend.DecodeJossBackendResponse(raw)
	if got != nil || err == nil || !strings.HasPrefix(err.Error(), code+":") {
		t.Fatalf("length %d: got %+v, %v, want nil and %s", len(raw), got, err, code)
	}
}

func TestDecodeJossBackendResponseFraming(t *testing.T) {
	const msg = "JOSS-SEL-001: instrucción inválida %s 100%"
	failure := jbc1Packet(1, msg)
	if got, err := backend.DecodeJossBackendResponse(failure); got != nil || err == nil || err.Error() != msg {
		t.Fatalf("backend error changed: %+v, %v", got, err)
	}
	for _, raw := range [][]byte{jbc1AOT("elf"), failure} {
		for end := 0; end < len(raw); end++ {
			requireJBC1Error(t, raw[:end], "JOSS-WIRE-007")
		}
		requireJBC1Error(t, append(raw, 0), "JOSS-WIRE-008")
		requireJBC1Error(t, append(raw, failure...), "JOSS-WIRE-008")
	}
	badMagic, badVersion := jbc1AOT("elf"), jbc1AOT("elf")
	badMagic[0] = 'X'
	badVersion[7] = 1
	for _, raw := range [][]byte{badMagic, badVersion, jbc1Packet(2, msg), jbc1Packet(255, msg), jbc1Packet(1, ""), jbc1AOT("aot")} {
		requireJBC1Error(t, raw, "JOSS-WIRE-008")
	}
}

func TestDecodeJossBackendResponseDuplicates(t *testing.T) {
	// Import identity does not include the slot assigned by the JIT linker.
	requireJBC1Error(t, jbc1Packet(0, "jit", 0, 4096, 4096, 4112, 4096, "\xc3", "",
		0, 0, 0, 2, "lib", "fn", 4096, "lib", "fn", 4104, ""), "JOSS-WIRE-008")

	for name, tables := range map[string][]any{
		"data":    {2, "k", 0, "k", 8, 0, 0, 0},
		"rodata":  {0, 2, "k", 0, "k", 0, 0, 0},
		"imports": {0, 0, 0, 2, "lib", "fn", 0, "lib", "fn", 0},
	} {
		t.Run(name, func(t *testing.T) {
			fields := []any{"elf", 4096, 4112, 8192, 4096, 4096, "\xc3", "x"}
			fields = append(fields, tables...)
			requireJBC1Error(t, jbc1Packet(0, append(fields, "exe")...), "JOSS-WIRE-008")
		})
	}
}

func TestDecodeJossBackendResponseBounds(t *testing.T) {
	for _, n := range []uint32{math.MaxInt32, math.MaxUint32} {
		requireJBC1Error(t, jbc1Packet(1, n), "JOSS-WIRE-007")
		// Replace each length/count in an otherwise complete minimal image.
		for _, field := range []int{0, 6, 7, 8, 9, 10, 11, 12} {
			fields := []any{"jit", 0, 4096, 4096, 4096, 4096, "\xc3", "", 0, 0, 0, 0, ""}
			fields[field] = n
			requireJBC1Error(t, jbc1Packet(0, fields...), "JOSS-WIRE-007")
		}
	}
}

func TestDecodeJossBackendResponseTableMinimums(t *testing.T) {
	// A row must fit without consuming later counts or the executable length.
	for _, tc := range []struct {
		table               string
		counts              []any
		rowBytes, tailBytes int
	}{
		{"data", []any{1}, 8, 16},
		{"rodata", []any{0, 1}, 8, 12},
		{"relocs", []any{0, 0, 1}, 20, 8},
		{"imports", []any{0, 0, 0, 1}, 12, 4},
	} {
		t.Run(tc.table, func(t *testing.T) {
			fields := []any{"elf", 4096, 4112, 8192, 4096, 4096, "\xc3", ""}
			raw := jbc1Packet(0, append(fields, tc.counts...)...)
			raw = append(raw, make([]byte, tc.rowBytes+tc.tailBytes-1)...)
			got, err := backend.DecodeJossBackendResponse(raw)
			if got != nil || err == nil || !strings.HasPrefix(err.Error(), "JOSS-WIRE-007:") || !strings.Contains(err.Error(), tc.table) {
				t.Fatalf("expected short %s table at count, got %+v, %v", tc.table, got, err)
			}
		})
	}
}
