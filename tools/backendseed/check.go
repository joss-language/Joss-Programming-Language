package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	nativeleaf "github.com/jossecurity/joss/std/compiler/native"
)

// The six static bindings contain no executable code. They select only the
// matching host image and are completely absent under -tags jossbootstrap.
func binding(host seedTarget) []byte {
	return []byte(fmt.Sprintf(`//go:build !jossbootstrap && %s && %s

package nativeleaf

import _ "embed"

//go:embed images/manifest.json
var hostManifest []byte

//go:embed images/%s_%s.jbc1.z
var hostImage []byte
`, host.OS, host.Arch, host.OS, host.Arch))
}

func checkBindings() error {
	old, err := filepath.Glob(compilerDir + "seed_backend_*_generated.go")
	if err != nil {
		return err
	}
	if len(old) != 0 {
		return fmt.Errorf("legacy bootstrap file present: %s", old[0])
	}
	for _, target := range seedTargets {
		raw, err := os.ReadFile(target.Binding)
		if err != nil {
			return err
		}
		if !bytes.Equal(nativeleaf.CanonicalSource(raw), binding(target)) {
			return fmt.Errorf("invalid host binding %s", target.Binding)
		}
	}
	return nil
}

func checkSeeds(srcSHA string) error {
	if err := checkBindings(); err != nil {
		return err
	}
	raw, err := os.ReadFile(manifestFile)
	if err != nil {
		return err
	}
	m, err := nativeleaf.ParseBackendManifest(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", manifestFile, err)
	}
	if m.SourceSHA != srcSHA {
		return fmt.Errorf("%s: stale Joss backend source digest", manifestFile)
	}
	for i, target := range seedTargets {
		data, err := os.ReadFile(target.OutFile)
		if err != nil {
			return err
		}
		if _, err := nativeleaf.DecodeBackendSeed(target.OS, target.Arch, srcSHA, m.Images[i].SHA256, data); err != nil {
			return fmt.Errorf("%s: %w", target.OutFile, err)
		}
	}
	files, err := os.ReadDir(imageDir)
	if err != nil {
		return err
	}
	if len(files) != len(seedTargets)+1 {
		return fmt.Errorf("unexpected files in %s", imageDir)
	}
	for _, file := range files {
		if !file.Type().IsRegular() {
			return fmt.Errorf("expected regular image file: %s", file.Name())
		}
	}
	return nil
}

// Publish the manifest last. An interrupted update cannot pass validation.
func publishImages(m nativeleaf.BackendManifest, images [][]byte, compare bool) error {
	raw, err := m.Marshal()
	if err != nil {
		return err
	}
	if _, err := nativeleaf.ParseBackendManifest(raw); err != nil {
		return err
	}
	if len(images) != len(seedTargets) {
		return fmt.Errorf("incomplete host image set")
	}
	for i, target := range seedTargets {
		if _, err := nativeleaf.DecodeBackendSeed(target.OS, target.Arch, m.SourceSHA, m.Images[i].SHA256, images[i]); err != nil {
			return fmt.Errorf("%s: %w", target.OutFile, err)
		}
	}
	if !compare {
		if err := os.MkdirAll(imageDir, 0755); err != nil {
			return err
		}
	}
	for i, target := range seedTargets {
		if err := publishFile(target.OutFile, images[i], compare); err != nil {
			return err
		}
	}
	if err := publishFile(manifestFile, raw, compare); err != nil {
		return err
	}
	return checkSeeds(m.SourceSHA)
}

func publishFile(name string, data []byte, compare bool) error {
	if compare {
		current, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, data) {
			return fmt.Errorf("reproduced bytes differ for %s", name)
		}
		return nil
	}
	out, err := os.CreateTemp(filepath.Dir(name), ".jbc1-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if _, err := out.Write(data); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Chmod(out.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(out.Name(), name)
}
