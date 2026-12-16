// Command nativeinventory records production emission paths without loading the
// host-specific package graph. Run at the repository root, or use --check in CI.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const manifest = "migration/native-inventory.json"

type variant struct {
	Binding   string         `json:"binding,omitempty"`
	Source    string         `json:"source"`
	Platform  string         `json:"platform"`
	Mode      string         `json:"mode"`
	Calls     []string       `json:"calls,omitempty"`
	Labels    []string       `json:"labels,omitempty"`
	Refs      []string       `json:"references,omitempty"`
	Dynamic   []string       `json:"dynamic,omitempty"`
	Emission  map[string]int `json:"emission,omitempty"`
	Selection map[string]int `json:"go_selection,omitempty"`
	ABI       string         `json:"abi,omitempty"`
	Library   string         `json:"library,omitempty"`
}
type operation struct {
	Family   string     `json:"family"`
	Status   string     `json:"status"`
	Evidence []string   `json:"evidence,omitempty"`
	Callers  []string   `json:"callers,omitempty"`
	Owners   []string   `json:"joss_owners,omitempty"`
	Variants []*variant `json:"variants,omitempty"`
}
type family struct {
	Category    string `json:"category"`
	Phase       string `json:"phase"`
	Destination string `json:"destination"`
	Contract    string `json:"contract"`
	Test        string `json:"test"`
}
type inventory struct {
	Privileges map[string]map[string]int `json:"privileges"`
	Schema     int                       `json:"schema"`
	Reference  json.RawMessage           `json:"reference"`
	Families   map[string]family         `json:"families"`
	Operations map[string]*operation     `json:"operations"`
}

func (inv *inventory) recordPrivilege(kind, source string) {
	if inv.Privileges == nil {
		inv.Privileges = map[string]map[string]int{}
	}
	if inv.Privileges[kind] == nil {
		inv.Privileges[kind] = map[string]int{}
	}
	inv.Privileges[kind][source]++
}

type review struct {
	Family   string   `json:"family"`
	Status   string   `json:"status"`
	Evidence []string `json:"evidence"`
}

// A family is an acceptance contract shared by all its operations. Its test
// identifies a starting point for validation, never an execution attestation.
var families = map[string]family{
	"server":       {"service", "3.5", "std/http", "Server::start dispatches to HttpServer::start with isolated request state", "TestNativeWebApp_TutorialWeb_LiveHTTP"},
	"socket":       {"primitive", "3.5", "std/net", "Bind the requested address, preserve partial I/O progress and propagate cancellation", "TestNativeSocketListenHonorsIPv4Host"},
	"websocket":    {"service", "3.5", "std/websocket", "Transfer the upgraded socket once and preserve frame and callback order", "TestNative_WebSocketRFC6455AndCronParity"},
	"byte":         {"primitive", "3.3", "std/mem", "Distinguish byte offsets from characters and preserve embedded zeros and internal sentinels", "TestDifferential_PureJossJSONDecoder"},
	"memory":       {"primitive", "3.2", "std/mem", "Preserve ownership, bounds and live roots across allocation and collection", "TestNative_RuntimeGCCollectsWithPublishedWorkerRoots"},
	"tasks":        {"service", "3.5", "std/system", "Preserve task context, cancellation and result lifetime", "TestNative_ParallelAsyncAwaitMatchesReference"},
	"values":       {"semantics", "3.4", "std/mem", "Preserve value tags, conversions, comparisons and visible output", "TestPhase0_MixedLargeIntegerAndTypesDifferentialParity"},
	"database":     {"service", "3.5", "std/database", "Preserve database dispatch, bindings and native CRUD effects", "TestJITAndAOTSharePureJossGranDBStructureValidation"},
	"system":       {"primitive", "3.5", "std/sys", "Return platform results and errors through the common Joss policy", "TestNative_UnixProcessEnvironmentParity"},
	"jit":          {"ABI", "5.2", "std/compiler/native/image", "Publish executable text separately from writable data and release it once", "TestJITImageKeepsWritableDataAfterFinalizingText"},
	"extern":       {"ABI", "5.2", "std/compiler/native/abi", "Respect the declared external signature and target calling convention", "TestAAPCS64ExternClassifiesRegistersAndSpillsOverflowArgs"},
	"image":        {"format", "5.2", "std/compiler/native/formats", "Preserve the target image format, relocations, imports and entry point", "TestVerification_TraceArtifactsAndCleanExecution"},
	"instructions": {"ISA", "5.1", "std/compiler/native/isa", "Select valid encodings and resolve registers, branch ranges and stack offsets", "TestARM64_ArithmeticAndFunctions"},
	"ir":           {"semantics", "5.1", "std/compiler/lower.joss", "Lower resolved calls and synthetic symbols using the shared verified program", "TestArchitecture_SemanticIntegrityAndSharedPreparedProgramReuse"},
	"driver":       {"ABI", "5.2", "std/compiler/native", "Select a supported destination and report unsupported targets explicitly", "TestSelectCodeEmitterRejectsUnsupportedArchitecture"},
}

