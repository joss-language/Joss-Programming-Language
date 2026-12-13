package analyzer

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
)

func TestUnusedDeclarationsFollowLiveBodiesOnly(t *testing.T) {
	units := []SourceUnit{
		parseReachUnit("main.joss", `public func obsolete(): int { return orphan() }
public class Old { private func hidden(): void {} }
public class Main {
    private func extra(): void {}
    Init main() { print(active()) }
}`),
		parseReachUnit("app/lib.joss", `public func orphan(): int { return obsolete() }
public func active(): int { return leaf() }
public func leaf(): int { return 42 }`),
	}
	prep := PrepareProgram(units, NewEnvironment())
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	opts := ReachabilityOptions{Entrypoint: "main.joss"}
	warnings := UnusedDeclarations(prep, opts)
	want := []struct {
		file, name   string
		line, column int
	}{
		{"main.joss", "obsolete", 1, 13}, {"main.joss", "Old", 2, 14}, {"main.joss", "Main::extra", 4, 18}, {"app/lib.joss", "orphan", 1, 13},
	}
	if len(warnings) != len(want) {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	for i, w := range warnings {
		expected := want[i]
		if w.Code != diagnostics.CodeUnusedDeclaration || w.Severity != diagnostics.SeverityWarning || w.File != expected.file || w.Range.Start.Line != expected.line || w.Range.Start.Column != expected.column || w.Range.End.Column <= w.Range.Start.Column || !strings.Contains(w.Message, expected.name) || w.Explanation == "" || w.Suggestion == "" {
			t.Errorf("diagnostic %d: %+v", i, w)
		}
	}
	if !BuildReachabilityGraph(prep, opts).IsClassReachable("Old") {
		t.Fatal("diagnostic graph changed compiler retention")
	}
}

func TestUnusedDeclarationsRespectRootsAndSourceBoundaries(t *testing.T) {
	units := []SourceUnit{
		parseReachUnit("main.joss", `public class Router { public static func get(string $path, string $handler): void {} }
public class Parent {}
public class Child extends Parent {}
public func keepMe(): int { return 1 }
public func callback(): void {}
public func value(): int { return 7 }
public func consume(Child|null $item): void { print($item) }
consume(null)
print("callback")`),
		parseReachUnit("routes.joss", `Router::get("/", "Page@show")`),
		parseReachUnit("app/Page.joss", `public class Page { public func show(): int { return value() } }`),
		parseReachUnit("app/dynamic.joss", `public class DynamicPage { private func hook(): void { fromHook() } }
public func fromHook(): void {}`),
		parseReachUnit("app/tests/check.joss", `public class TestOnly {}`),
		parseReachUnit("app/unit_test.joss", `public class UnitOnly {}`),
		parseReachUnit("<std/unused.joss>", `public class Standard {}`),
		parseReachUnit("<plugin:example>", `public class PluginOnly {}`),
		parseReachUnit("stdlib/helpers.joss", `public func library(): void {}`),
		parseReachUnit("app/database/migrations/one.joss", `public class MigrationOne {}`),
	}
	prep := PrepareProgram(units, NewEnvironment())
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	opts := ReachabilityOptions{Entrypoint: "main.joss", KeepClasses: []string{"DynamicPage"}, KeepSymbols: []string{"keepMe"}}
	if got := UnusedDeclarations(prep, opts); len(got) != 0 {
		t.Fatal(got)
	}
}
