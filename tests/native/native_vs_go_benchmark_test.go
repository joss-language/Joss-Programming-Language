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

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func readProcessRSSKB(pid int) int64 {
	if runtime.GOOS != "linux" {
		return -1
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			var kb int64
			_, _ = fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "VmRSS:")), "%d", &kb)
			return kb
		}
	}
	return -1
}

func TestBenchmark_NativeVsGo_ComputeAndWeb(t *testing.T) {

	t.Run("Compute_Fib28", func(t *testing.T) {
		source := `
public func fib(int $n): int {
	($n <= 1) ? {
		return $n;
	}
	return fib($n - 1) + fib($n - 2);
}

print(fib(28));
`
		// 1. Go Interpreter
		p := parser.NewParser(parser.NewLexer(source))
		prog := p.ParseProgram()
		units := []analyzer.SourceUnit{{Path: "fib28.joss", Program: prog}}
		prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
		if prep.HasErrors() {
			t.Fatalf("analysis errors: %v", prep.Diagnostics)
		}

		tGo0 := time.Now()
		var goOut bytes.Buffer
		rt := core.NewRuntime()
		rt.Out = &goOut
		rt.ExecutePrepared(prep)
		rt.Free()
		goDur := time.Since(tGo0)

		// 2. Lower to IR
		irProg, err := ir.NewLowerer(prep, nil).LowerProgram("fib28")
		if err != nil {
			t.Fatalf("lowering failed: %v", err)
		}
		if err := ir.NewVerifier().Verify(irProg); err != nil {
			t.Fatalf("verify failed: %v", err)
		}

		tmpDir := t.TempDir()
		nativeExe := filepath.Join(tmpDir, "fib28_native")
		llvmExe := filepath.Join(tmpDir, "fib28_llvm")

		resNative, err := backend.BuildProgram(irProg, backend.BuildOptions{
			Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
			Backend:    backend.BackendNative,
			OutputPath: nativeExe,
		})
		if err != nil {
			t.Fatalf("BackendNative build failed: %v", err)
		}

		resLLVM, err := backend.BuildProgram(irProg, backend.BuildOptions{
			Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
			Backend:    backend.BackendAuto,
			OutputPath: llvmExe,
		})
		if err != nil {
			t.Fatalf("BackendLLVM build failed: %v", err)
		}

		tNat0 := time.Now()
		outNat, err := exec.Command(nativeExe).CombinedOutput()
		natDur := time.Since(tNat0)
		if err != nil {
			t.Fatalf("native exec failed: %v", err)
		}

		tLLVM0 := time.Now()
		outLLVM, err := exec.Command(llvmExe).CombinedOutput()
		llvmDur := time.Since(tLLVM0)
		if err != nil {
			t.Fatalf("llvm exec failed: %v", err)
		}

		want := "317811"
		if strings.TrimSpace(goOut.String()) != want || strings.TrimSpace(string(outNat)) != want || strings.TrimSpace(string(outLLVM)) != want {
			t.Fatalf("mismatch: go=%q native=%q llvm=%q", goOut.String(), string(outNat), string(outLLVM))
		}

		t.Logf("[Compute fib(28)] Go Interpreter: exec=%v", goDur)
		t.Logf("[Compute fib(28)] Native Integrated: exec=%v (%.1fx faster), size=%d bytes", natDur, float64(goDur)/float64(natDur), resNative.ExecutableSize)
		t.Logf("[Compute fib(28)] Native LLVM+LLD:   exec=%v (%.1fx faster), size=%d bytes", llvmDur, float64(goDur)/float64(llvmDur), resLLVM.ExecutableSize)
	})

	t.Run("WebApp_TutorialWeb_NativeServer", func(t *testing.T) {
		origWd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		repoRoot := filepath.Clean(filepath.Join(origWd, "..", ".."))
		webDir := filepath.Join(repoRoot, "ejemplos", "tutorial-web")
		tmpDir := t.TempDir()

		// Build Native AOT Web App binary (BackendLLVM, zero Go runtime)
		if err := os.Chdir(webDir); err != nil {
			t.Fatal(err)
		}
		defer os.Chdir(origWd)

		units, parseDiags := analyzer.LoadProject("main.joss", "app")
		if len(parseDiags) > 0 {
			t.Fatalf("parse diags: %v", parseDiags)
		}
		report := core.AnalyzeSourceUnits(units)
		if report.HasErrors() {
			t.Fatalf("analysis errors: %v", report.Diagnostics)
		}
		reach := analyzer.BuildReachabilityGraph(report.Prepared, analyzer.ReachabilityOptions{
			Entrypoint: "main.joss",
			RouteFiles: []string{"routes.joss", "api.joss"},
		})
		irProg, err := ir.LowerAndVerify(report.Prepared, "tutorial_web", reach)
		if err != nil {
			t.Fatalf("LowerAndVerify failed: %v", err)
		}

		nativeWebBin := filepath.Join(tmpDir, "tutorial_web_native")
		if runtime.GOOS == "windows" {
			nativeWebBin += ".exe"
		}
		resNat, err := backend.BuildProgram(irProg, backend.BuildOptions{
			Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
			Backend:    backend.BackendAuto,
			OutputPath: nativeWebBin,
		})
		if err != nil {
			t.Fatalf("BuildProgram(BackendLLVM) failed: %v", err)
		}

		const numReqs = 50
		benchServer := func(label, binPath, port string) (coldStart time.Duration, reqTotal time.Duration, rssKB int64) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binPath)
			cmd.Dir = webDir
			cmd.Env = append(os.Environ(), "HOST=127.0.0.1", "PORT="+port, "DISABLE_WATCHDOG=true", "APP_ENV=production")
			tStart := time.Now()
			if err := cmd.Start(); err != nil {
				t.Fatalf("%s start failed: %v", label, err)
			}
			defer func() {
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			}()

			addr := "127.0.0.1:" + port
			ready := false
			for i := 0; i < 250; i++ {
				if resp, rerr := httpGetLocal(addr, "/"); rerr == nil && strings.Contains(resp, "200 OK") {
					coldStart = time.Since(tStart)
					ready = true
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if !ready {
				t.Fatalf("%s failed to become ready on %s", label, addr)
			}

			tReq := time.Now()
			for i := 0; i < numReqs; i++ {
				path := "/"
				if i%2 == 1 {
					path = "/saludo/Joss"
				}
				resp, rerr := httpGetLocal(addr, path)
				if rerr != nil || !strings.Contains(resp, "200 OK") {
					t.Fatalf("%s req %d (%s) failed: err=%v", label, i, path, rerr)
				}
			}
			reqTotal = time.Since(tReq)
			rssKB = readProcessRSSKB(cmd.Process.Pid)
			return coldStart, reqTotal, rssKB
		}

		natCold, natTotal, natRSS := benchServer("Native-AOT", nativeWebBin, "18997")
		natRPS := float64(numReqs) / natTotal.Seconds()

		t.Logf("[Web tutorial-web] Native AOT: binary=%d bytes (%.2f MB), cold_start=%v, %d reqs=%v (%.0f req/s, avg=%v), RSS=%d KB",
			resNat.ExecutableSize, float64(resNat.ExecutableSize)/(1024*1024), natCold, numReqs, natTotal, natRPS, natTotal/numReqs, natRSS)
	})
}