func classify(name string) string {
	s := strings.ToLower(strings.TrimPrefix(name, "native:Builder."))
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(s, word) {
				return true
			}
		}
		return false
	}
	switch {
	case strings.HasPrefix(name, "extern:"):
		return "extern"
	case strings.HasPrefix(name, "joss:"):
		return "driver"
	case has("joss_ws_", "websocket"):
		return "websocket"
	case has("stringbyteat", "string_byte_at"):
		return "byte"
	case has("socket", "tls", "tcp", "dns", "winsock"):
		return "socket"
	case has("http", "server", "router", "request", "session", "middleware", "csrf"):
		return "server"
	case has("sqlite", "grandb", "database", "_db_", "postgres", "mysql"):
		return "database"
	case has("jit", "hostbridge", "inmemory"):
		return "jit"
	case has("extern", "import", "callee", "argument", "frame", "prolog", "epilog", "callwithargs", "callindirect", "iat", "contextswitch"):
		return "extern"
	case has("reloc", "elf", "pe32", "macho", "image", "linker", "patch", "peemitter", "pesection", "preparepe", "adhocsignature"):
		return "image"
	case has("memory", "arena", "allocation", "allocpage", "buffer", "raw_", "gc", "allocraw", "heap"):
		return "memory"
	case has("task", "concurrent", "async", "channel", "timer", "future", "sched", "thread", "worker", "cancel", "atomic"):
		return "tasks"
	case has("process", "file", "clock", "timezone", "syscall", "windows", "stream", "environment", "nativetime", "desktop", "storage", "envlookup", "iopoll", "libraryresolver", "utcoffset"):
		return "system"
	case has("string", "print", "array", "object", "value", "map", "panic", "truth", "box", "typecheck", "intval", "floatval", "builtin", "exception"):
		return "values"
	case strings.HasPrefix(name, "ir:"):
		return "ir"

	case strings.HasPrefix(name, "symbol:"):
		return "system"
	case has("emitter", "target", "compile", "build", "driver", "capabilit", "standalone", "hostservice", "programuses", "entrypoint", "hasprogram", "productshim", "primitivemethod", "programcalls"):
		return "driver"
	default:
		return "instructions"
	}
}
func (inv *inventory) add(id string, v *variant) {
	op := inv.Operations[id]
	if op == nil {
		op = &operation{Family: classify(id), Status: "pending"}
		inv.Operations[id] = op
	}
	op.Variants = append(op.Variants, v)
}

func sorted(a []string) []string {
	sort.Strings(a)
	r := a[:0]
	for _, v := range a {
		if v != "" && (len(r) == 0 || r[len(r)-1] != v) {
			r = append(r, v)
		}
	}
	return r
}

func (inv *inventory) resolve(owners, uses map[string][]string, decisions map[string]review) error {
	inv.indexSymbols(owners)
	// Migrated labels lose their native definition. Keep their explicit
	// Joss owners visible even after the last native reference disappears.
	for id, d := range decisions {
		symbol, ok := strings.CutPrefix(id, "symbol:")
		if !ok || d.Status == "retired" || inv.Operations[id] != nil {
			continue
		}
		for _, src := range owners[symbol] {
			inv.add(id, &variant{Source: src, Platform: platform(strings.Split(src, ":")[0], ""), Mode: "JIT+AOT", Labels: []string{symbol}})
		}
	}
	for id, op := range inv.Operations {
		sort.Slice(op.Variants, func(i, j int) bool {
			a, b := op.Variants[i], op.Variants[j]
			if a.Source == b.Source {
				return a.Platform < b.Platform
			}
			return a.Source < b.Source
		})
		for _, v := range op.Variants {
			deps := v.Calls[:0]
			for _, name := range v.Calls {
				if decisions[name].Status == "retired" {
					return fmt.Errorf("%s depends on retired %s", id, name)
				}
				if inv.Operations[name] != nil {
					deps = append(deps, name)
				}
			}
			v.Calls = sorted(deps)
			v.Labels = sorted(v.Labels)
			v.Refs = sorted(v.Refs)
			v.Dynamic = sorted(v.Dynamic)
			for _, name := range v.Labels {
				name = strings.TrimPrefix(name, "fn_")
				if v.Binding == "" {
					op.Owners = append(op.Owners, owners[name]...)
				}
				op.Callers = append(op.Callers, uses[name]...)
			}
			for _, callee := range v.Calls {
				if dest := inv.Operations[callee]; dest != nil {
					dest.Callers = append(dest.Callers, id)
				}
			}
			for _, symbol := range v.Refs {
				if dest := inv.Operations["symbol:"+strings.TrimPrefix(symbol, "fn_")]; dest != nil {
					dest.Callers = append(dest.Callers, id)
				}
			}
		}
	}
	for id, op := range inv.Operations {
		op.Callers = sorted(op.Callers)
		op.Owners = sorted(op.Owners)
		if len(op.Owners) > 0 {
			op.Status = "partial"
		}
		if _, ok := families[op.Family]; !ok {
			return fmt.Errorf("unclassified %s", id)
		}
	}
	// Retired symbols are explicit tombstones. Regeneration cannot bless their
	// reintroduction, even if the old symbol exists only as a call target.
	for id, d := range decisions {
		if _, ok := families[d.Family]; !ok || len(d.Evidence) == 0 {
			return fmt.Errorf("missing classification or evidence for %s", id)
		}
		op := inv.Operations[id]
		switch d.Status {
		case "retired":
			if op != nil {
				return fmt.Errorf("retired declaration restored: %s", id)
			}
			if symbol, isSymbol := strings.CutPrefix(id, "symbol:"); isSymbol && len(uses[symbol]) > 0 {
				return fmt.Errorf("Joss calls retired %s", id)
			}
			for from, item := range inv.Operations {
				for _, v := range item.Variants {
					for _, ref := range v.Refs {
						if "symbol:"+strings.TrimPrefix(ref, "fn_") == id {
							return fmt.Errorf("%s uses retired %s", from, id)
						}
					}
				}
			}
			op = &operation{}
			inv.Operations[id] = op
		case "verified", "partial", "migrated":
			if op == nil {
				return fmt.Errorf("missing reviewed operation %s", id)
			}
		default:
			return fmt.Errorf("unknown state for %s", id)
		}
		op.Family, op.Status, op.Evidence = d.Family, d.Status, d.Evidence
	}
	return nil
}

