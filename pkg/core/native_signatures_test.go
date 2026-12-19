package core

import (
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestCoreCallableReturnSignaturesAreExplicit(t *testing.T) {
	environment := buildAnalysisEnvironment()
	for name := range builtinNamesMap {
		if environment.Builtins[name].ReturnType.Kind == typesystem.Unknown {
			t.Fatalf("builtin %s has unknown return type", name)
		}
	}
	runtime := NewRuntime()
	defer runtime.Free()
	for className, classNode := range runtime.Classes {
		if !IsNativeClass(className) || classNode == nil || classNode.Body == nil {
			continue
		}
		for methodName, callable := range environment.Classes[className].Methods {
			if callable.ReturnType.Kind == typesystem.Unknown {
				t.Fatalf("native %s::%s has unknown return type", className, methodName)
			}
		}
	}
}

func TestStrposBuiltinReturnTypeIncludesFalseFailureValue(t *testing.T) {
	callable, exists := buildAnalysisEnvironment().Builtins["strpos"]
	if !exists {
		t.Fatal("strpos is missing from the canonical builtin environment")
	}
	if got, want := callable.ReturnType.String(), "int|bool"; got != want {
		t.Fatalf("strpos return type = %q, want %q (false is the not-found value)", got, want)
	}
	members := callable.ReturnType.Members()
	if len(members) != 2 || members[0].Kind != typesystem.Int || members[1].Kind != typesystem.Bool {
		t.Fatalf("strpos return alternatives = %#v, want int and bool", members)
	}
}

func TestBuiltinCatalogHasUniqueDefinitionsAndReachableHandlers(t *testing.T) {
	seen := make(map[string]bool, len(builtinDefinitions))
	runtime := NewRuntime()
	defer runtime.Free()

	for _, definition := range builtinDefinitions {
		if seen[definition.name] {
			t.Fatalf("builtin %s has more than one canonical definition", definition.name)
		}
		seen[definition.name] = true
		if definition.returnType.Kind == typesystem.Unknown || definition.returnType.Kind == "" {
			t.Fatalf("builtin %s has no declared return type", definition.name)
		}

		t.Run(definition.name, func(t *testing.T) {
			var args []interface{}
			switch definition.name {
			case "cancel":
				args = []interface{}{&Future{}}
			case "__joss_string_size":
				args = []interface{}{"ñ"}
			case "__joss_view_load":
				args = []interface{}{"ñ", int64(1)}
			case "__joss_view_copy":
				args = []interface{}{"ñ", int64(0), int64(2)}
			}
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("catalogued builtin panicked during reachability check: %v", recovered)
				}
			}()
			if _, handled := runtime.callBuiltin(definition.name, args); !handled {
				t.Fatal("catalogued builtin has no reachable runtime handler")
			}
		})
	}

	if len(GetBuiltinFunctionNames()) != len(seen) {
		t.Fatalf("public builtin projection has %d names, canonical catalog has %d", len(GetBuiltinFunctionNames()), len(seen))
	}
}

func TestNativeMethodDefinitionsProjectToRuntimeAndAnalyzer(t *testing.T) {
	definitions := GetNativeMethodDefinitions()
	environment := buildAnalysisEnvironment()
	runtime := NewRuntime()
	defer runtime.Free()

	for _, className := range []string{"Stack", "Queue", "Math", "JSON", "Markdown", "UUID", "Lang", "Console", "System", "Zip"} {
		classDefinitions := definitions[className]
		if len(classDefinitions) == 0 {
			t.Fatalf("migrated native class %s has no semantic definitions", className)
		}
		seen := make(map[string]bool, len(classDefinitions))
		for _, definition := range classDefinitions {
			if seen[definition.Name] {
				t.Fatalf("duplicate native definition %s::%s", className, definition.Name)
			}
			seen[definition.Name] = true
			callable, exists := environment.Classes[className].Methods[definition.Name]
			if !exists {
				t.Fatalf("analyzer projection is missing %s::%s", className, definition.Name)
			}
			if callable.ReturnType.String() != definition.ReturnType.String() {
				t.Fatalf("%s::%s return = %s, want %s", className, definition.Name, callable.ReturnType, definition.ReturnType)
			}
			if !definition.ArityKnown && !callable.Variadic {
				t.Fatalf("unknown arity for %s::%s was published as exact", className, definition.Name)
			}
			if definition.ContractStatus == "" {
				t.Fatalf("%s::%s has no metadata completeness classification", className, definition.Name)
			}
			if definition.ArityKnown && definition.ContractStatus != NativeContractComplete {
				t.Fatalf("%s::%s has known arity but incomplete contract status", className, definition.Name)
			}
		}
		if runtime.NativeHandlers[className] == nil {
			t.Fatalf("migrated native class %s has no runtime implementation", className)
		}
	}
}

func TestNativeEffectsProjectIntoPreparedProgramFacts(t *testing.T) {
	p := parser.NewParser(parser.NewLexer(`Markdown::readFile("README.md")`))
	report := AnalyzeProgram(p.ParseProgram())
	if report.HasErrors() {
		t.Fatalf("unexpected analysis errors: %#v", report.Diagnostics)
	}
	effects := report.Prepared.Facts.Effects["Markdown::readFile"]
	want := []string{"fs", "io", "blocking"}
	if len(effects) != len(want) {
		t.Fatalf("effects = %#v, want %#v", effects, want)
	}
	for index := range want {
		if effects[index] != want[index] {
			t.Fatalf("effects = %#v, want %#v", effects, want)
		}
	}
}

