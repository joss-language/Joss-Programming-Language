package ir

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
)

// Native exports and Joss function names occupy separate namespaces.
// Only the listed declarations of the embedded standard library may use
// these aliases. Application extern declarations retain their exact spelling.
type windowsImport struct {
	source, dll string
	params      []string
}

const (
	winImportPrefix = "__joss_win_"
	winKernel       = "KERNEL32.dll"
	winSockets      = "ws2_32.dll"
)

var windowsImports = map[string]windowsImport{
	"__joss_win_CreateEventW":    {socketWindowsEvents, winKernel, []string{"int", "int", "int", "int"}},
	"__joss_win_ResetEvent":      {socketWindowsEvents, winKernel, []string{"int"}},
	"__joss_win_WSAEventSelect":  {socketWindowsEvents, winSockets, []string{"int", "int", "int"}},
	"__joss_win_WSAGetLastError": {socketWindowsEvents, winSockets, nil},
	"__joss_win_ioctlsocket":     {socketWindowsEvents, winSockets, []string{"int", "int", "int"}},
	"__joss_win_getsockopt":      {socketWindowsEvents, winSockets, []string{"int", "int", "int", "int", "int"}},

	"__joss_win_GetProcessAffinityMask":  {"<std/sys/worker_capacity.windows.joss>", winKernel, []string{"int", "explicit *int", "explicit *int"}},
	"__joss_win_GetActiveProcessorCount": {"<std/sys/worker_capacity.windows.joss>", winKernel, []string{"int"}},

	"__joss_win_DeleteFileA":      {"<std/sys/file_control.windows.joss>", winKernel, []string{"string"}},
	"__joss_win_MoveFileExA":      {"<std/sys/file_control.windows.joss>", winKernel, []string{"string", "string", "int"}},
	"__joss_win_CreateFileA":      {"<std/sys/file_open.windows.joss>", winKernel, []string{"string", "int", "int", "int", "int", "int", "int"}},
	"__joss_win_GetFileType":      {"<std/sys/file_open.windows.joss>", winKernel, []string{"int"}},
	"__joss_win_CreateEventA":     {"<std/sys/file_overlapped.windows.joss>", winKernel, []string{"int", "int", "int", "int"}},
	"__joss_win_SetFilePointerEx": {"<std/sys/file_overlapped.windows.joss>", winKernel, []string{"int", "int", "explicit *int", "int"}},
	"__joss_win_CancelIoEx":       {"<std/sys/file_overlapped.windows.joss>", winKernel, []string{"int", "int"}},

	"__joss_win_GetSystemDirectoryA":    {"<std/sys/environment.windows.joss>", winKernel, []string{"int", "int"}},
	"__joss_win_CreateProcessA":         {"<std/sys/environment.windows.joss>", winKernel, []string{"int", "int", "int", "int", "int", "int", "int", "int", "int", "int"}},
	"__joss_win_GetExitCodeProcess":     {"<std/sys/environment.windows.joss>", winKernel, []string{"int", "int"}},
	"__joss_win_WaitForSingleObject":    {windowsProcessWaitSource, winKernel, []string{"int", "int"}},
	"__joss_win_WaitForMultipleObjects": {windowsProcessWaitSource, winKernel, []string{"int", "int", "int", "int"}},
}

// Resolve before lowering calls, leaving the source AST and PreparedProgram
// immutable. A synthetic path alone cannot grant authority to an application.
func externExportName(unit analyzer.SourceUnit, stmt *parser.ExternLibraryStatement, fn *parser.MethodStatement) (string, error) {
	name := fn.Name.Value
	if unit.Path == darwinPipeSource && unit.Authority.AllowsRaw(unit.Path, unit.Program) && stmt.LibraryPath == "c" && stmt.ABI == "C" && fn.Visibility == "private" {
		switch name {
		case "__joss_darwin_event_errno":
			return "__error", nil
		case "__joss_darwin_event_poll", "__joss_darwin_event_write":
			return strings.TrimPrefix(name, "__joss_darwin_event_"), nil
		}
	}
	if unit.Path == "<std/sys/process_task.darwin.joss>" && unit.Authority.AllowsRaw(unit.Path, unit.Program) && stmt.LibraryPath == "c" && stmt.ABI == "C" && fn.Visibility == "private" && name == "__joss_darwin_close_queue" {
		return "close", nil
	}
	if unit.Path == "<std/sys/sqlite.linux.joss>" && unit.Authority.AllowsRaw(unit.Path, unit.Program) && stmt.LibraryPath == "c" && stmt.ABI == "C" && fn.Visibility == "private" {
		switch name {
		case "__joss_linux_sqlite_dlopen", "__joss_linux_sqlite_dlsym", "__joss_linux_sqlite_dlclose":
			return strings.TrimPrefix(name, "__joss_linux_sqlite_"), nil
		}
	}
	if unit.Path == "<std/sys/process_launch.darwin.joss>" && unit.Authority.AllowsRaw(unit.Path, unit.Program) && stmt.LibraryPath == "c" && stmt.ABI == "C" && fn.Visibility == "private" {
		switch name {
		case "__joss_darwin_process_errno":
			return "__error", nil
		case "__joss_darwin_posix_spawn_raw", "__joss_darwin_waitpid_raw", "__joss_darwin__NSGetEnviron_raw":
			return strings.TrimSuffix(strings.TrimPrefix(name, "__joss_darwin_"), "_raw"), nil
		}
	}
	if unit.Path == "<std/sys/socket_io.darwin.joss>" && unit.Authority.AllowsRaw(unit.Path, unit.Program) && stmt.LibraryPath == "c" && stmt.ABI == "C" && fn.Visibility == "private" {
		switch name {
		case "__joss_darwin_errno":
			return "__error", nil
		case "__joss_darwin_socket_raw", "__joss_darwin_connect_raw", "__joss_darwin_poll_raw", "__joss_darwin_getsockopt_raw",
			"__joss_darwin_recv_raw", "__joss_darwin_sendto_raw", "__joss_darwin_accept_raw", "__joss_darwin_setsockopt_raw", "__joss_darwin_close_raw":
			return strings.TrimSuffix(strings.TrimPrefix(name, "__joss_darwin_"), "_raw"), nil
		}
	}
	entry, ok := windowsImports[name]
	if !ok {
		return name, nil
	}
	if unit.Path != entry.source || !unit.Authority.AllowsRaw(unit.Path, unit.Program) || fn.Visibility != "private" {
		return "", fmt.Errorf("unauthorized Windows import %s in %s", name, unit.Path)
	}
	if stmt.LibraryPath != entry.dll || stmt.ABI != "win64" || fn.ReturnType.Literal != "int" || len(fn.Parameters) != len(entry.params) {
		return "", fmt.Errorf("invalid Windows import signature for %s", name)
	}
	for i, p := range fn.Parameters {
		if p == nil || p.Type.Literal != entry.params[i] || p.ByReference || p.DefaultValue != nil {
			return "", fmt.Errorf("invalid Windows import argument %d for %s", i+1, name)
		}
	}
	return strings.TrimPrefix(name, winImportPrefix), nil
}
