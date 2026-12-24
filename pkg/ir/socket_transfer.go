package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const socketPosixEvents = "<std/net/socket_events.posix.joss>"
const socketWindowsEvents = "<std/net/socket_events.windows.joss>"
const socketTLSWindows = "<std/net/socket_tls.windows.joss>"
const socketTLSPosix = "<std/net/socket_tls.posix.joss>"
const socketTLSSource = "<std/net/socket_tls.joss>"
const socketConnectSource = "<std/net/socket_connect.joss>"
const socketAcceptSource = "<std/net/socket_accept.joss>"
const socketPollSource = "<std/net/socket_poll.joss>"
const socketTransferSource = "<std/net/socket_transfer.joss>"

func tlsLibraryUnits(osName, arch string) (string, string) {
	if osName == "windows" {
		return "<std/sys/tls_library.windows.joss>", "<std/sys/tls_library.windows-" + arch + ".joss>"
	}
	if osName == "android" {
		osName = "linux"
	}
	return "<std/sys/tls_library.posix.joss>", "<std/sys/tls_library." + osName + ".joss>"
}

func socketTransferLibrary(osName, arch string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{socketPosixEvents: true, socketPollSource: true, socketTransferSource: true, socketAcceptSource: true, socketConnectSource: true, socketTLSSource: true, socketTLSPosix: true}
		env := analyzer.NewEnvironment()
		loader, candidates := tlsLibraryUnits(osName, arch)
		addTLS := func() {
			paths[loader] = true
			paths[candidates] = true
			paths["<std/net/tls_library.joss>"] = true
		}
		env.Builtins["check_cancellation"] = analyzer.Callable{Name: "check_cancellation", ReturnType: typesystem.Type{Kind: typesystem.Void}}
		if osName == "windows" {
			paths = map[string]bool{socketTLSSource: true, socketTLSWindows: true, socketWindowsEvents: true, "<std/sys/win32.joss>": true}
			addTLS()
			paths["<std/system/events.joss>"] = true
			paths["<std/mem/byte_view.joss>"] = true
			env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
			return prepareEmbeddedUnits("Windows socket operations", paths, env, std.GetStdlibUnitsForTarget(osName, arch))
		}
		env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		paths["<std/system/events.joss>"] = true
		paths["<std/mem/byte_view.joss>"] = true
		env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		if osName == "linux" {
			paths["<std/sys/socket_io.linux-"+arch+".joss>"] = true
			paths["<std/sys/tcp_syscalls.linux-"+arch+".joss>"] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		} else {
			paths["<std/sys/socket_io.darwin.joss>"] = true
			paths["<std/sys/file_syscalls.darwin-"+arch+".joss>"] = true
			paths["<std/mem/byte_view.joss>"] = true
			env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		addTLS()
		return prepareEmbeddedUnits("socket transfer", paths, env, std.GetStdlibUnitsForTarget(osName, arch))
	})
}

var socketTransferLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"windows/amd64": socketTransferLibrary("windows", "amd64"),
	"windows/arm64": socketTransferLibrary("windows", "arm64"),
	"linux/amd64":   socketTransferLibrary("linux", "amd64"),
	"linux/arm64":   socketTransferLibrary("linux", "arm64"),
	"darwin/amd64":  socketTransferLibrary("darwin", "amd64"),
	"darwin/arm64":  socketTransferLibrary("darwin", "arm64"),
}

type socketPolicy uint8

const (
	socketFull socketPolicy = iota
	socketDialOnly
	socketTLSOnly
)

// EmitSocketTransfer links only the poll and transfer policy referenced by
// cancellable socket adapters. Darwin supplies its physical calls in libc.
// Linux binds the same signatures to the target's Joss syscall intrinsics.
func EmitSocketTransfer(prog *Program, osName, arch string, label func(string), emit func(*Function) error) error {
	if osName == "windows" {
		return fmt.Errorf("POSIX socket transfers unavailable on Windows")
	}
	return emitSocketPolicy(prog, osName, arch, label, emit, socketFull)
}

// EmitDarwinDial uses the same connect policy without importing worker events.
func EmitDarwinDial(prog *Program, arch string, label func(string), emit func(*Function) error) error {
	return emitSocketPolicy(prog, "darwin", arch, label, emit, socketDialOnly)
}

// EmitWindowsSocketTLS only links the common retry loop and Winsock events.
func EmitWindowsSocketTLS(prog *Program, arch string, emit func(*Function) error) error {
	return emitSocketPolicy(prog, "windows", arch, nil, emit, socketTLSOnly)
}

// EmitWindowsSocketOperations adds the shared event lifetime, nonblocking
// transfer loops and cancellation policy to the Windows TLS subset.
func EmitWindowsSocketOperations(prog *Program, arch string, emit func(*Function) error) error {
	return emitSocketPolicy(prog, "windows", arch, nil, emit, socketFull)
}

