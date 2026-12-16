package ir

import (
	"fmt"
	"testing"
)

func TestListenerLibraryIsIsolated(t *testing.T) {
	p := NewProgram("raw")
	fn := NewFunction("main", TypeI64)
	fn.EntryBlock.AddInstruction(&CallHostServiceInst{ClassName: "Socket", MethodName: "listen", Args: []Value{NewConstString("localhost"), NewConstString("0")}})
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	p.AddFunction(fn)
	linked, err := LinkListener(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 1 || linked == p || linked.Functions["main"] != fn {
		t.Fatal("linker changed input program")
	}
	if again, err := LinkListener(linked); err != nil || again != linked {
		t.Fatalf("second link: %v", err)
	}
	EliminateDeadFunctions(linked)
	for _, name := range []string{listenerEndpoint, "__joss_socket_endpoint", "__joss_socket_ipv4", "__joss_view_byte"} {
		if linked.Functions[name] == nil {
			t.Errorf("lost %s", name)
		}
	}
	if err := NewVerifier().Verify(linked); err != nil {
		t.Fatal(err)
	}
	p.AddFunction(NewFunction(listenerEndpoint, TypeI64))
	if _, err := LinkListener(p); err == nil {
		t.Fatal("accepted conflicting listener function")
	}
}

func TestUnreachableListenerDoesNotRetainLibrary(t *testing.T) {
	p := NewProgram("client")
	main := NewFunction("main", TypeI64)
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	p.AddFunction(main)
	p.AddFunction(NewFunction(listenerEndpoint, TypeI64))
	EliminateDeadFunctions(p)
	if p.Functions[listenerEndpoint] != nil {
		t.Fatal("unreachable listener retained")
	}
}

func TestIndexPresenceLibraryIsIsolated(t *testing.T) {
	p := NewProgram("partial")
	l, err := LinkIndexPresence(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Functions) != 1 || len(p.Functions) != 0 {
		t.Fatal("unexpected linkage")
	}
	if again, err := LinkIndexPresence(l); err != nil || again != l {
		t.Fatalf("owner reuse: %v", err)
	}
	l.Functions["__joss_index_present"].SourceFile = "app.joss"
	if _, err := LinkIndexPresence(l); err == nil {
		t.Fatal("accepted forged index helper")
	}
}

func TestDialLibraryIsIsolated(t *testing.T) {
	p := NewProgram("direct")
	linked, err := LinkDial(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 1 || linked.Functions["__joss_dial_fd"] == nil {
		t.Fatal("unexpected dial dependency")
	}
	if again, err := LinkDial(linked); err != nil || again != linked {
		t.Fatalf("unexpected relink: %v", err)
	}
	for _, name := range []string{"__joss_dial_fd", "fn___joss_dial_fd"} {
		p.Functions[name] = NewFunction(name, TypeI64)
		if _, err := LinkDial(p); err == nil {
			t.Fatalf("accepted forged owner %s", name)
		}
		delete(p.Functions, name)
	}
}

func TestSocketCloseOwnerABI(t *testing.T) {
	p := NewProgram("raw")
	published := map[string]bool{}
	needs := func(names ...string) bool { return names[0] == "fn_Socket_close" }
	err := EmitSocketLifecycle(p, needs, func(name string) { published[name] = true }, func(f *Function) error {
		if f.SourceFile != socketObjectSource || len(f.Blocks) == 0 {
			t.Fatal("missing close implementation")
		}
		return nil
	})
	if err != nil || !published["Socket_close"] || !published["fn_close"] || !published["fn_Socket_close"] || len(p.Functions) != 0 {
		t.Fatalf("close owner: %v %v", err, published)
	}
	p.Functions["fn_Socket_close"] = NewFunction("fn_Socket_close", TypeVoid)
	if err := EmitSocketLifecycle(p, needs, func(string) { t.Fatal("unexpected label") }, nil); err == nil {
		t.Fatal("accepted close alias")
	}
}

func TestEmitSocketLifecycleCoverage(t *testing.T) {
	testEmit := func(t *testing.T, p *Program, requested ...string) (map[string]bool, map[string]bool, error) {
		t.Helper()
		want := make(map[string]bool, len(requested))
		for _, name := range requested {
			want[name] = true
		}
		emitted := map[string]bool{}
		labels := map[string]bool{}
		needs := func(names ...string) bool {
			for _, name := range names {
				if want[name] {
					return true
				}
			}
			return false
		}
		err := EmitSocketLifecycle(p, needs, func(name string) { labels[name] = true }, func(f *Function) error {
			if f == nil {
				return fmt.Errorf("nil emitted socket function")
			}
			emitted[f.Name] = true
			return nil
		})
		return emitted, labels, err
	}

	t.Run("accept", func(t *testing.T) {
		emitted, labels, err := testEmit(t, NewProgram("accept"), "fn_Socket_accept")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"__joss_socket_address", "__joss_socket_adopt_fd", "__joss_accept_socket"} {
			if !emitted[name] {
				t.Errorf("accept did not emit %s", name)
			}
		}
		for _, name := range []string{"joss_linux_socket_adopt", "fn_Socket_accept", "Socket_accept"} {
			if !labels[name] {
				t.Errorf("accept did not publish %s", name)
			}
		}
	})

	t.Run("transport", func(t *testing.T) {
		for _, tls := range []bool{false, true} {
			entry := "fn_Socket_tcp"
			if tls {
				entry = "fn_Socket_tls"
			}
			emitted, labels, err := testEmit(t, NewProgram("connect"), entry, "fn_Socket_close")
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"__joss_tcp_socket", "__joss_socket_adopt_fd", "__joss_dispose_socket"} {
				if !emitted[name] {
					t.Errorf("%s missing %s", entry, name)
				}
			}
			for _, name := range []string{"__joss_tls_socket", "__joss_tls_handshake", "__joss_close_tls_socket"} {
				if emitted[name] != tls {
					t.Errorf("%s unexpected reachability for %s", entry, name)
				}
			}
			if !labels[entry] || !labels["fn_Socket_close"] || emitted["__joss_close_socket"] == tls {
				t.Errorf("incorrect transport aliases: %v / %v", labels, emitted)
			}
		}
	})
	t.Run("adopt", func(t *testing.T) {
		emitted, labels, err := testEmit(t, NewProgram("adopt"), "joss_linux_socket_adopt")
		if err != nil {
			t.Fatal(err)
		}
		if !emitted["__joss_socket_adopt_fd"] || !labels["joss_linux_socket_adopt"] {
			t.Fatalf("adopt ABI missing: emitted=%v labels=%v", emitted, labels)
		}
		if emitted["__joss_accept_socket"] || labels["Socket_accept"] {
			t.Fatalf("adopt unexpectedly emitted accept ABI: emitted=%v labels=%v", emitted, labels)
		}
	})

	t.Run("conflicting_alias", func(t *testing.T) {
		p := NewProgram("conflict")
		p.Functions["Socket_accept"] = NewFunction("Socket_accept", TypeMixed)
		_, labels, err := testEmit(t, p, "fn_Socket_accept")
		if err == nil {
			t.Fatal("accepted conflicting accept alias")
		}
		if len(labels) != 0 {
			t.Fatalf("published aliases after conflict: %v", labels)
		}
	})

	t.Run("user_close", func(t *testing.T) {
		p := NewProgram("user_close")
		p.Functions["close"] = NewFunction("close", TypeVoid)
		emitted, labels, err := testEmit(t, p, "fn_close")
		if err != nil {
			t.Fatal(err)
		}
		if len(emitted) != 0 || len(labels) != 0 {
			t.Fatalf("generated close despite user close: emitted=%v labels=%v", emitted, labels)
		}
	})

	t.Run("unused", func(t *testing.T) {
		emitted, labels, err := testEmit(t, NewProgram("unused"))
		if err != nil {
			t.Fatal(err)
		}
		if len(emitted) != 0 || len(labels) != 0 {
			t.Fatalf("unused lifecycle emitted symbols: emitted=%v labels=%v", emitted, labels)
		}
	})
}

