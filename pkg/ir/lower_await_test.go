package ir_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestAwaitPreservesNominalReceiverAcrossCapture(t *testing.T) {
	const source = `
var $connect = async { return Socket::tls("localhost", env("PORT", "9000")) }
var $number = async { return 42 }
var $sock = await($connect)
var $recv = async { return $sock->receive(4) }
await($recv)
await($number)
var $changed = async { return Socket::tls("localhost", "443") }
$changed = async { return 1 }
await($changed)
`
	p := parser.NewParser(parser.NewLexer(source))
	ast := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	env := analyzer.NewEnvironment()
	for _, name := range []string{"async", "await", "env"} {
		env.Builtins[name] = analyzer.Callable{Name: name, Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.Mixed}}
	}
	env.Classes["Socket"] = analyzer.Class{Name: "Socket", Methods: map[string]analyzer.Callable{
		"tls":     {Name: "tls", IsStatic: true, Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.Class, Name: "Socket"}},
		"receive": {Name: "receive", Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.String}},
	}}
	prep := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "await_socket.joss", Program: ast}}, env)
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	lowerer := ir.NewLowerer(prep, nil)
	lowerer.OptLevel = 0
	program, err := lowerer.LowerProgram("await_socket")
	if err != nil {
		t.Fatal(err)
	}
	var sockets, mixed, receives int
	socketType := ir.PtrType(ir.StructType("Socket", nil))
	for _, fn := range program.Functions {
		for _, block := range fn.Blocks {
			for _, inst := range block.Instructions {
				switch call := inst.(type) {
				case *ir.CallBuiltinInst:
					switch call.BuiltinID {
					case "async":
						if !call.Dest.Type().Equal(ir.PtrType(ir.StructType("Future", nil))) {
							t.Fatalf("async ABI changed to %s", call.Dest.Type())
						}
					case "await":
						if call.Dest.Type().Equal(socketType) {
							sockets++
						} else if call.Dest.Type().Equal(ir.TypeMixed) {
							mixed++
						}
					}
				case *ir.CallHostServiceInst:
					if call.ClassName == "Socket" && call.MethodName == "receive" {
						receives++
						if call.Recv == nil || !call.Recv.Type().Equal(socketType) || !call.Dest.Type().Equal(ir.TypeString) {
							t.Fatalf("invalid receive signature: %v", call)
						}
					}
				}
			}
		}
	}
	if sockets != 1 || mixed != 3 || receives != 1 {
		t.Fatalf("awaited sockets=%d mixed=%d receive calls=%d\n%s", sockets, mixed, receives, program.Dump())
	}
}

func TestAwaitValidatesOnlyUnprovenFutures(t *testing.T) {
	const src = `public func viaMixed(mixed $v): mixed { return await($v) }
var $task = async { return 42 }
await($task)
await(4194304)
viaMixed($task)
`
	p := parser.NewParser(parser.NewLexer(src))
	ast := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	env := analyzer.NewEnvironment()
	for _, name := range []string{"async", "await"} {
		env.Builtins[name] = analyzer.Callable{Name: name, Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.Mixed}}
	}
	prep := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "await_checked.joss", Program: ast}}, env)
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	for _, level := range []int{0, 1} {
		l := ir.NewLowerer(prep, nil)
		l.OptLevel = level
		prog, err := l.LowerProgram("await_checked")
		if err != nil {
			t.Fatal(err)
		}
		checked, known := 0, 0
		for _, fn := range prog.Functions {
			guards := map[ir.Value]bool{}
			for _, block := range fn.Blocks {
				for _, inst := range block.Instructions {
					switch c := inst.(type) {
					case *ir.CallRuntimeInst:
						if c.Func == "fn___joss_future_checked" {
							if len(c.Args) != 1 || c.Args[0].Type().Kind != ir.TypeKindMixed {
								t.Fatalf("unboxed lookup %v", c)
							}
							guards[c.Dest] = true
						}
					case *ir.CallBuiltinInst:
						if c.BuiltinID != "await" {
							continue
						}
						if guards[c.Args[0]] {
							checked++
						} else {
							known++
						}
					}
				}
			}
		}
		if checked != 2 || known != 1 {
			t.Fatalf("level %d: %d checked, %d proven\n%s", level, checked, known, prog.Dump())
		}
	}
}
