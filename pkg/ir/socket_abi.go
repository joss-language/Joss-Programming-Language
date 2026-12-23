package ir

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
)

// EmitSocketRuntime binds the synchronous TCP ABI for the independent wire
// backend. Use the same reference set and label callbacks as EmitManagedRuntime.
// All functions are freshly lowered. Never rewrite the caller's IR or the
// shared PreparedProgram, including when linking multiple targets in parallel.
func EmitSocketRuntime(prog *Program, osName, arch string, cancellable bool, referenced func(...string) bool, label func(string), emit func(*Function) error) error {
	if prog == nil || prog.Functions == nil {
		return fmt.Errorf("missing program for socket runtime")
	}
	lib := NewProgram("socket_abi")
	aliases := make(map[string][]string)
	refs := make(map[string]bool)
	needs := func(names ...string) bool {
		for _, name := range names {
			if refs[name] || referenced(name, strings.TrimPrefix(name, "fn_")) {
				return true
			}
		}
		return false
	}
	var pending []string
	mark := func(name string) { pending = append(pending, name) }
	add := func(f *Function) error {
		if lib.Functions[f.Name] != nil {
			return fmt.Errorf("duplicate socket owner %s", f.Name)
		}
		aliases[f.Name] = pending
		pending = nil
		lib.Functions[f.Name] = f
		for _, block := range f.Blocks {
			for _, inst := range block.Instructions {
				if call, ok := inst.(*ExternCallInst); ok && call.LibraryPath == "" {
					refs[call.Symbol] = true
				}
			}
		}
		return nil
	}
	if err := EmitSocketLifecycle(prog, needs, mark, add); err != nil {
		return err
	}
	// Normal builds already linked these owners. Direct IR clients receive
	// the same verified entry points and their byte-view dependencies.
	for _, entry := range []struct {
		name string
		link func(*Program) (*Program, error)
	}{
		{"__joss_dial_fd", LinkDial},
		{listenerEndpoint, LinkListener},
	} {
		if !needs("fn_" + entry.name) {
			continue
		}
		linked, err := entry.link(prog)
		if err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(linked.Functions)) {
			if prog.Functions[name] == nil {
				if err := add(linked.Functions[name]); err != nil {
					return err
				}
			}
		}
	}

	linux := osName == "linux" || osName == "android"
	platform := osName
	if osName == "android" {
		platform = "linux"
	}
	prepare := socketTransferLibraries[platform+"/"+arch]
	entries := socketABIEntries(osName, arch)
	var active []socketABIEntry
	for _, entry := range entries {
		if needs(entry.aliases...) {
			active = append(active, entry)
		}
	}
	if len(active) == 0 && len(lib.Functions) == 0 {
		return nil
	}
	if prepare == nil || (osName == "android" && arch != "arm64") {
		return fmt.Errorf("no socket ABI for %s/%s", osName, arch)
	}
	if cancellable && needs("joss_dial_connect", "joss_linux_socket_connect", "joss_socket_accept_fd", "joss_socket_read_platform", "joss_socket_send_platform") {
		return fmt.Errorf("socket ABI %s/%s: cancellable I/O requires the worker and Future event adapters", osName, arch)
	}
	if osName == "darwin" && needs("joss_dial_connect") {
		if err := EmitDarwinDial(prog, arch, mark, add); err != nil {
			return err
		}
	}

	// The first group decodes addrinfo and sockaddr_in. Its imports select
	// the second group of target-specific primitives, never the reverse.
	for _, system := range []bool{false, true} {
		graph := analyzer.NewReachabilityGraph("")
		var selected []socketABIEntry
		for _, entry := range entries {
			if (entry.source != socketObjectSource) != system || !needs(entry.aliases...) {
				continue
			}
			graph.LiveFiles[entry.source] = true
			graph.LiveFunctions[entry.name] = true
			selected = append(selected, entry)
		}
		if len(selected) == 0 {
			continue
		}
		if system && osName == "darwin" {
			if graph.LiveFunctions["__joss_darwin_socket_fcntl"] {
				graph.LiveFiles["<std/sys/file_syscalls.darwin-"+arch+".joss>"] = true
				graph.LiveFunctions["__joss_file_syscall_fcntl"] = true
			}
			if graph.LiveFunctions["__joss_darwin_connect_once"] || graph.LiveFunctions["__joss_darwin_socket_poll"] || graph.LiveFunctions["__joss_darwin_socket_error"] {
				graph.LiveFunctions["__joss_darwin_socket_result"] = true
			}
		}
		owner := socketObjectLibrary
		if system {
			owner = prepare
		}
		prepared, err := owner()
		if err != nil {
			return err
		}
		group, err := LowerAndVerify(prepared, "socket_abi", graph)
		if err != nil {
			return err
		}
		for _, entry := range selected {
			f := group.Functions[entry.name]
			if !entry.matches(f) {
				return fmt.Errorf("invalid socket ABI for %s", entry.name)
			}
			for _, alias := range entry.aliases {
				if prog.Functions[alias] != nil || prog.Functions["fn_"+alias] != nil {
					return fmt.Errorf("reserved socket alias %s", alias)
				}
				aliases[f.Name] = append(aliases[f.Name], alias)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(group.Functions)) {
			names := aliases[name]
			if err := add(group.Functions[name]); err != nil {
				return err
			}
			aliases[name] = names
		}
	}
	for name, f := range lib.Functions {
		// Numeric Linux TCP can already have included the canonical close.
		if prog.Functions["fn_"+name] != nil || prog.Functions[name] != nil &&
			!(linux && name == "__joss_linux_tcp_close" && (runtimeEntry{name, f.SourceFile, TypeI64, []Type{TypeI64}}).matches(prog.Functions[name])) {
			return fmt.Errorf("reserved socket owner %s", name)
		}
		if err := bindSocketImports(f, osName); err != nil {
			return err
		}
	}
	if err := NewVerifier().Verify(lib); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(lib.Functions)) {
		for _, alias := range aliases[name] {
			label(alias)
		}
		if err := emit(lib.Functions[name]); err != nil {
			return err
		}
	}
	return nil
}