// A normal regeneration cannot silently approve new handwritten emission
// or leave an allowance for an emitter that has already been removed.
func (inv *inventory) checkEmission(limits map[string]map[string]int) error {
	for _, op := range inv.Operations {
		for _, v := range op.Variants {
			if len(v.Emission) == 0 {
				continue
			}
			if !maps.Equal(v.Emission, limits[v.Source]) {
				return fmt.Errorf("review emission in %s: tracked %v, found %v", v.Source, limits[v.Source], v.Emission)
			}
			delete(limits, v.Source)
		}
	}
	for source := range limits {
		return fmt.Errorf("remove stale manual emission allowance for %s", source)
	}
	return nil
}

func generate() ([]byte, error) {
	reference, err := os.ReadFile("migration/native-reference.json")
	if err != nil {
		return nil, err
	}
	var ref struct{ Probe struct{ Path, SHA256 string } }
	if err := json.Unmarshal(reference, &ref); err != nil {
		return nil, err
	}
	probe, err := os.ReadFile(ref.Probe.Path)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(probe)) != ref.Probe.SHA256 {
		return nil, fmt.Errorf("reference input changed: %s", ref.Probe.Path)
	}
	allow, err := os.ReadFile("migration/native-emission-limits.json")
	if err != nil {
		return nil, err
	}
	var limits map[string]map[string]int
	if err := json.Unmarshal(allow, &limits); err != nil {
		return nil, err
	}
	data, err := os.ReadFile("migration/native-review.json")
	if err != nil {
		return nil, err
	}
	var decisions map[string]review
	if err = json.Unmarshal(data, &decisions); err != nil {
		return nil, err
	}
	inv := inventory{Schema: 1, Reference: reference, Families: families, Operations: map[string]*operation{}}
	owners, uses := map[string][]string{}, map[string][]string{}
	for _, dir := range []string{"pkg", "cmd", "std"} {
		err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_test.joss") {
				return nil
			}
			path = filepath.ToSlash(path)
			switch filepath.Ext(path) {
			case ".go":
				if dir != "std" {
					return inv.scanGo(filepath.Dir(path), path)
				}
			case ".joss":
				if dir == "std" {
					return inv.scanStd(path, owners, uses)
				}
			case ".s", ".S", ".asm":
				return inv.scanAssembly(path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if err = inv.checkEmission(limits); err != nil {
		return nil, err
	}
	if err = inv.scanBindings(owners); err != nil {
		return nil, err
	}
	if err = inv.resolve(owners, uses, decisions); err != nil {
		return nil, err
	}
	return json.MarshalIndent(inv, "", "  ")
}
func run(check bool) error {
	data, err := generate()
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if check {
		disk, err := os.ReadFile(manifest)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, disk) {
			return fmt.Errorf("%s is stale. Review changes and run go run ./tools/nativeinventory", manifest)
		}
		return nil
	}
	return os.WriteFile(manifest, data, 0644)
}
func main() {
	check := flag.Bool("check", false, "verify checked-in migration outputs without writing")
	matrix := flag.Bool("matrix", false, "generate or verify migration/MIGRATION_MATRIX.md")
	flag.Parse()
	var err error
	if *matrix {
		err = runMatrix(*check)
	} else {
		err = run(*check)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