func TestTLSOperationABI(t *testing.T) {
	want := map[string]int64{"joss_tls_connect": 0, "joss_socket_tls_read": 1, "joss_socket_tls_send": 2}
	seen := map[string]bool{}
	err := EmitSocketLifecycle(NewProgram("tls"), func(...string) bool { return true }, func(string) {}, func(f *Function) error {
		for _, b := range f.Blocks {
			for _, inst := range b.Instructions {
				call, ok := inst.(*ExternCallInst)
				if !ok {
					continue
				}
				op, ok := want[call.Symbol]
				if !ok {
					continue
				}
				if len(call.Args) != 4 || call.LibraryPath != "" {
					t.Fatalf("unexpected ABI for %s", call.Symbol)
				}
				for n, arg := range call.Args {
					if !arg.Type().Equal(TypeI64) {
						t.Fatalf("%s argument %d is not int", call.Symbol, n)
					}
					if n == 3 || op == 0 && n > 0 {
						c, ok := arg.(*ConstInt)
						if !ok || c.Val != op {
							t.Fatalf("invalid operation arguments for %s: %v", call.Symbol, call.Args)
						}
					}
				}
				seen[call.Symbol] = true
			}
		}
		return nil
	})
	if err != nil || len(seen) != len(want) {
		t.Fatalf("TLS operations %v: %v", seen, err)
	}
}
