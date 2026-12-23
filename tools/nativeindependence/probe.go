package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const program = "print(6 * 7)\n"

func runCommand(dir, exe, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin = strings.NewReader(input)
	temp := dir
	if len(args) != 0 && (args[0] == "run" || args[0] == "eval") {
		// Both commands promise in-memory execution for this probe. A regular
		// file as temp root blocks both the linked cache and the short-lived
		// eval executable, which would otherwise disappear before inspection.
		temp = exe
	}
	// Empty search path, fresh home and temp space. Do not inherit JOSS_*,
	// application credentials, toolchains, global configuration or JIT caches.
	cmd.Env = []string{"PATH=" + filepath.Join(dir, "empty"), "HOME=" + dir, "USERPROFILE=" + dir,
		"LOCALAPPDATA=" + dir, "APPDATA=" + dir, "TMP=" + temp, "TEMP=" + temp, "TMPDIR=" + temp, "LANG=C"}
	if root := os.Getenv("SystemRoot"); root != "" {
		cmd.Env = append(cmd.Env, "SystemRoot="+root)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	fmt.Printf("%s %s: exit=%d stdout=%q stderr=%q\n", filepath.Base(exe), strings.Join(args, " "), cmd.ProcessState.ExitCode(), stdout.String(), stderr.String())
	if err != nil {
		return "", errors.Join(err, ctx.Err())
	}
	if stderr.Len() != 0 {
		return "", fmt.Errorf("unexpected stderr: %q", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "joss-jit-cache")); !os.IsNotExist(err) {
		return "", errors.New("linked JIT cache detected or inaccessible")
	}
	return stdout.String(), nil
}

func probe(base, cli string) error {
	var failures []error
	var jit string
	for _, tc := range []struct {
		name          string
		args          []string
		stdin, marker string
	}{
		{"run", []string{"run", "main.joss"}, "", ""},
		{"build", []string{"build", "main.joss", "-o", executable("app")}, "", ""},
		{"server", []string{"server", "start", "--no-watch"}, "", "\n42\n"},
		{"program", []string{"program", "start"}, "", "\n42\n"},
		{"test", []string{"test", "."}, "", "phase52-arithmetic"},
		{"eval", []string{"eval", "print(6 * 7)"}, "", ""},
		{"repl", []string{"repl"}, "6 * 7\nexit\n", "=> 42\n"},
		{"emit-ir", []string{"emit-ir", "main.joss", "-o", "main.ir"}, "", ""},
	} {
		dir := filepath.Join(base, tc.name)
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
		file, source := "main.joss", program
		if tc.name == "test" {
			file, source = "arithmetic_test.joss", `test("phase52-arithmetic", func() { assertEqual(6 * 7, 42) })`
		}
		if tc.name != "eval" && tc.name != "repl" {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(source), 0600); err != nil {
				return err
			}
		}
		out, err := runCommand(dir, cli, tc.stdin, tc.args...)
		if err == nil && !strings.Contains("\n"+out, tc.marker) {
			err = fmt.Errorf("missing output %q", tc.marker)
		}
		if err == nil {
			switch tc.name {
			case "run", "eval":
				if out != "42\n" {
					err = fmt.Errorf("expected 42 and newline")
				}
				if tc.name == "run" {
					jit = out
				}
			case "build":
				// Execute the new binary with no application source in its working directory.
				if err = os.Remove(filepath.Join(dir, file)); err == nil {
					var aot string
					aot, err = runCommand(dir, filepath.Join(dir, executable("app")), "")
					if err == nil && (aot != "42\n" || aot != jit) {
						err = fmt.Errorf("AOT %q differs from expected JIT output %q", aot, jit)
					}
				}
			case "test":
				if !strings.Contains(out, "PASS (1 tests passed, 0 failed") {
					err = fmt.Errorf("expected one passing test")
				}
			case "emit-ir":
				var ir []byte
				ir, err = os.ReadFile(filepath.Join(dir, "main.ir"))
				if err == nil && (!bytes.HasPrefix(ir, []byte("; Joss Native IR:")) || !bytes.Contains(ir, []byte("func @main("))) {
					err = fmt.Errorf("missing main IR")
				}
			}
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", tc.name, err))
		}
	}
	return errors.Join(failures...)
}
