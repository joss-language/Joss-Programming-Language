package native

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

// BackendKind define los tipos de backend nativo soportados.
type BackendKind string

const (
	BackendAuto       BackendKind = "auto"
	BackendNative     BackendKind = "native"
	BackendStandalone BackendKind = "standalone"
)

// BuildOptions configura la compilación nativa desde Joss Native IR.
type BuildOptions struct {
	Target        Target
	Backend       BackendKind
	OutputPath    string
	Trace         bool
	TraceDir      string
	RuntimeSource string
	Verbose       bool
	Debug         bool
	FastJIT       bool
	Release       bool
	GUI           bool
	SeedTables    map[string][]map[string]string
	StaticLibs    []string
	ProjectDir    string
}

// Legacy C11 web runtime selector removed in Fase 9: HTTP/WS/Cache execute on BackendNative.

// BuildResult contiene la información del ejecutable generado y artefactos de trace.
type BuildResult struct {
	Target          Target
	BackendUsed     BackendKind
	IsBootstrap     bool
	NeedsHostBridge bool
	ToolchainNotice string
	OutputPath      string
	ExecutableSize  int64
	IRDumpPath      string
	ASMPath         string
	BootstrapPath   string
}

// InMemoryExecutable is code emitted for direct execution by the current host.
// A target backend may reject this sink until its executable-memory ABI exists.
type InMemoryExecutable interface {
	Execute() (int, error)
	Free() error
}

// NativeCodeEmitter is the shared backend contract for file and memory sinks.
// Target-specific implementations own only ISA, ABI, and executable-format
// details; lowering and verification happen before this boundary.
type NativeCodeEmitter interface {
	Compile(prog *ir.Program) ([]byte, string, error)
	CompileInMemory(prog *ir.Program) (InMemoryExecutable, error)
	NeedsHostBridge() bool
	SetSeedTables(tables map[string][]map[string]string)
}

// SelectCodeEmitter devuelve el generador nativo correspondiente a la arquitectura objetivo.
func SelectCodeEmitter(target Target, guiMode bool) NativeCodeEmitter {
	resolved, _, err := ResolveBuildTarget(target)
	if err != nil {
		if target.OS == "" && target.Arch == "" {
			target = HostTarget()
		}
		return &unsupportedCodeEmitter{target: target}
	}
	target = resolved
	if target.Arch == "arm64" || target.Arch == "amd64" {
		return NewJossNativeBackend(target, guiMode)
	}
	return &unsupportedCodeEmitter{target: target}
}

// unsupportedCodeEmitter prevents an unknown target from accidentally using
// the AMD64 emitter through SelectCodeEmitter's default branch.
type unsupportedCodeEmitter struct{ target Target }

func (e *unsupportedCodeEmitter) Compile(_ *ir.Program) ([]byte, string, error) {
	return nil, "", fmt.Errorf("JOSS-NATIVE-001: target no soportado %s (emisores disponibles: amd64, arm64)", e.target)
}

func (e *unsupportedCodeEmitter) CompileInMemory(_ *ir.Program) (InMemoryExecutable, error) {
	return nil, fmt.Errorf("JIT nativo: target no soportado %s (emisores disponibles: amd64, arm64)", e.target)
}

func (e *unsupportedCodeEmitter) NeedsHostBridge() bool                        { return false }
func (e *unsupportedCodeEmitter) SetSeedTables(map[string][]map[string]string) {}

// The listing, standalone API and CLI use the same target and seed tables.
func emitterForBuild(opts BuildOptions) NativeCodeEmitter {
	emitter := SelectCodeEmitter(opts.Target, opts.GUI)
	if native, ok := emitter.(*JossNativeBackend); ok {
		native.executableOnly = !opts.Trace
	}
	if len(opts.SeedTables) > 0 {
		emitter.SetSeedTables(opts.SeedTables)
	}
	return emitter
}

