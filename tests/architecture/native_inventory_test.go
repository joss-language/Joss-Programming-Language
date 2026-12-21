package architecture_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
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

func TestArchitecture_Phase3NoRetiredRuntimeHelpers(t *testing.T) {
	cmd := exec.Command("go", "run", "./tools/nativeinventory", "--matrix", "--check")
	cmd.Dir = "../.."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native migration matrix check: %v\n%s", err, out)
	}

	paths, err := filepath.Glob("../../pkg/backend/native/*.go")
	if err != nil || len(paths) == 0 {
		t.Fatalf("native backend glob: %v", err)
	}
	forbidden := []string{
		"joss_bcrypt_verify_raw",
		"emitNativeTimezoneData",
		"__joss_future_join",
		"__joss_future_wait_handle",
		"emitFutureJoinLock",
		`defineLabel("joss_bytes_new")`,
		`defineLabel("fn_Mutex_new")`,
		`defineLabel("__joss_grandb_get_tables")`,
		`defineLabel("fn___joss_db_get_table")`,
		`defineLabel("fn___joss_db_set_table")`,
		".rss_skip_f1",
		".arm_rss_skip_f1",
		"emitGCPauseCounters",
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		for _, symbol := range forbidden {
			if strings.Contains(src, symbol) {
				t.Errorf("%s: retired Phase 3 helper/symbol %q must stay migrated to pure Joss", path, symbol)
			}
		}
	}
}

func TestArchitecture_Phase35NoServicePolicyInNativeEmitters(t *testing.T) {
	paths, err := filepath.Glob("../../pkg/backend/native/*.go")
	if err != nil || len(paths) == 0 {
		t.Fatalf("native backend glob: %v", err)
	}
	forbiddenPolicy := []string{
		"HTTP/1.1",
		"Sec-WebSocket-Accept",
		"Sec-WebSocket-Key",
		"Content-Length:",
		"Transfer-Encoding:",
		"404 Not Found",
		"200 OK",
		"SELECT ",
		"INSERT INTO",
		"CREATE TABLE",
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
				return true
			}
			for _, bad := range forbiddenPolicy {
				if strings.Contains(value, bad) {
					t.Errorf("%s: service/protocol policy literal %q must live in pure Joss std/, not native emitters", fs.Position(lit.Pos()), bad)
				}
			}
			return true
		})
	}

	matrixRaw, err := os.ReadFile("../../migration/MIGRATION_MATRIX.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, fam := range []string{"`database`", "`websocket`"} {
		found := false
		for _, line := range strings.Split(string(matrixRaw), "\n") {
			if !strings.HasPrefix(line, "| "+fam+" |") {
				continue
			}
			found = true
			cols := strings.Split(line, "|")
			// Columns: "", Family, Category, Phase, Destination, Total, Migrated, Retired, Partial, Pending, x86-64, AArch64, Shared/Other, Go Selection, Manual Emission, Contract, ""
			if len(cols) < 16 {
				t.Fatalf("unexpected MIGRATION_MATRIX row for %s: %s", fam, line)
			}
			goSel := strings.TrimSpace(cols[13])
			manual := strings.TrimSpace(cols[14])
			if goSel != "0" || manual != "0" {
				t.Errorf("family %s must have 0 Go Selection and 0 Manual Emission in MIGRATION_MATRIX.md (got go_selection=%s manual=%s)", fam, goSel, manual)
			}
		}
		if !found {
			t.Errorf("missing family row %s in MIGRATION_MATRIX.md", fam)
		}
	}
}