// bindSocketImports validates that the lowered socket owner retained only
// authorized platform imports. Import authority is assigned while lowering
// the embedded source, so this pass deliberately does not rewrite symbols.
func bindSocketImports(f *Function, osName string) error {
	if f == nil {
		return fmt.Errorf("nil socket owner")
	}
	for _, block := range f.Blocks {
		for _, inst := range block.Instructions {
			call, ok := inst.(*ExternCallInst)
			if !ok || call.LibraryPath == "" {
				continue
			}
			if osName != "windows" && strings.EqualFold(call.LibraryPath, "KERNEL32.dll") {
				return fmt.Errorf("Windows socket import %s in %s target", call.Symbol, osName)
			}
		}
	}
	return nil
}

type socketABIEntry struct {
	runtimeEntry
	aliases []string
}

func socketABIEntries(osName, arch string) []socketABIEntry {
	var entries []socketABIEntry
	source := socketObjectSource
	bind := func(name string, arity int, aliases ...string) {
		args := make([]Type, arity)
		for i := range args {
			args[i] = TypeI64
		}
		entries = append(entries, socketABIEntry{runtimeEntry{name, source, TypeI64, args}, aliases})
	}
	entries = append(entries,
		socketABIEntry{runtimeEntry{"__joss_socket_resolve", source, TypeI64, []Type{TypeString, TypeString}}, []string{"joss_dial_resolve"}},
		socketABIEntry{runtimeEntry{"__joss_socket_free_addresses", source, TypeVoid, []Type{TypeI64}}, []string{"joss_dial_free"}},
	)
	bind("__joss_socket_class_id", 0, "joss_socket_type_id")
	bind("__joss_socket_next_address", 1, "joss_dial_next")
	bind("__joss_socket_open_address", 1, "joss_dial_open")
	if osName == "linux" {
		bind("__joss_socket_connect_glibc", 2, "joss_dial_connect")
	} else {
		bind("__joss_socket_connect_bsd", 2, "joss_dial_connect")
	}
	if osName == "darwin" {
		bind("__joss_socket_darwin_dial", 3, "__joss_sock_connect")
		bind("__joss_socket_bind_darwin", 2, "joss_listener_bind")
		bind("__joss_socket_darwin_accept", 1, "joss_socket_accept_fd")
	} else {
		bind("__joss_socket_bind_ipv4", 2, "joss_listener_bind")
	}
	release := []string{"joss_socket_release", "joss_dial_release", "joss_listener_release"}
	if osName == "windows" || osName == "darwin" {
		bind("__joss_socket_listener_bsd", 0, "joss_listener_open")
		bind("__joss_socket_close_descriptor", 1, release...)
		bind("__joss_socket_listen_descriptor", 2, "joss_listener_start")
		bind("__joss_socket_receive_descriptor", 3, "joss_socket_read_platform")
		bind("__joss_socket_send_descriptor", 3, "joss_socket_send_platform")
		if osName == "windows" {
			bind("__joss_socket_accept_descriptor", 1, "joss_socket_accept_fd")
		} else {
			source = "<std/sys/socket_io.darwin.joss>"
			bind("__joss_darwin_socket_open", 3, "__joss_sock_socket")
			bind("__joss_darwin_socket_fcntl", 3, "__joss_socket_fcntl")
			bind("__joss_darwin_connect_once", 3, "__joss_socket_connect_once")
			bind("__joss_darwin_socket_poll", 1, "__joss_socket_poll_once")
			bind("__joss_darwin_socket_error", 3, "__joss_socket_error")
		}
	} else {
		bind("__joss_socket_listener_linux", 0, "joss_listener_open")
		source = "<std/sys/socket_io.linux-" + arch + ".joss>"
		bind("__joss_linux_socket_open", 3, "__joss_sock_socket")
		bind("__joss_linux_connect_once", 3, "__joss_sock_connect", "joss_linux_socket_connect")
		bind("__joss_linux_socket_bind", 3, "__joss_sock_bind")
		bind("__joss_linux_socket_option", 5, "__joss_sock_setsockopt")
		bind("__joss_linux_socket_listen", 2, "joss_listener_start")
		bind("__joss_linux_accept_once", 1, "joss_socket_accept_fd")
		bind("__joss_linux_socket_receive", 3, "joss_socket_read_platform")
		bind("__joss_linux_socket_send", 3, "joss_socket_send_platform")
		source = "<std/sys/tcp_syscalls.linux-" + arch + ".joss>"
		bind("__joss_linux_tcp_close", 1, append(release, "__joss_sock_close")...)
	}
	return entries
}