// BuildProgram compila un ir.Program directamente a código máquina nativo (PE32+ / ELF64)
// sin invocar compiladores externos (sin Go, sin GCC, sin Clang, sin MSVC).
func BuildProgram(prog *ir.Program, opts BuildOptions) (*BuildResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("build native: programa IR nulo")
	}

	// 1. Verificación de la IR (si aún no fue verificada por el pipeline)
	if !prog.Verified {
		verifier := ir.NewVerifier()
		if err := verifier.Verify(prog); err != nil {
			return nil, fmt.Errorf("verificación de IR fallida: %w", err)
		}
		prog.Verified = true
	}

	// 2. Resolver target y rutas de salida
	target, _, targetErr := ResolveBuildTarget(opts.Target)
	if targetErr != nil {
		return nil, targetErr
	}
	opts.Target = target

	baseName := prog.Name
	if baseName == "" {
		baseName = "app"
	}

	outExe := opts.OutputPath
	if outExe == "" {
		if target.OS == "windows" {
			outExe = filepath.Join("build", baseName+".exe")
		} else {
			outExe = filepath.Join("build", baseName)
		}
	} else if target.OS == "windows" && !strings.HasSuffix(strings.ToLower(outExe), ".exe") {
		outExe += ".exe"
	}

	traceDir := opts.TraceDir
	if traceDir == "" {
		traceDir = filepath.Dir(outExe)
		if traceDir == "" || traceDir == "." {
			traceDir = "."
		}
	}

	res := &BuildResult{
		Target:     target,
		OutputPath: outExe,
	}

	if baseName == "app" {
		baseName = strings.TrimSuffix(filepath.Base(outExe), filepath.Ext(outExe))
	}

	// 3. Generación y retención de artefactos intermedios si Trace está activo
	if opts.Trace {
		if err := os.MkdirAll(traceDir, 0755); err != nil {
			return nil, fmt.Errorf("no se pudo crear directorio de trace: %w", err)
		}

		// Volcado textual de Joss IR
		irText := prog.Dump()
		irFile := filepath.Join(traceDir, baseName+".ir")
		if err := os.WriteFile(irFile, []byte(irText), 0644); err != nil {
			return nil, fmt.Errorf("no se pudo guardar volcado de IR en trace: %w", err)
		}
		res.IRDumpPath = irFile
	}

	// 4. Selección del backend nativo integrado (x86_64 / AArch64)
	selectedBackend := opts.Backend
	if selectedBackend == "" || selectedBackend == BackendAuto {
		selectedBackend = BackendNative
	}
	res.BackendUsed = selectedBackend

	// 5. Compilación según el backend seleccionado
	switch selectedBackend {
	case BackendNative, BackendStandalone:
		mcBuilder := emitterForBuild(opts)
		binBytes, asmListing, err := mcBuilder.Compile(prog)
		if err != nil {
			return nil, err
		}
		if opts.Trace {
			asmFile := filepath.Join(traceDir, baseName+".asm")
			if err := os.WriteFile(asmFile, []byte(asmListing), 0644); err != nil {
				return nil, fmt.Errorf("no se pudo guardar el listado nativo en %s: %w", asmFile, err)
			}
			res.ASMPath = asmFile
			if selectedBackend == BackendStandalone {
				res.BootstrapPath = asmFile
			}
		}
		if err := os.MkdirAll(filepath.Dir(outExe), 0755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(outExe, binBytes, 0755); err != nil {
			return nil, fmt.Errorf("no se pudo escribir ejecutable nativo %s: %w", outExe, err)
		}

		res.NeedsHostBridge = mcBuilder.NeedsHostBridge()

	default:
		return nil, fmt.Errorf("backend desconocido: %s (opciones válidas: auto, native, standalone)", selectedBackend)
	}

	// 6. Obtener tamaño del ejecutable
	if fi, err := os.Stat(outExe); err == nil {
		res.ExecutableSize = fi.Size()
	}

	return res, nil
}
