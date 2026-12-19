package analyzer

import (
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestComplexityWarningsAreSpecificAndSuppressible(t *testing.T) {
	env := NewEnvironment()
	env.Builtins["in_array"] = Callable{Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.Bool}}
	source := `public func inspect(bool $first, bool $second, array<int> $items): int {
    guard ($first) : {
        guard ($second) : { return -1; }
        return 0;
    }
    var $result = $first ? ($second ? 2 : 1) : 0;
    var $before = in_array(0, $items);
    foreach ($items as $item) {
        (in_array($item, $items)) ? { $result += 1; };
        (in_array($item, [1, 2])) ? { $result += 1; };
        var $predicate = func(): bool { return in_array(0, $items); };
        ($predicate()) ? { $result += 1; };
    }
    return $before ? $result : 0;
}`
	items := analyzeSource(t, source, env)
	if cognitive, search := countCode(items, diagnostics.CodeNestedDecision), countCode(items, diagnostics.CodeRepeatedSearch); cognitive != 2 || search != 1 {
		t.Fatalf("diagnostics = %#v, want two decision warnings and one search warning", items)
	}
	for _, item := range items {
		if item.Severity == diagnostics.SeverityError {
			t.Fatalf("unexpected error: %+v", item)
		}
		if item.Code == diagnostics.CodeRepeatedSearch && (item.File != "test.joss" || item.Range.Start.Line != 9 || item.Range.Start.Column <= 0 || item.Explanation == "" || item.Suggestion == "") {
			t.Errorf("incomplete search warning: %+v", item)
		}
	}
	env.SuppressedComplexityWarnings = []string{diagnostics.CodeNestedDecision}
	items = analyzeSource(t, source, env)
	if hasCode(items, diagnostics.CodeNestedDecision) || !hasCode(items, diagnostics.CodeRepeatedSearch) {
		t.Fatalf("suppression changed unrelated diagnostics: %#v", items)
	}
}

func TestRepeatedSubstringWarning(t *testing.T) {
	env := NewEnvironment()
	env.Builtins["substr"] = Callable{Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.String}}
	source := `public func walk(string $text, int $i): void {
    echo substr($text,$i,1)
    while ($i < 3) {
        echo substr($text,$i,1)
        echo substr($text,0,1)
        echo substr("abc",$i,1)
        string $local = "abc"
        echo substr($local,$i,1)
        var $callback = func(): string { return substr($text,$i,1) }
        echo $callback()
        $i++
    }
}`
	items := analyzeSource(t, source, env)
	for _, item := range items {
		if item.Severity == diagnostics.SeverityError {
			t.Fatal(item)
		}
		if item.Code == diagnostics.CodeRepeatedSubstring && (item.Range.Start.Line != 4 || item.Severity != diagnostics.SeverityWarning || item.Explanation == "" || item.Suggestion == "") {
			t.Fatal(item)
		}
	}
	if countCode(items, diagnostics.CodeRepeatedSubstring) != 1 {
		t.Fatalf("warnings: %v", items)
	}
	env.SuppressedComplexityWarnings = []string{diagnostics.CodeRepeatedSubstring}
	if hasCode(analyzeSource(t, source, env), diagnostics.CodeRepeatedSubstring) {
		t.Fatal("suppression ignored")
	}
}

func TestRepeatedSubstringFields(t *testing.T) {
	env := NewEnvironment()
	env.Builtins["substr"] = Callable{Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.String}}
	items := analyzeSource(t, `public class Scanner {
 private string $source="abc"
 private int $cursor=0
 public func walk(): void {
 while ($this->cursor < 3) {
 echo substr($this->source,$this->cursor,1)
 $this->cursor=$this->cursor+1
 }
 }
 }`, env)
	if countCode(items, diagnostics.CodeRepeatedSubstring) != 1 {
		t.Fatalf("diagnostics %v", items)
	}
	for _, d := range items {
		if d.Severity == diagnostics.SeverityError {
			t.Fatal(d)
		}
	}
}

func TestCPUWatchBusyLoop(t *testing.T) {
	env := NewEnvironment()
	source := `public func probe(bool $waiting): void {
 while ($waiting) { continue; }
 while (false) {}
 while (true) { break; }
 while ($waiting) { $waiting = false; }
 while (true) {}
}`
	items := analyzeSource(t, source, env)
	if countCode(items, diagnostics.CodeBusyLoop) != 2 {
		t.Fatalf("unexpected warnings: %#v", items)
	}
	for _, d := range items {
		if d.Code == diagnostics.CodeBusyLoop && (d.Severity != diagnostics.SeverityWarning || d.Explanation == "" || d.Suggestion == "" || d.Range.Start.Column <= 0) {
			t.Fatal(d)
		}
	}
	env.SuppressedComplexityWarnings = []string{diagnostics.CodeBusyLoop}
	if hasCode(analyzeSource(t, source, env), diagnostics.CodeBusyLoop) {
		t.Fatal("busy loop suppression ignored")
	}
}
