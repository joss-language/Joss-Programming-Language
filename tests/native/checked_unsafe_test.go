package native_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestNative_CheckedUnsafeSafeLoadStoreAndNullPanic(t *testing.T) {
	cli := wbBuildJossCLI(t)

	t.Run("safe_load_store", func(t *testing.T) {
		const src = `public func rw(int $seed): int {
	int $out = 0
	unsafe {
		int $x = $seed
		explicit *int $p = &$x
		int $before = *$p
		(*$p) = 99
		echo $before
		echo *$p
		$out = $x
	}
	return $out
}
echo rw(42)
`
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		out, stderr := jitAndAOTStreams(t, cli, dir)
		if stderr != "" || out != "42\n99\n99\n" {
			t.Fatalf("unexpected safe load/store output: stdout=%q stderr=%q", out, stderr)
		}
	})

	t.Run("null_pointer_deref_caught_and_uncaught", func(t *testing.T) {
		const caughtSrc = `public func derefMaybeNull(bool $makeNull): int {
	int $out = 0
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		($makeNull) ? {
			$p = null
		}
		$out = *$p
	}
	return $out
}
try {
	echo derefMaybeNull(true)
} catch ($e) {
	echo strval($e)
}
`
		const uncaughtSrc = `public func derefMaybeNull(bool $makeNull): int {
	int $out = 0
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		($makeNull) ? {
			$p = null
		}
		$out = *$p
	}
	return $out
}
echo derefMaybeNull(true)
`
		required := []string{
			"JOSS-MEM-011",
			"null pointer dereference",
			"Invalid or unaligned native word address",
		}
		assertContainsAll := func(t *testing.T, label string, output []byte) {
			t.Helper()
			for _, sub := range required {
				if !bytes.Contains(output, []byte(sub)) {
					t.Fatalf("%s missing %q in output:\n%s", label, sub, output)
				}
			}
		}

		// (a) Caught via try/catch in both AOT and JIT.
		caughtDir := t.TempDir()
		caughtFile := filepath.Join(caughtDir, "main.joss")
		if err := os.WriteFile(caughtFile, []byte(caughtSrc), 0600); err != nil {
			t.Fatal(err)
		}
		caughtExe, buildOut, err := wbBuildWithCLI(t, caughtDir, "main.joss", "null_caught", "")
		if err != nil {
			t.Fatalf("build caught null deref failed: %v\n%s", err, buildOut)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		aotCmd := exec.CommandContext(ctx, caughtExe)
		aotCmd.Dir = caughtDir
		var aotStdout, aotStderr bytes.Buffer
		aotCmd.Stdout, aotCmd.Stderr = &aotStdout, &aotStderr
		aotErr := aotCmd.Run()
		cancel()
		if aotErr != nil {
			t.Fatalf("AOT caught null deref failed: err=%v stdout=%q stderr=%q", aotErr, aotStdout.String(), aotStderr.String())
		}
		if aotStderr.Len() != 0 {
			t.Fatalf("AOT caught null deref wrote unexpected stderr: %q", aotStderr.String())
		}
		assertContainsAll(t, "AOT caught", aotStdout.Bytes())

		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		cmd := exec.CommandContext(ctx, cli, "run", caughtFile)
		cmd.Dir = caughtDir
		var jitStdout, jitStderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &jitStdout, &jitStderr
		jitErr := cmd.Run()
		cancel()
		if jitErr != nil {
			t.Fatalf("JIT caught null deref failed: %v\nstdout=%q\nstderr=%q", jitErr, jitStdout.String(), jitStderr.String())
		}
		if !bytes.Equal(jitStdout.Bytes(), aotStdout.Bytes()) {
			t.Fatalf("caught JIT/AOT mismatch:\nJIT=%q\nAOT=%q\nJIT stderr=%q", jitStdout.String(), aotStdout.String(), jitStderr.String())
		}
		assertContainsAll(t, "JIT caught", jitStdout.Bytes())

		// (b) Uncaught exits cleanly with code 1 (no segfault) in both AOT and JIT.
		uncaughtDir := t.TempDir()
		uncaughtFile := filepath.Join(uncaughtDir, "main.joss")
		if err := os.WriteFile(uncaughtFile, []byte(uncaughtSrc), 0600); err != nil {
			t.Fatal(err)
		}
		uncaughtExe, buildOut, err := wbBuildWithCLI(t, uncaughtDir, "main.joss", "null_uncaught", "")
		if err != nil {
			t.Fatalf("build uncaught null deref failed: %v\n%s", err, buildOut)
		}
		aotUncaughtOut, aotUncaughtCode, err := wbRunBinary(t, uncaughtExe, uncaughtDir, nil)
		if err == nil || aotUncaughtCode != 1 {
			t.Fatalf("AOT uncaught null deref expected exit 1, got code=%d err=%v out=%q", aotUncaughtCode, err, aotUncaughtOut)
		}
		assertContainsAll(t, "AOT uncaught", []byte(aotUncaughtOut))

		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		cmd = exec.CommandContext(ctx, cli, "run", uncaughtFile)
		cmd.Dir = uncaughtDir
		jitUncaughtOut, jitUncaughtErr := cmd.CombinedOutput()
		cancel()
		if jitUncaughtErr == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("JIT uncaught null deref expected exit 1, got err=%v state=%v out=%q", jitUncaughtErr, cmd.ProcessState, jitUncaughtOut)
		}
		assertContainsAll(t, "JIT uncaught", jitUncaughtOut)
	})
}