func TestBenchmark_Phase4OptimizerGains(t *testing.T) {
	source := `
struct BenchVec {
    int x,
    int y
}

public func p4Fib(int $n): int {
    ($n <= 1) ? {
        return $n
    }
    return p4Fib($n - 1) + p4Fib($n - 2)
}

public func runBench(): int {
    int $structAcc = 0
    int $i = 0
    while ($i < 100000) {
        BenchVec $v = new BenchVec($i, $i * 4)
        $structAcc = $structAcc + $v->x + $v->y
        $i++
    }

    array<int> $arr = [1, 2, 3, 4, 5, 6, 7, 8]
    int $arrAcc = 0
    int $outer = 0
    while ($outer < 12500) {
        int $j = 0
        while ($j < count($arr)) {
            ($j >= 0 && $j < count($arr)) ? {
                $arrAcc = $arrAcc + $arr[$j]
            }
            $j++
        }
        $outer++
    }

    int $f = p4Fib(28)
    print($structAcc)
    print($arrAcc)
    print($f)
    return 0
}
runBench()
`
	tLower0 := time.Now()
	p := parser.NewParser(parser.NewLexer(source))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parse errors: %v", p.Errors())
	}
	units := []analyzer.SourceUnit{{Path: "phase4_bench.joss", Program: prog}}
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analysis errors: %v", prep.Diagnostics)
	}
	irProg, err := ir.NewLowerer(prep, nil).LowerProgram("phase4_bench")
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	tmpDir := t.TempDir()
	outExe := filepath.Join(tmpDir, "phase4_bench")
	if runtime.GOOS == "windows" {
		outExe += ".exe"
	}
	res, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Backend:    backend.BackendAuto,
		OutputPath: outExe,
	})
	if err != nil {
		t.Fatalf("BuildProgram failed: %v", err)
	}
	compileDur := time.Since(tLower0)

	tRun0 := time.Now()
	out, err := exec.Command(outExe).CombinedOutput()
	runDur := time.Since(tRun0)
	if err != nil {
		t.Fatalf("phase4_bench run failed: %v\n%s", err, string(out))
	}
	got := strings.Join(strings.Fields(string(out)), " ")
	const want = "24999750000 450000 317811"
	if got != want {
		t.Fatalf("phase4_bench output mismatch: got=%q want=%q", got, want)
	}
	t.Logf("[Phase 4 Optimizer Gains] compile=%v, exec=%v, binary=%d bytes", compileDur, runDur, res.ExecutableSize)
}