func TestMigratedNativeSignaturesPublishReliableOptionalArity(t *testing.T) {
	definitions := GetNativeMethodDefinitions()
	checks := []struct {
		className string
		method    string
		minimum   int
		maximum   int
		returned  string
	}{
		{className: "Math", method: "random", minimum: 2, maximum: 2, returned: "int"},
		{className: "Lang", method: "get", minimum: 1, maximum: 2, returned: "mixed"},
		{className: "Console", method: "log", minimum: 0, maximum: 1, returned: "void"},
		{className: "System", method: "log", minimum: 0, maximum: 1, returned: "void"},
		{className: "System", method: "now", minimum: 0, maximum: 1, returned: "string"},
	}
	for _, check := range checks {
		var found NativeMethodDefinition
		foundDefinition := false
		for _, definition := range definitions[check.className] {
			if definition.Name == check.method {
				found = definition
				foundDefinition = true
				break
			}
		}
		if !foundDefinition {
			t.Fatalf("missing %s::%s", check.className, check.method)
		}
		minimum := 0
		for _, parameter := range found.Parameters {
			if !parameter.HasDefault {
				minimum++
			}
		}
		if !found.ArityKnown || minimum != check.minimum || len(found.Parameters) != check.maximum || found.ReturnType.String() != check.returned {
			t.Fatalf("%s::%s signature = known:%v %d..%d -> %s, want %d..%d -> %s", check.className, check.method, found.ArityKnown, minimum, len(found.Parameters), found.ReturnType, check.minimum, check.maximum, check.returned)
		}
	}
}

func TestMigratedNativeSignaturesDriveCallDiagnostics(t *testing.T) {
	mathRandom := buildAnalysisEnvironment().Classes["Math"].Methods["random"]
	if mathRandom.Variadic || len(mathRandom.Parameters) != 2 {
		t.Fatalf("Math::random analyzer projection = %#v", mathRandom)
	}
	parse := func(source string) *AnalysisReport {
		p := parser.NewParser(parser.NewLexer(source))
		program := p.ParseProgram()
		if errors := p.Errors(); len(errors) != 0 {
			t.Fatalf("parse errors: %v", errors)
		}
		return AnalyzeProgram(program)
	}

	valid := parse(`Math::random(1, 2)
Lang::get("welcome")
Lang::get("welcome", {})
Console::log()
System::now()
System::now(2)`)
	if valid.HasErrors() {
		t.Fatalf("valid native calls produced diagnostics: %#v", valid.Diagnostics)
	}

	invalid := parse(`Math::random(1)
Lang::get()
Console::clear("unexpected")`)
	if got := invalid.Count(diagnostics.SeverityError); got != 3 {
		t.Fatalf("native arity error count = %d, want 3; diagnostics: %#v", got, invalid.Diagnostics)
	}
}

func TestRetiredStringAPIsFailAnalysis(t *testing.T) {
	for _, source := range []string{
		`Str::trim(" x ")`,
		`StringUtils::repeat("x", 2)`,
		`" x "->trim()`,
		`"text"->length()`,
		`contains("abc", "a")`,
		`join(",", ["a", "b"])`,
		`len("text")`,
		`count("text")`,
	} {
		p := parser.NewParser(parser.NewLexer(source))
		report := AnalyzeProgram(p.ParseProgram())
		if !report.HasErrors() {
			t.Errorf("retired string API unexpectedly analyzed: %s", source)
		}
	}
	for _, source := range []string{`strlen("🙂")`, `str_contains("abc", "a")`, `implode(",", ["a", "b"])`, `str_repeat("x", 3)`, `ucfirst("éclair")`, `lcfirst("Éclair")`, `len([1])`, `count({"a": 1})`, `str_random(8)`, `json({"ok": true})->withCookie("session", "value")`} {
		p := parser.NewParser(parser.NewLexer(source))
		report := AnalyzeProgram(p.ParseProgram())
		if report.HasErrors() {
			t.Errorf("canonical string API failed analysis: %s: %#v", source, report.Diagnostics)
		}
	}
}

func TestStringAPIsRejectWrongArgumentTypes(t *testing.T) {
	for _, source := range []string{`explode(",", 7)`, `implode(",", 7)`, `str_replace("x", "y", 7)`} {
		p := parser.NewParser(parser.NewLexer(source))
		report := AnalyzeProgram(p.ParseProgram())
		if !report.HasErrors() {
			t.Errorf("string API accepted an argument with the wrong type: %s", source)
		}
	}
}

func TestBoolvalBuiltinSignature(t *testing.T) {
	if got := buildAnalysisEnvironment().Builtins["boolval"].ReturnType.Kind; got != typesystem.Bool {
		t.Fatalf("boolval returns %v, want bool", got)
	}
	rt := executeTypingSource(t, "bool $zero = boolval(-0.0)\nbool $text = boolval(\"0\")\nbool $emptyArray = boolval([])")
	defer rt.Free()
	if rt.Variables["zero"] != false || rt.Variables["text"] != true || rt.Variables["emptyArray"] != false {
		t.Fatal("boolval disagrees with truth conversion")
	}
}

func TestTCPConnectBuiltinPreservesSocketObject(t *testing.T) {
	// The native implementation returns a Socket or null. An integer return
	// would make lowering box the object's address as a scalar in mixed fields.
	callable, ok := buildAnalysisEnvironment().Builtins["__joss_tcp_connect"]
	if !ok || callable.ReturnType.Kind != typesystem.Mixed {
		t.Fatalf("__joss_tcp_connect must preserve the mixed result, got %v (present=%v)", callable.ReturnType, ok)
	}
}