func buildUnalignedPairProgram(write bool) *ir.Program {
	p := ir.NewProgram("unaligned_struct_check")
	p.ClassLayouts["Pair"] = &ir.ClassLayout{
		Name:         "Pair",
		IsStruct:     true,
		AllocSize:    32,
		FieldOffsets: map[string]int32{"__joss_cls": 0, "x": 8, "y": 16},
		FieldTypes:   map[string]typesystem.Type{"x": typesystem.Parse("int"), "y": typesystem.Parse("int")},
	}
	typ := ir.PtrType(ir.StructType("Pair", nil))
	access := ir.NewFunction("access", ir.TypeI64)
	obj := access.AddParam("pair", typ)
	if write {
		access.EntryBlock.AddInstruction(&ir.StoreFieldInst{Obj: obj, FieldName: "x", Val: ir.NewConstInt(8, ir.TypeI64)})
		access.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	} else {
		x := access.NewTemp(ir.TypeI64, "x")
		access.EntryBlock.AddInstruction(&ir.LoadFieldInst{Obj: obj, FieldName: "x", Dest: x})
		access.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: x})
	}
	p.AddFunction(access)

	mainFn := ir.NewFunction("main", ir.TypeI64)
	unaligned := mainFn.NewTemp(typ, "unaligned")
	mainFn.EntryBlock.AddInstruction(&ir.CastInst{
		Dest:       unaligned,
		Val:        ir.NewConstInt(4097, ir.TypeI64),
		TargetType: typ,
	})
	result := mainFn.NewTemp(ir.TypeI64, "result")
	mainFn.EntryBlock.AddInstruction(&ir.CallInst{Callee: "access", Dest: result, Args: []ir.Value{unaligned}})
	mainFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
	p.AddFunction(mainFn)
	return p
}

func TestNative_CheckedUnsafeUnalignedPointerPanic(t *testing.T) {
	required := []string{
		"JOSS-MEM-011",
		"unaligned pointer dereference",
		"Invalid or unaligned native word address",
	}
	assertContainsAll := func(t *testing.T, label string, output []byte) {
		t.Helper()
		for _, sub := range required {
			if !bytes.Contains(output, []byte(sub)) {
				t.Fatalf("%s missing %q in output:\n%s", label, sub, output)
			}
		}
	}

	for _, tc := range []struct {
		name  string
		write bool
	}{
		{name: "read", write: false},
		{name: "write", write: true},
	} {
		t.Run("aot_"+tc.name, func(t *testing.T) {
			p := buildUnalignedPairProgram(tc.write)
			image, _, err := backend.SelectCodeEmitter(backend.HostTarget(), false).Compile(p)
			if err != nil {
				t.Fatalf("compile unaligned AOT program: %v", err)
			}
			exe := filepath.Join(t.TempDir(), "unaligned_checked")
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			if err := os.WriteFile(exe, image, 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			cmd := exec.CommandContext(ctx, exe)
			out, runErr := cmd.CombinedOutput()
			cancel()
			if runErr == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
				t.Fatalf("AOT unaligned %s expected exit 1, got err=%v state=%v out=%q", tc.name, runErr, cmd.ProcessState, out)
			}
			assertContainsAll(t, "AOT unaligned "+tc.name, out)
		})

		t.Run("jit_"+tc.name, func(t *testing.T) {
			if os.Getenv("JOSS_UNALIGNED_JIT_CHILD") == "1" {
				p := buildUnalignedPairProgram(tc.write)
				execMem, err := backend.SelectCodeEmitter(backend.HostTarget(), true).CompileInMemory(p)
				if err != nil {
					fmt.Fprintf(os.Stderr, "COMPILE_FAILED: %v\n", err)
					os.Exit(2)
				}
				defer execMem.Free()
				code, err := execMem.Execute()
				if err != nil {
					fmt.Fprintf(os.Stderr, "COMPILE_FAILED: %v\n", err)
					os.Exit(2)
				}
				os.Exit(code)
			}

			subtest := "^TestNative_CheckedUnsafeUnalignedPointerPanic$/^jit_" + tc.name + "$"
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run="+subtest)
			cmd.Env = append(os.Environ(), "JOSS_UNALIGNED_JIT_CHILD=1")
			out, runErr := cmd.CombinedOutput()
			cancel()
			if bytes.Contains(out, []byte("COMPILE_FAILED:")) {
				t.Fatalf("JIT unaligned %s failed to compile/execute:\n%s", tc.name, out)
			}
			if runErr == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
				t.Fatalf("JIT unaligned %s expected exit 1, got err=%v state=%v out=%q", tc.name, runErr, cmd.ProcessState, out)
			}
			assertContainsAll(t, "JIT unaligned "+tc.name, out)
		})
	}
}

