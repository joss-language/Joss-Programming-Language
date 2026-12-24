package std

import (
	"crypto/sha256"
	"embed"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/jossecurity/joss/internal/sourceauth"
	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
)

//go:embed database/*.joss storage/*.joss math/*.joss strings/*.joss http/*.joss websocket/*.joss auth/*.joss date/*.joss json/*.joss system/*.joss collections/*.joss markdown/*.joss gui/*.joss mem/*.joss sys/*.joss net/*.joss compiler/*.joss compiler/native/*.joss compiler/native/isa/*.joss compiler/native/abi/*.joss compiler/native/formats/*.joss compiler/native/host/*.joss cli/*.joss
var stdlibFS embed.FS

var (
	stdlibUnitsOnce sync.Once
	stdlibUnits     []semanticanalyzer.SourceUnit
)

// GetStdlibUnits returns the standard library for the compiler host.
func GetStdlibUnits() []semanticanalyzer.SourceUnit {
	return GetStdlibUnitsForTarget(runtime.GOOS, runtime.GOARCH)
}

// GetStdlibUnitsForTarget selects platform modules before semantic analysis.
// Modules in std/sys, std/net and std/auth may end in .os.joss or .os-arch.joss.
// A .posix.joss module is shared by Linux, Android and Darwin.
// A + list such as .darwin+windows.joss shares one declaration across those hosts.
func GetStdlibUnitsForTarget(osName, arch string) []semanticanalyzer.SourceUnit {
	stdlibUnitsOnce.Do(func() {
		// Keep the embedded filesystem's traversal order. Declaration and
		// diagnostic order must not depend on which parser finishes first.
		var paths []string
		err := fs.WalkDir(stdlibFS, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(path, ".joss") {
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil {
			panic(err)
		}
		units := make([]semanticanalyzer.SourceUnit, len(paths))
		jobs := make(chan int, len(paths))
		for i := range paths {
			jobs <- i
		}
		close(jobs)
		var loaders sync.WaitGroup
		for range min(runtime.GOMAXPROCS(0), len(paths)) {
			loaders.Go(func() {
				for i := range jobs {
					units[i] = parseEmbeddedUnit(paths[i])
				}
			})
		}
		loaders.Wait()
		stdlibUnits = units
	})
	result := make([]semanticanalyzer.SourceUnit, 0, len(stdlibUnits))
	for _, unit := range stdlibUnits {
		systemModule := strings.HasPrefix(unit.Path, "<std/sys/")
		if systemModule || strings.HasPrefix(unit.Path, "<std/net/") || strings.HasPrefix(unit.Path, "<std/auth/") {
			targetOS := osName
			if systemModule && osName == "android" {
				targetOS = "linux"
			}
			base := strings.TrimSuffix(unit.Path, ".joss>")
			suffix := strings.TrimPrefix(filepath.Ext(base), ".")
			posix := suffix == "posix" && (targetOS == "linux" || targetOS == "android" || targetOS == "darwin")
			if !posix && suffix != "" && suffix != targetOS+"-"+arch && !slices.Contains(strings.Split(suffix, "+"), targetOS) {
				continue
			}
		}
		result = append(result, unit)
	}
	return result
}

func parseEmbeddedUnit(path string) semanticanalyzer.SourceUnit {
	content, err := stdlibFS.ReadFile(path)
	if err != nil {
		panic(err)
	}
	normalizedPath := filepath.ToSlash(path)
	virtualPath := "<std/" + normalizedPath + ">"
	prog := parser.NewParser(parser.NewLexer(string(content))).ParseProgram()
	if prog == nil {
		panic("missing embedded program: " + virtualPath)
	}
	return semanticanalyzer.SourceUnit{
		Path:       virtualPath,
		SourceHash: sha256.Sum256(content),
		Authority:  sourceauth.Embedded(virtualPath, prog, needsRawMemory(normalizedPath)),
		Program:    prog,
	}
}
