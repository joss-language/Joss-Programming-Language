package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeResourceSafetyCLI(t *testing.T) {
	t.Setenv("JOSS_SUPPRESS_COMPLEXITY", "")
	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	run := func(src, args string, fail bool, want ...string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, cli, strings.Fields(args)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil || (err != nil) != fail {
			t.Fatalf("%s %v: %s", args, err, out)
		}
		for _, s := range want {
			if !strings.Contains(string(out), s) {
				t.Errorf("%s missing %s: %s", args, s, out)
			}
		}
	}
	for _, args := range []string{"check .", "run main.joss", "build main.joss", "server start --no-watch", "server start", "program start"} {
		run("var $b=new ByteBuffer(8)\necho $b->len()", args, true, "JOSS-MEM-008")
	}
	run("var $b=new ByteBuffer(8)\nvar $x=$b\ndefer { $x->free() }", "analyze main.joss", false, "alloc ByteBuffer", "alias $b", "free defer")
	run("var $b=new ByteBuffer(8)\n$b->free()\n$b->appendByte(1)", "analyze main.joss", true, "JOSS-MEM-009")
	run("string $data=base64_decode(\"QQBC\")\nint $i=0\nwhile (__joss_string_byte_at($data,$i)!=0){$i++}\necho chr(__joss_string_byte_at($data,0))", "check .", true, "JOSS-BINARY-001", "JOSS-BINARY-002")

	const scan = `string $text = "aé🙂"
int $i = 0
while ($i < 3) {
    echo substr($text, $i, 1)
    $i++
}`
	for _, cmd := range []string{"check .", "analyze main.joss", "build main.joss"} {
		run(scan, cmd, false, "JOSS-COMPLEXITY-003")
	}
	run(scan, "run main.joss", false, "JOSS-COMPLEXITY-003", "a\né\n🙂")

	const factory = `public func makeBuffer(): ByteBuffer { return new ByteBuffer(8) }
public func closeBuffer(ByteBuffer $b): void { $b->free() }
public func borrowBuffer(ByteBuffer $b): ByteBuffer { return $b }
`
	run(factory+`public func invalidBuffer(): ByteBuffer {
 var $b=makeBuffer()
 defer { closeBuffer($b) }
 return $b
}`, "check .", true, "JOSS-MEM-009")
	run(factory+"var $b=borrowBuffer(makeBuffer())\necho $b->len()", "check .", true, "JOSS-MEM-008")
	run(factory+"makeBuffer()", "check .", true, "JOSS-MEM-008", "main.joss:1")
	run(factory+"var $b=makeBuffer()\ncloseBuffer($b)\n$b->appendByte(1)", "analyze main.joss", true, "JOSS-MEM-009", "free @ main.joss:2", "creado en main.joss:1")
	run(factory+"var $b=makeBuffer()\ndefer { closeBuffer($b) }\n$b->appendByte(65)\necho $b->toString()", "run main.joss", false, "A")
}
