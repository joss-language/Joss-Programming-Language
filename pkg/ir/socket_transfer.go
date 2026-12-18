package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const socketTLSWindows = "<std/net/socket_tls.windows.joss>"
const socketTLSPosix = "<std/net/socket_tls.posix.joss>"
const socketTLSSource = "<std/net/socket_tls.joss>"
const socketConnectSource = "<std/net/socket_connect.joss>"
const socketAcceptSource = "<std/net/socket_accept.joss>"
const socketPollSource = "<std/net/socket_poll.joss>"
const socketTransferSource = "<std/net/socket_transfer.joss>"

func socketTransferLibrary(osName, arch string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{socketPollSource: true, socketTransferSource: true, socketAcceptSource: true, socketConnectSource: true, socketTLSSource: true, socketTLSPosix: true}
		if osName == "windows" {
			paths = map[string]bool{socketTLSSource: true, socketTLSWindows: true}
			return prepareEmbeddedUnits("Windows socket TLS", paths, analyzer.NewEnvironment(), std.GetStdlibUnitsForTarget(osName, arch))
		}
		env := analyzer.NewEnvironment()
		env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		if osName == "linux" {
			paths["<std/sys/socket_io.linux-"+arch+".joss>"] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		} else {
			paths["<std/sys/socket_io.darwin.joss>"] = true
		}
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

// EmitSocketTransfer links only the poll and transfer policy referenced by
// cancellable socket adapters. Darwin supplies its physical calls in libc.
// Linux binds the same signatures to the target's Joss syscall intrinsics.
func EmitSocketTransfer(prog *Program, osName, arch string, label func(string), emit func(*Function) error) error {
	if osName == "windows" {
		return fmt.Errorf("POSIX socket transfers unavailable on Windows")
	}
	return emitSocketPolicy(prog, osName, arch, label, emit, false)
}

// EmitDarwinDial uses the same connect policy without importing worker events.
func EmitDarwinDial(prog *Program, arch string, label func(string), emit func(*Function) error) error {
	return emitSocketPolicy(prog, "darwin", arch, label, emit, true)
}

// EmitWindowsSocketTLS only links the common retry loop and Winsock events.
func EmitWindowsSocketTLS(prog *Program, arch string, emit func(*Function) error) error {
	return emitSocketPolicy(prog, "windows", arch, nil, emit, false)
}

func emitSocketPolicy(prog *Program, osName, arch string, label func(string), emit func(*Function) error, dialOnly bool) error {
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
			owners = append(owners, owner{"__joss_socket_transfer", socketTransferSource, "", 4}, owner{"__joss_socket_accept_wait", socketAcceptSource, "", 2})
		}
		if osName == "darwin" && !dialOnly {
			owners = append(owners, owner{"__joss_darwin_send_once", platform, "__joss_socket_send_once", 3})
		}
		if osName == "linux" {
			owners = append(owners,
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
	for _, name := range []string{"__joss_socket_poll_once", "__joss_socket_recv_once", "__joss_socket_send_once", "__joss_darwin_send_raw",
		"__joss_socket_connect_once", "__joss_socket_error", "__joss_socket_accept_once", "__joss_socket_fcntl",
		"__joss_socket_close_fd", "__joss_socket_nonblock_mask", "fn___joss_tls_step", "__joss_win_wait_multiple"} {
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
