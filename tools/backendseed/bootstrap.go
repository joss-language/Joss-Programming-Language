package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	leaf "github.com/jossecurity/joss/std/compiler/native"
)

//go:embed testdata/bootstrap.joss
var bootstrapEntry []byte

// The reference can only compile the Joss driver. It does not see our CLI,
// generated Go files or seed payload. The driver consumes the same verified
// JNB1 request as a self-hosted generation.
func externalBootstrap(compiler string, req []byte) ([]byte, error) {
	metadata, err := os.ReadFile("migration/native-reference.json")
	if err != nil {
		return nil, err
	}
	var ref struct {
		Compiler string
		Hosts    map[string]struct{ SHA256 string }
		Probe    struct {
			Path, SHA256 string
			Expected     struct {
				Stdout, Stderr string
				Exit           int
			}
		}
	}
	if err = json.Unmarshal(metadata, &ref); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(compiler)
	if err != nil {
		return nil, err
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	host := runtime.GOOS + "-" + runtime.GOARCH
	hash := fmt.Sprintf("%x", sha256.Sum256(binary))
	if hash != ref.Hosts[host].SHA256 || ref.Compiler == "" {
		return nil, fmt.Errorf("unverified reference for %s (sha256 %s)", host, hash)
	}
	probe, err := os.ReadFile(ref.Probe.Path)
	if err != nil {
		return nil, err
	}
	probe = leaf.CanonicalSource(probe)
	if fmt.Sprintf("%x", sha256.Sum256(probe)) != ref.Probe.SHA256 {
		return nil, fmt.Errorf("modified reference probe %q", ref.Probe.Path)
	}
	dir, err := os.MkdirTemp("", "joss-jbc1-bootstrap-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	// Execute exactly the verified bytes, even if the original is replaced.
	frozen := filepath.Join(dir, "reference"+suffix)
	driver := filepath.Join(dir, "driver"+suffix)
	if err = os.WriteFile(frozen, binary, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	run := func(program string, args ...string) ([]byte, []byte, error) {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = dir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, nil, fmt.Errorf("bootstrap %s %v: %w\n%s%s", filepath.Base(program), args, err, stdout.Bytes(), stderr.Bytes())
		}
		return stdout.Bytes(), stderr.Bytes(), nil
	}
	version, _, err := run(frozen, "version")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(version)) != ref.Compiler {
		return nil, fmt.Errorf("unexpected reference version %q", version)
	}
	if err = os.WriteFile(filepath.Join(dir, "probe.joss"), probe, 0600); err != nil {
		return nil, err
	}
	got, diagnostics, err := run(frozen, "run", "probe.joss")
	if err != nil {
		return nil, err
	}
	want := ref.Probe.Expected
	if string(got) != want.Stdout || string(diagnostics) != want.Stderr || want.Exit != 0 {
		return nil, fmt.Errorf("reference probe mismatch: stdout %q stderr %q", got, diagnostics)
	}
	src, err := leaf.BackendDriverSource()
	if err != nil {
		return nil, err
	}
	src = append(append(src, '\n'), leaf.CanonicalSource(bootstrapEntry)...)
	if err = os.WriteFile(filepath.Join(dir, "driver.joss"), src, 0600); err != nil {
		return nil, err
	}
	if _, _, err = run(frozen, "build", "driver.joss", "-o", filepath.Base(driver)); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, "request.hex"), []byte(hex.EncodeToString(req)), 0600); err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "bootstrap: %s (%s, SHA256 %s), JNB1 %d bytes\n", ref.Compiler, host, hash, len(req))
	if _, _, err = run(driver); err != nil {
		return nil, err
	}
	response, err := os.ReadFile(filepath.Join(dir, "response.hex"))
	if err != nil {
		return nil, err
	}
	return hex.DecodeString(string(response))
}
