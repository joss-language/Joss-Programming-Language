package architecture_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The architecture job runs this test uncached on each host. The generator
// intentionally scans source files for all targets even when building for one.
func TestArchitecture_NativeInventoryMatchesSources(t *testing.T) {
	cmd := exec.Command("go", "run", "./tools/nativeinventory", "--check")
	cmd.Dir = "../.."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native emission inventory: %v\n%s", err, out)
	}
}

// Every target, including files excluded from this host's build, must consume
// the whole Joss plan. Reassembling its individual forms bypasses validation.
func TestArchitecture_ConstantAndAddressPlans(t *testing.T) {
	paths, err := filepath.Glob("../../pkg/backend/native/*.go")
	if err != nil || len(paths) == 0 {
		t.Fatalf("native backend: %v", err)
	}
	fs := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fs, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			switch value {
			case "arm64.b", "arm64.bl", "arm64.bcond", "arm64.Cbz", "CallImport", "AddressRelative", "LoadRelative", "StoreRelative", "rel32", "amd64.rel32", "arm64.MovZ", "arm64.MovK", "arm64.Adrp", "amd64.MoveWide", "amd64.Word64", "MoveWide", "Word64":
				t.Errorf("%s: use the Joss plan instead of %q", fs.Position(lit.Pos()), value)
			}
			return true
		})
	}
}
