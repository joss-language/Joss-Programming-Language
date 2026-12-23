// Command nativeindependence builds the product from declared sources only.
// Run from the checkout root with go run ./tools/nativeindependence.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

func executable(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func run(suites bool) (err error) {
	fmt.Printf("phase 5.2 host %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	base, err := filepath.Abs("build")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(base, "phase52-")
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, removeTemporaryTree(dir))
	}()
	src := filepath.Join(dir, "src")
	cache := filepath.Join(dir, "cache")
	cli := filepath.Join(dir, executable("joss"))
	if err := copySources(src, suites); err != nil {
		return err
	}
	goCmd := goCommand(src, cache)
	if err := build(src, cli, goCmd); err != nil {
		return err
	}
	var suiteErr error
	if suites {
		// A fixture error must not suppress the other suites or CLI probes.
		fixtureErr := installFixturePlugins(filepath.Join(src, josSecurityDir))
		if fixtureErr != nil {
			fmt.Println("JosSecurity dependencies:", fixtureErr)
		}
		suiteErr = errors.Join(fixtureErr, runSuites(goCmd))
	}
	if err := isolateCLI(dir); err != nil {
		return errors.Join(suiteErr, err)
	}
	return errors.Join(suiteErr, probe(dir, cli))
}

// Windows can briefly retain a handle to a Go cache directory after go test
// exits. Retry only sharing violations and preserve any persistent error.
func removeTemporaryTree(dir string) error {
	err := os.RemoveAll(dir)
	for delay := 50 * time.Millisecond; runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(32)) && delay <= time.Second; delay *= 2 {
		time.Sleep(delay)
		err = os.RemoveAll(dir)
	}
	return err
}

func isolateCLI(dir string) error {
	for _, folder := range []string{"src", "cache"} {
		if err := removeTemporaryTree(filepath.Join(dir, folder)); err != nil {
			return err
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(files) != 1 || files[0].Name() != executable("joss") || !files[0].Type().IsRegular() {
		return fmt.Errorf("expected only CLI after removing sources, seeds and Go cache")
	}
	fmt.Println("verified CLI, removed source tree, seeds and build cache")
	return nil
}

func main() {
	suites := flag.Bool("suites", false, "also run phase 5.2 and native integration tests in the clean tree before removing sources")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*suites); err != nil {
		fmt.Fprintln(os.Stderr, "nativeindependence:", err)
		os.Exit(1)
	}
}
