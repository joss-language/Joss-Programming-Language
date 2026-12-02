package native

import (
	"path/filepath"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestAutoBackendSelectsNativeForConsoleAndHTTPDispatch(t *testing.T) {
	console := ir.NewProgram("console")
	mainFn := ir.NewFunction("main", ir.TypeI64)
	mainFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	console.AddFunction(mainFn)

	resConsole, err := BuildProgram(console, BuildOptions{
		Target:     Target{OS: "linux", Arch: "amd64"},
		Backend:    BackendAuto,
		OutputPath: filepath.Join(t.TempDir(), "console"),
	})
	if err != nil {
		t.Fatalf("console build failed: %v", err)
	}
	if resConsole.BackendUsed != BackendNative {
		t.Fatalf("expected BackendNative for console, got %s", resConsole.BackendUsed)
	}

	web := ir.NewProgram("web")
	webMain := ir.NewFunction("main", ir.TypeI64)
	webMain.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	web.AddFunction(webMain)
	dispatch := ir.NewFunction("__joss_http_dispatch", ir.TypeString)
	dispatch.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstString("")})
	web.AddFunction(dispatch)

	resWeb, err := BuildProgram(web, BuildOptions{
		Target:     Target{OS: "linux", Arch: "amd64"},
		Backend:    BackendAuto,
		OutputPath: filepath.Join(t.TempDir(), "web"),
	})
	if err != nil {
		t.Fatalf("web build failed: %v", err)
	}
	if resWeb.BackendUsed != BackendNative {
		t.Fatalf("expected BackendNative for HTTP dispatch, got %s", resWeb.BackendUsed)
	}
}