func emitSocketPolicy(prog *Program, osName, arch string, label func(string), emit func(*Function) error, mode socketPolicy) error {
	dialOnly := mode == socketDialOnly
	if prog == nil || prog.Functions == nil {
		return fmt.Errorf("missing program for socket transfer")
	}
	prepare := socketTransferLibraries[osName+"/"+arch]
	if prepare == nil {
		return fmt.Errorf("no socket transfer ABI for %s/%s", osName, arch)
	}
	prepared, err := prepare()
	if err != nil {
		return err
	}
	type owner struct {
		name, source, alias string
		arity               int
	}
	var owners []owner
	adapter := socketTLSWindows
	if osName != "windows" {
		adapter = socketTLSPosix
		platform := "<std/sys/socket_io.darwin.joss>"
		if osName == "linux" {
			platform = "<std/sys/socket_io.linux-" + arch + ".joss>"
		}
		owners = []owner{
			{"__joss_socket_poll", socketPollSource, "", 1},
			{"__joss_socket_connect_wait", socketConnectSource, "", 4},
			{"__joss_socket_flags", socketAcceptSource, "", 3},
			{"__joss_socket_mode", socketAcceptSource, "", 2},
			{"__joss_platform_nonblock_mask", platform, "__joss_socket_nonblock_mask", 0},
		}
		if !dialOnly {
			owners = append(owners,
				owner{"__joss_socket_transfer", socketTransferSource, "", 4},
				owner{"__joss_socket_accept_wait", socketAcceptSource, "", 2},
				owner{"__joss_socket_watch", socketPosixEvents, "", 4},
				owner{"__joss_socket_unwatch", socketPosixEvents, "", 4},
				owner{"__joss_socket_release_event", socketPosixEvents, "", 1},
			)
		}
		if osName == "darwin" && !dialOnly {
			owners = append(owners, owner{"__joss_darwin_send_once", platform, "__joss_socket_send_once", 3})
		}
		if osName == "linux" {
			owners = append(owners,
				owner{"__joss_platform_socket_event", platform, "__joss_socket_event_pair", 1},
				owner{"__joss_linux_recv_once", platform, "__joss_socket_recv_once", 3},
				owner{"__joss_linux_send_once", platform, "__joss_socket_send_once", 3},
				owner{"__joss_linux_connect_once", platform, "__joss_socket_connect_once", 3},
				owner{"__joss_linux_socket_error", platform, "__joss_socket_error", 3},
				owner{"__joss_linux_accept_once", platform, "__joss_socket_accept_once", 1},
				owner{"__joss_linux_socket_fcntl", platform, "__joss_socket_fcntl", 3},
			)
		}
	}
	if !dialOnly {
		owners = append(owners,
			owner{"__joss_socket_tls_wait", adapter, "", 5},
			owner{"__joss_socket_tls_ready", adapter, "", 3},
			owner{"__joss_socket_tls_retry", socketTLSSource, "", 5},
		)
	}
	// An application must never be able to shadow a physical operation.
	reserved := []string{"__joss_socket_poll_once", "__joss_socket_recv_once", "__joss_socket_send_once", "__joss_darwin_send_raw",
		"__joss_socket_connect_once", "__joss_socket_error", "__joss_socket_accept_once", "__joss_socket_fcntl",
		"__joss_socket_close_fd", "__joss_socket_nonblock_mask", "fn___joss_tls_step", "__joss_win_wait_multiple"}
	if osName != "windows" && !dialOnly {
		reserved = append(reserved, "__joss_socket_event_pair", "__joss_socket_event_close",
			"__joss_socket_event_cancelled", "__joss_socket_event_update")
	}
	if osName == "windows" && mode == socketFull {
		for name, imp := range windowsImports {
			if imp.source == socketWindowsEvents {
				reserved = append(reserved, name)
			}
		}
		owners = append(owners,
			owner{"__joss_win_socket_dispatch", socketWindowsEvents, "", 5},
			owner{"__joss_win_socket_read", socketWindowsEvents, "", 4},
			owner{"__joss_socket_watch", socketWindowsEvents, "", 4},
			owner{"__joss_socket_unwatch", socketWindowsEvents, "", 4},
			owner{"__joss_win_socket_perform", socketWindowsEvents, "", 5},
			owner{"__joss_win_socket_restore", socketWindowsEvents, "", 2},
		)
		reserved = append(reserved, "__joss_win_socket_update", "__joss_win_socket_send", "__joss_win_socket_connect",
			"__joss_win_socket_check", "__joss_socket_wait_accept", "__joss_socket_wait_read", "__joss_win_socket_submit", "__joss_wait_windows_read")
	}
	for _, name := range reserved {
		if prog.Functions[name] != nil || prog.Functions["fn_"+name] != nil {
			return fmt.Errorf("reserved socket transfer symbol %s", name)
		}
	}
	graph := analyzer.NewReachabilityGraph("")
	for _, o := range owners {
		if prog.Functions[o.name] != nil || prog.Functions["fn_"+o.name] != nil {
			return fmt.Errorf("reserved socket transfer symbol %s", o.name)
		}
		graph.LiveFiles[o.source] = true
		graph.LiveFunctions[o.name] = true
	}
	library, err := LowerAndVerify(prepared, "socket_transfer", graph)
	if err != nil {
		return err
	}
	for _, o := range owners {
		f := library.Functions[o.name]
		if f == nil || f.SourceFile != o.source || len(f.Params) != o.arity || !f.ReturnType.Equal(TypeI64) {
			return fmt.Errorf("invalid socket transfer ABI for %s", o.name)
		}
		for _, param := range f.Params {
			if !param.Type().Equal(TypeI64) {
				return fmt.Errorf("invalid socket transfer argument in %s", o.name)
			}
		}
	}
	for _, o := range owners {
		if o.alias != "" {
			label(o.alias)
		}
		if err := emit(library.Functions[o.name]); err != nil {
			return err
		}
	}
	return nil
}
