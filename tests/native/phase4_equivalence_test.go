package native_test

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestPhase4_OptimizationEquivalenceWithEffectsAndExceptions(t *testing.T) {
	source := `
public class Counter {
	public int $value = 0;

	public func add(int $delta): int {
		$this->value = $this->value + $delta;
		return $this->value;
	}
}

public func computeEffect(Counter $c, int $x): int {
	int $v = $c->add($x);
	print("step:" . strval($v));
	return $v * 2;
}

public func runCheck(): void {
	Counter $c = new Counter();
	array<int> $items = [10, 20, 30, 40];
	int $acc = 0;
	int $i = 0;
	while ($i < count($items)) {
		$acc = $acc + computeEffect($c, $items[$i]);
		$i = $i + 1;
	}
	print("acc:" . strval($acc));

	int $recovered = 0;
	try {
		throw "boom";
	} catch ($err) {
		print("caught:" . strval($err));
		$recovered = 77;
	}

	var $fn = func(int $a, int $b): int {
		return ($a * 4) + ($b - 2);
	};
	print("closure:" . strval($fn($recovered, 12)));
	print("final:" . strval($c->value));
}

runCheck();
`
	p := parser.NewParser(parser.NewLexer(source))
	progAST := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parser errors: %v", p.Errors())
	}
	units := []analyzer.SourceUnit{{Path: "phase4_equiv.joss", Program: progAST}}
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("semantic errors: %v", prep.Diagnostics)
	}

	unoptProg, err := ir.NewLowerer(prep, nil).LowerProgram("phase4_equiv_unopt")
	if err != nil {
		t.Fatalf("lower unopt failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(unoptProg); err != nil {
		t.Fatalf("verify unopt failed: %v", err)
	}

	optProg, err := ir.NewLowerer(prep, nil).LowerProgram("phase4_equiv_opt")
	if err != nil {
		t.Fatalf("lower opt failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(optProg); err != nil {
		t.Fatalf("verify opt (pre) failed: %v", err)
	}
	if err := ir.OptimizeProgram(optProg); err != nil {
		t.Fatalf("OptimizeProgram failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(optProg); err != nil {
		t.Fatalf("verify opt (post) failed: %v", err)
	}

	tmpDir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	unoptExe := filepath.Join(tmpDir, "unopt"+ext)
	optExe := filepath.Join(tmpDir, "opt"+ext)

	target := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if _, err := backend.BuildProgram(unoptProg, backend.BuildOptions{
		Target:     target,
		Backend:    backend.BackendNative,
		OutputPath: unoptExe,
	}); err != nil {
		t.Fatalf("build unopt failed: %v", err)
	}
	if _, err := backend.BuildProgram(optProg, backend.BuildOptions{
		Target:     target,
		Backend:    backend.BackendNative,
		OutputPath: optExe,
	}); err != nil {
		t.Fatalf("build opt failed: %v", err)
	}

	run := func(exe string) (string, string, int) {
		cmd := exec.Command(exe)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("run %s failed: %v", exe, err)
			}
		}
		return stdout.String(), stderr.String(), code
	}

	uOut, uErr, uCode := run(unoptExe)
	oOut, oErr, oCode := run(optExe)

	wantOut := "step:10\nstep:30\nstep:60\nstep:100\nacc:400\ncaught:boom\nclosure:318\nfinal:100\n"
	if uCode != 0 || oCode != 0 {
		t.Fatalf("non-zero exit codes: unopt=%d opt=%d (uErr=%q oErr=%q)", uCode, oCode, uErr, oErr)
	}
	if uOut != wantOut || oOut != wantOut {
		t.Fatalf("output mismatch:\nwant:  %q\nunopt: %q\nopt:   %q", wantOut, uOut, oOut)
	}
	if uErr != oErr {
		t.Fatalf("stderr mismatch: unopt=%q opt=%q", uErr, oErr)
	}
}
