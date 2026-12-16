package analyzer

import "testing"

func TestGenericClassConstructorSubstitutesTypeArguments(t *testing.T) {
	source := `
public class Caja<T> {
    Init(T $value) {}
}
new Caja<string>("Contenido Seguro");
new Caja<int>(42);
new Caja<string>("otra");
`
	for _, diagnostic := range analyzeSource(t, source, Environment{}) {
		if diagnostic.Severity == "error" {
			t.Fatalf("valid generic constructor rejected: %s: %s", diagnostic.Code, diagnostic.Message)
		}
	}
}

func TestGenericClassConstructorRejectsWrongSubstitution(t *testing.T) {
	source := `
public class Caja<T> {
    Init(T $value) {}
}
new Caja<string>(42);
`
	for _, diagnostic := range analyzeSource(t, source, Environment{}) {
		if diagnostic.Code == "JOSS-TYPE-003" {
			return
		}
	}
	t.Fatal("generic constructor accepted an argument incompatible with T=string")
}
