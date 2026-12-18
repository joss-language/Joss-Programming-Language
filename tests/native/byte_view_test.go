package native_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

const byteViewProbe = `
public func main(): int {
    string $text = "ñZ"
    guard (__joss_string_byte_at("", 0) == 0) : { return 1 }
    guard (__joss_string_byte_at($text, -1) == 0) : { return 2 }
    guard (__joss_string_byte_at($text, 0) == 195) : { return 3 }
    guard (__joss_string_byte_at($text, 1) == 177) : { return 4 }
    guard (__joss_string_byte_at($text, 2) == 90) : { return 5 }
    guard (__joss_string_byte_at($text, 3) == 0) : { return 6 }
    guard (__joss_string_byte_at($text, 9223372036854775807) == 0) : { return 7 }
    guard (__joss_view_size($text) == 3 && strlen($text) == 2) : { return 8 }
    return 0
}`

func TestByteViewOwner(t *testing.T) {
	for _, target := range []backend.Target{{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"}, {OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"}, {OS: "android", Arch: "arm64"}} {
		t.Run(target.OS+"-"+target.Arch, func(t *testing.T) {
			prog := lowerTestProgram(t, byteViewProbe, "byte_view_probe", target, true)
			if prog.Functions["__joss_view_byte"] == nil {
				t.Fatal("missing Joss implementation")
			}
			if target != backend.HostTarget() {
				_, _, err := backend.SelectCodeEmitter(target, false).Compile(prog)
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			out := filepath.Join(t.TempDir(), "bytes")
			if target.OS == "windows" {
				out += ".exe"
			}
			if _, err := backend.BuildProgram(prog, backend.BuildOptions{Target: target, Backend: backend.BackendAuto, OutputPath: out}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if data, err := exec.CommandContext(ctx, out).CombinedOutput(); err != nil || len(data) > 0 {
				t.Fatalf("AOT: %v, %q", err, data)
			}
			block, err := backend.SelectCodeEmitter(target, true).CompileInMemory(prog)
			if err != nil {
				t.Fatal(err)
			}
			defer block.Free()
			if code, err := block.Execute(); err != nil || code != 0 {
				t.Fatalf("JIT: %d, %v", code, err)
			}
		})
	}
}

func TestNativeManagedByteStrings(t *testing.T) {
	assertManagedOutput(t, []byte(`public func main(): int {
    var $buffer = new ByteBuffer(3)
    $buffer->appendByte(65)
    $buffer->appendByte(0)
    $buffer->appendByte(255)
    string $snapshot = $buffer->toString()
    $buffer->free()
    echo __joss_binary_length("normal")
    echo __joss_binary_length($snapshot)
    echo __joss_string_byte_at($snapshot, 2)
    echo __joss_string_byte_at(__joss_byte_string(321), 0)
    echo __joss_string_byte_at(__joss_byte_string(-1), 0)
    echo (__joss_byte_string(0) === "")
    return 0
}`), "-1\n3\n255\n65\n255\ntrue\n")
}

func TestNativeBinaryCodecs(t *testing.T) {
	data := make([]byte, 256)
	var escaped strings.Builder
	for i := range data {
		data[i] = byte(i)
		c := byte(i)
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.~", rune(c)) {
			escaped.WriteByte(c)
		} else {
			fmt.Fprintf(&escaped, "%%%02X", c)
		}
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	src := fmt.Sprintf(`string $bytes = urldecode("%s")
echo base64_encode($bytes)
echo urlencode(base64_decode("%s"))
echo rawurlencode($bytes)
string $framed = "2\r\n" . urldecode("A%%00") . "\r\n2\r\n" . urldecode("B%%FF") . "\r\n0\r\n\r\n"
echo base64_encode(__joss_http_decode_chunks($framed))
echo base64_encode(__joss_ws_bytes_string([65,0,66,255]))
echo base64_encode(urldecode("%%00"))
echo base64_encode(urldecode("%%00%%00"))
echo base64_encode(urldecode("%%00%%00%%00"))
echo base64_encode("é")
echo strlen(base64_decode(base64_encode(str_repeat(urldecode("A%%00B%%FF"), 16384))))
echo base64_encode("")
echo base64_decode("")
echo rawurlencode(base64_decode("QQBCAP8="))
`, escaped.String(), encoded)
	assertManagedOutput(t, []byte(src), encoded+"\n"+escaped.String()+"\n"+escaped.String()+"\nQQBC/w==\nQQBC/w==\nAA==\nAAA=\nAAAA\nw6k=\n65536\n\n\nA%00B%00%FF\n")
}

func TestNativeBinaryStreams(t *testing.T) {
	assertManagedOutput(t, []byte(`string $data = urldecode("A%00B%0A%00%FF")
var $writer = FileStream::open("binary.dat", "w")
echo $writer->write($data)
$writer->close()
var $stream = FileStream::open("binary.dat", "r")
echo base64_encode($stream->read(3))
echo base64_encode($stream->read(100))
echo strlen($stream->read(1))
$stream->close()
var $lines = StreamReader::open("binary.dat")
echo base64_encode($lines->readLine())
echo base64_encode($lines->readLine())
$lines->close()
echo base64_encode(file_get_contents("binary.dat"))
`), "6\nQQBC\nCgD/\n0\nQQBC\nAP8=\nQQBCCgD/\n")
}

func TestNativeBinaryFields(t *testing.T) {
	assertManagedOutput(t, []byte(`var $sqlite = new JossBytes()
foreach ([2,19,65,0,66] as $byte) { $sqlite->writeU8($byte) }
map $record = JossSQLiteRecord::decode($sqlite)
array<JossSQLiteField> $fields = $record["fields"]
JossSQLiteField $field = $fields[0]
echo base64_encode($field->value)
var $mysql = new JossBytes()
foreach ([0,0,3,65,0,66] as $byte) { $mysql->writeU8($byte) }
var $col = new JossMySQLColumn("s",253,0,45,0,32)
map $row = JossMySQLPreparedResults::decodeRow($mysql,[$col])
echo base64_encode($row["s"])
echo base64_encode(json_decode("\"A\\u0000B\""))
echo base64_encode(json_decode("\"a\\u0000\\u00e9\\u20ac\\ud83d\\ude00\""))
echo json_verify(urldecode("true%00false"))
foreach ([167,231] as $type) {
    var $tds = new JossBytes()
    foreach ([129,1,0,0,0,0,0,1,0,$type,32,0,0,0,0,0,0,1,120,0,209] as $b) { $tds->writeU8($b) }
    ($type == 167) ? {
        foreach ([3,0,65,0,66] as $b) { $tds->writeU8($b) }
    } : {
        foreach ([6,0,65,0,0,0,66,0] as $b) { $tds->writeU8($b) }
    }
    $tds->writeU8(253)
    int $i = 0
    while ($i < 12) { $tds->writeU8(0); $i++ }
    map $result = JossSqlServerResults::decode($tds)
    array $rows = $result["rows"]
    echo base64_encode($rows[0]["x"])
}
`), "QQBC\nQQBC\nQQBC\n"+base64.StdEncoding.EncodeToString([]byte("a\x00é€😀"))+"\nfalse\nQQBC\nQQBC\n")
}
