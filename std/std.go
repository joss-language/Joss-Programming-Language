package std

import (
	"crypto/sha256"
	"embed"
	"io/fs"
	"path/filepath"
	"runtime"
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
// Platform modules in std/sys and std/net may end in .os.joss or .os-arch.joss.
// A .posix.joss module is shared by Linux, Android and Darwin.
func GetStdlibUnitsForTarget(osName, arch string) []semanticanalyzer.SourceUnit {
	stdlibUnitsOnce.Do(func() {
		units := make([]semanticanalyzer.SourceUnit, 0)
		_ = fs.WalkDir(stdlibFS, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".joss") {
				return nil
			}
			content, readErr := stdlibFS.ReadFile(path)
			if readErr != nil {
				return nil
			}
			normalizedPath := filepath.ToSlash(path)
			virtualPath := "<std/" + normalizedPath + ">"

			l := parser.NewLexer(string(content))
			p := parser.NewParser(l)
			prog := p.ParseProgram()
			if prog != nil {
				units = append(units, semanticanalyzer.SourceUnit{
					Path:       virtualPath,
					SourceHash: sha256.Sum256(content),
					Authority:  sourceauth.Embedded(virtualPath, prog, needsRawMemory(normalizedPath)),
					Program:    prog,
				})
			}
			return nil
		})
		stdlibUnits = units
	})
	result := make([]semanticanalyzer.SourceUnit, 0, len(stdlibUnits))
	for _, unit := range stdlibUnits {
		systemModule := strings.HasPrefix(unit.Path, "<std/sys/")
		if systemModule || strings.HasPrefix(unit.Path, "<std/net/") {
			targetOS := osName
			if systemModule && osName == "android" {
				targetOS = "linux"
			}
			base := strings.TrimSuffix(unit.Path, ".joss>")
			suffix := strings.TrimPrefix(filepath.Ext(base), ".")
			posix := suffix == "posix" && (targetOS == "linux" || targetOS == "android" || targetOS == "darwin")
			if !posix && suffix != "" && suffix != targetOS && suffix != targetOS+"-"+arch {
				continue
			}
		}
		result = append(result, unit)
	}
	return result
}
