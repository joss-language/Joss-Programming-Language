package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var bootstrapTools = []string{
	"migration/native-reference.json",
	"tools/nativeinventory/testdata/probe.joss",
	"tools/backendseed/main.go", "tools/backendseed/check.go", "tools/backendseed/bootstrap.go",
	"tools/backendseed/testdata/bootstrap.joss", compilerDir + "image_unavailable.go",
}

func bootstrapHosts() []string {
	var hosts []string
	for _, platform := range []string{"linux", "windows", "darwin"} {
		for _, cpu := range []string{"amd64", "arm64"} {
			hosts = append(hosts, platform+"_"+cpu)
		}
	}
	return hosts
}

func bootstrapSource(name string) bool {
	if strings.HasPrefix(name, compilerDir+"images/") || strings.HasPrefix(name, "cmd/") {
		return false
	}
	if slices.Contains(bootstrapTools, name) {
		return true
	}
	for _, host := range bootstrapHosts() {
		if name == compilerDir+"image_"+host+".go" {
			return true
		}
	}
	return sourceFile(name)
}

// Build the generator and all six images in a fresh tree with no image
// directory. The checked-in artifacts are opened only for the final comparison.
// The product build uses a separate clean tree and a new Go cache.
func reproduceBootstrap(base, reference string) error {
	compiler, err := filepath.Abs(reference)
	if err != nil {
		return err
	}
	tree := filepath.Join(base, "bootstrap")
	if err := os.Mkdir(tree, 0700); err != nil {
		return err
	}
	src := filepath.Join(tree, "src")
	if err := copyInputs(src, false, true); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(src, compilerDir, "images")); !os.IsNotExist(err) {
		return fmt.Errorf("unexpected bootstrap image directory: %v", err)
	}
	goCmd := goCommand(src, filepath.Join(tree, "cache"))
	cmd := goCmd("run", "-tags", "jossbootstrap", "./tools/backendseed", "--generate", "--compiler", compiler)
	cmd.Stdout = os.Stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("bootstrap without packaged images: %w", err)
	}
	expected := []string{manifest}
	for _, host := range bootstrapHosts() {
		expected = append(expected, compilerDir+"images/"+host+".jbc1.z")
	}
	for _, name := range expected {
		actual, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return err
		}
		published, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, published) {
			return fmt.Errorf("bootstrap bytes differ for %s", name)
		}
	}
	fmt.Println("all six compiler images and their manifest reproduced byte for byte")
	return removeTemporaryTree(tree)
}
