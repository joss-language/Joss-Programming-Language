package template

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestGeneratedProjectsUseCanonicalParsableJoss(t *testing.T) {
	tests := []struct {
		name   string
		create func(string)
	}{
		{name: "web", create: CreateBibleProject},
		{name: "console", create: CreateConsoleProject},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), tt.name)
			tt.create(root)

			dockerfile, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			for _, contract := range []string{"ARG JOSS_RELEASE=\n", "per_page=100&page=", ".prerelease", ".draft", "max_by(.published_at)", "$api/latest", "sha256sum -c", "joss build main.joss", "COPY --from=builder", "USER 10001:10001", `ENTRYPOINT ["/app/main"]`} {
				if !strings.Contains(string(dockerfile), contract) {
					t.Errorf("%s Dockerfile is missing %q", tt.name, contract)
				}
			}
			if _, err := os.Stat(filepath.Join(root, "entrypoint.sh")); !os.IsNotExist(err) {
				t.Errorf("%s Dockerfile must start the executable directly: %v", tt.name, err)
			}
			if strings.Contains(string(dockerfile), "\\\\\n") {
				t.Errorf("%s Dockerfile emits a doubled line continuation", tt.name)
			}

			err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
				if walkErr != nil || info.IsDir() || filepath.Ext(path) != ".joss" || filepath.Base(path) == "env.joss" {
					return walkErr
				}
				content, readErr := os.ReadFile(path)
				if readErr != nil {
					return readErr
				}
				if strings.Contains(string(content), "function") {
					t.Errorf("%s still generates legacy 'function' syntax", path)
				}
				p := parser.NewParser(parser.NewLexer(string(content)))
				p.ParseProgram()
				if len(p.Errors()) > 0 {
					t.Errorf("%s has parser errors: %v", path, p.Errors())
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			units, parseDiagnostics := semanticanalyzer.LoadProject(filepath.Join(root, "main.joss"), filepath.Join(root, "app"))
			for _, diagnostic := range parseDiagnostics {
				if diagnostic.Severity == diagnostics.SeverityError {
					t.Fatalf("generated project parse diagnostic: %s", diagnostic.String())
				}
			}
			report := core.AnalyzeSourceUnits(units)
			if report.HasErrors() {
				t.Fatalf("generated project has semantic errors: %#v", report.Diagnostics)
			}
			if tt.name == "console" {
				runtime := core.NewRuntime()
				defer runtime.Free()
				runtime.PreloadAppFiles(filepath.Join(root, "app"))
				runtime.Execute(units[0].Program)
			}
		})
	}
}
