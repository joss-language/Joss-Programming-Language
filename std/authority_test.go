package std

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"strconv"
	"strings"
	"testing"
)

func TestSQLiteProviderIsUniquePerTarget(t *testing.T) {
	for _, os := range []string{"linux", "windows", "darwin", "android"} {
		want := "<std/sys/sqlite.linux.joss>"
		if os == "windows" || os == "darwin" {
			want = "<std/sys/sqlite.darwin+windows.joss>"
		}
		for _, arch := range []string{"amd64", "arm64"} {
			if os == "android" && arch == "amd64" {
				continue
			}
			var found []string
			for _, u := range GetStdlibUnitsForTarget(os, arch) {
				if strings.HasPrefix(u.Path, "<std/sys/sqlite.") {
					found = append(found, u.Path)
				}
			}
			if len(found) != 1 || found[0] != want {
				t.Errorf("%s/%s loaded %v, expected exactly %s", os, arch, found, want)
			}
		}
	}
}

func TestStdAuthorityAllowlistMatchesEmbeddedFS(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "authority.go", nil, 0)
	if err != nil {
		t.Fatalf("parse std/authority.go: %v", err)
	}
	allowlisted := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		path, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		allowlisted[path] = true
		f, openErr := stdlibFS.Open(path)
		if openErr != nil {
			t.Errorf("needsRawMemory allowlist entry %q does not exist in embedded stdlibFS: %v", path, openErr)
		} else {
			_ = f.Close()
		}
		if !needsRawMemory(path) {
			t.Errorf("needsRawMemory(%q) returned false for parsed allowlist entry", path)
		}
		return true
	})
	if len(allowlisted) == 0 {
		t.Fatal("failed to parse any allowlisted modules from std/authority.go")
	}

	units := GetStdlibUnits()
	if len(units) == 0 {
		t.Fatal("GetStdlibUnits returned empty slice")
	}
	unitByPath := make(map[string]bool)
	for _, u := range units {
		unitByPath[u.Path] = u.Authority.AllowsRaw(u.Path, u.Program)
	}

	err = fs.WalkDir(stdlibFS, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d == nil || d.IsDir() || !strings.HasSuffix(path, ".joss") {
			return nil
		}
		vpath := "<std/" + path + ">"
		if allowed, present := unitByPath[vpath]; present {
			if allowed != needsRawMemory(path) {
				t.Errorf("unit %s AllowsRaw=%v disagrees with needsRawMemory=%v", vpath, allowed, needsRawMemory(path))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk stdlibFS: %v", err)
	}

	if needsRawMemory("app/user.joss") || needsRawMemory("http/controller.joss") {
		t.Fatal("non-allowlisted paths unexpectedly granted raw memory")
	}
}

func TestEmbeddedUnitOrderAndOwnership(t *testing.T) {
	units := GetStdlibUnits()
	index := 0
	err := fs.WalkDir(stdlibFS, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".joss") {
			return nil
		}
		if index >= len(stdlibUnits) {
			t.Fatalf("missing embedded unit %s", path)
		}
		unit := stdlibUnits[index]
		if unit.Path != "<std/"+path+">" || !unit.Authority.Matches(unit.Path, unit.Program) {
			t.Fatalf("unit %d: expected %s, got %s or invalid authority", index, path, unit.Path)
		}
		index++
		return nil
	})
	if err != nil || index != len(stdlibUnits) || len(units) == 0 {
		t.Fatalf("loaded %d of %d units: %v", len(stdlibUnits), index, err)
	}
}