func TestNative_StdMemAndNetContracts(t *testing.T) {
	const src = `public func checkMem(): string {
	var $buf = new JossBuffer(16)
	defer { $buf->free() }
	$buf->appendString("hello")
	$buf->appendByte(32)
	$buf->append("world")
	$buf->appendInt(42)
	$buf->set(5, 45)
	guard ($buf->len() == 13 && $buf->cap() >= 16 && $buf->get(0) == 104) : {
		throw "JossBuffer contract mismatch"
	}
	string $joined = $buf->toString()
	$buf->reset()
	guard ($buf->len() == 0) : {
		throw "JossBuffer reset mismatch"
	}

	string $raw = "JossNet!"
	var $view = new JossByteView($raw, 0, 8)
	var $sub = $view->subview(4, 3)
	guard ($view->len() == 8 && $sub->len() == 3 && $sub->get(0) == 78 && $sub->byteOrZero(9) == 0) : {
		throw "JossByteView contract mismatch"
	}
	return $joined . "|" . $sub->snapshot(0, 3)
}

public func checkNet(): string {
	array<int> $v4 = JossIPAddress::parse("127.0.0.1")
	array<int> $badRange = JossIPAddress::parse("999.0.0.1")
	array<int> $badZero = JossIPAddress::parse("01.2.3.4")
	array<int> $v6 = JossIPAddress::parse("2001:db8::1")
	array<int> $loopback = JossIPAddress::parse("::1")
	guard (count($v4) == 4 && $v4[0] == 127 && $v4[3] == 1) : {
		throw "IPv4 parse mismatch"
	}
	guard (count($badRange) == 0 && count($badZero) == 0) : {
		throw "IPv4 validation mismatch"
	}
	guard (count($v6) == 16 && $v6[0] == 32 && $v6[1] == 1 && $v6[2] == 13 && $v6[3] == 184 && $v6[15] == 1) : {
		throw "IPv6 parse mismatch"
	}
	guard (count($loopback) == 16 && $loopback[15] == 1) : {
		throw "IPv6 loopback mismatch"
	}

	JossBytes $query = JossDNSMessage::query("Example.COM.", 1, 4660)
	guard ($query->len() == 29 && $query->readU16BE(0) == 4660 && $query->readU16BE(4) == 1) : {
		throw "DNS query mismatch"
	}

	JossBytes $resp = new JossBytes()
	$resp->writeU16BE(4660)
	$resp->writeU16BE(33152)
	$resp->writeU16BE(1)
	$resp->writeU16BE(1)
	$resp->writeU16BE(0)
	$resp->writeU16BE(0)
	int $i = 12
	while ($i < $query->len()) {
		$resp->writeU8($query->readU8($i))
		$i++
	}
	$resp->writeU8(192)
	$resp->writeU8(12)
	$resp->writeU16BE(1)
	$resp->writeU16BE(1)
	$resp->writeU32BE(60)
	$resp->writeU16BE(4)
	$resp->writeU8(93)
	$resp->writeU8(184)
	$resp->writeU8(216)
	$resp->writeU8(34)

	JossDNSReply $reply = JossDNSMessage::answer($resp, "example.com", 1, 4660)
	guard ($reply->code == 0 && !$reply->truncated && $reply->canonicalName == "example.com" && count($reply->addresses) == 1) : {
		throw "DNS reply header mismatch"
	}
	array<int> $addr = $reply->addresses[0]->bytes
	guard (count($addr) == 4 && $addr[0] == 93 && $addr[1] == 184 && $addr[2] == 216 && $addr[3] == 34) : {
		throw "DNS reply address mismatch"
	}

	bool $rejected = false
	try {
		JossDNSMessage::answer($resp, "example.com", 1, 9999)
	} catch ($e) {
		$rejected = str_contains(strval($e), "invalid size or transaction identifier")
	}
	guard ($rejected) : {
		throw "DNS mismatched id was not rejected"
	}
	return $reply->canonicalName . ":" . strval($addr[0]) . "." . strval($addr[1]) . "." . strval($addr[2]) . "." . strval($addr[3])
}

echo checkMem()
echo checkNet()
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	want := "hello-world42|Net\nexample.com:93.184.216.34\n"
	if stderr != "" || out != want {
		t.Fatalf("std/mem + std/net mismatch:\nstdout=%q\nstderr=%q\nwant=%q", out, stderr, want)
	}
	if !strings.Contains(out, "hello-world42|Net") {
		t.Fatalf("unexpected output: %q", out)
	}
}
