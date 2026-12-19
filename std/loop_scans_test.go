package std

import (
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

// Scan all embedded sources, including target-specific implementations. This
// detects potential full-string rescans, not measured execution time.
func loopScans(root any, key string, counts map[string]int) int {
	methods := 0
	var visit func(reflect.Value, string, bool)
	visit = func(v reflect.Value, owner string, loop bool) {
		if !v.IsValid() || !v.CanInterface() {
			return
		}
		switch v.Kind() {
		case reflect.Interface:
			visit(v.Elem(), owner, loop)
		case reflect.Pointer:
			if v.IsNil() {
				return
			}
			switch n := v.Interface().(type) {
			case *parser.ClassStatement:
				owner += "." + n.Name.Value
			case *parser.MethodStatement:
				if n.Body == nil {
					return
				}
				methods++
				owner += "." + n.Name.Value
				loop = false
			case *parser.WhileStatement, *parser.ForeachStatement, *parser.DoWhileStatement:
				loop = true
			case *parser.CallExpression:
				if !loop || len(n.Arguments) == 0 {
					break
				}
				fn, ok := n.Function.(*parser.Identifier)
				if !ok {
					break
				}
				switch fn.Value {
				case "__joss_string_byte_at", "__joss_view_byte", "__joss_view_size", "__joss_string_size", "strlen", "substr":
					if _, constant := n.Arguments[0].(*parser.StringLiteral); !constant {
						counts[owner+" "+fn.Value]++
					}
				}
			}
			visit(v.Elem(), owner, loop)
		case reflect.Struct:
			if v.Type() == reflect.TypeOf(parser.Token{}) {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				visit(v.Field(i), owner, loop)
			}
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				visit(v.Index(i), owner, loop)
			}
		case reflect.Map:
			it := v.MapRange()
			for it.Next() {
				visit(it.Key(), owner, loop)
				visit(it.Value(), owner, loop)
			}
		}
	}
	visit(reflect.ValueOf(root), key, false)
	return methods
}

var updateLoopScans = flag.Bool("update-loop-scans", false, "write the reviewed standard library loop scan inventory")

func TestStdLoopScans(t *testing.T) {
	GetStdlibUnits()
	counts := map[string]int{}
	methods := 0
	for _, u := range stdlibUnits {
		methods += loopScans(u.Program, u.Path, counts)
	}
	t.Logf("%d methods/functions in %d modules", methods, len(stdlibUnits))
	var rows []string
	for k, n := range counts {
		rows = append(rows, fmt.Sprintf("%s %d", k, n))
	}
	slices.Sort(rows)
	const path = "testdata/loop_scans.txt"
	got := strings.Join(rows, "\n") + "\n"
	if *updateLoopScans {
		if err := os.WriteFile(path, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("Review repeated scans inside loops against %s. Prefer a bounded byte view for byte offsets. Current calls:\n%s", path, got)
	}
}

func TestLoopScanDetection(t *testing.T) {
	p := parser.NewParser(parser.NewLexer(`public func scan(string $text): void {
 int $i = 0
 int $n = strlen($text)
 while ($i < $n) {
 echo __joss_string_byte_at($text, $i)
 $i++
 }
 }`))
	counts := map[string]int{}
	if loopScans(p.ParseProgram(), "test", counts) != 1 || len(p.Diagnostics()) != 0 || len(counts) != 1 || counts["test.scan __joss_string_byte_at"] != 1 {
		t.Fatalf("unexpected calls: %v", counts)
	}
}
