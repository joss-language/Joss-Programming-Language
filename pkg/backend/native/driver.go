package native

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
)

// BackendKind define los tipos de backend nativo soportados.
type BackendKind string

const (
	BackendAuto       BackendKind = "auto"
	BackendNative     BackendKind = "native"
	BackendLLVM       BackendKind = "llvm"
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
	LLVMManifest  *LLVMManifestConfig
}

// programRequiresC11WebRuntime identifies applications lowered with the native
// HTTP dispatcher.  The integrated machine-code emitter intentionally does not
// implement the complete web ABI (sessions, binary responses, Redis and HTTP
// clients); it must therefore never be selected for these programs.  LLVM
// links the canonical C11 runtime that owns that ABI.
func programRequiresC11WebRuntime(prog *ir.Program) bool {
	if prog == nil {
		return false
	}
	if prog.Functions["__joss_http_dispatch"] != nil {
		return true
	}
	for name := range prog.Functions {
		if strings.HasPrefix(name, "__joss_host_Cache_") {
			return true
		}
	}
	return false
}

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
	LLVMPath        string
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
	if target.OS == "" && target.Arch == "" {
		target = HostTarget()
	}
	arch := strings.ToLower(target.Arch)
	switch arch {
	case "aarch64":
		arch = "arm64"
	case "x86_64", "x64":
		arch = "amd64"
	}
	os := strings.ToLower(target.OS)
	switch os {
	case "macos", "mac", "osx":
		os = "darwin"
	case "win":
		os = "windows"
	}
	target = Target{OS: os, Arch: arch}
	archSupported := false
	for _, supportedArch := range SupportedTargets[target.OS] {
		if supportedArch == target.Arch {
			archSupported = true
			break
		}
	}
	if !archSupported {
		return &unsupportedCodeEmitter{target: target}
	}
	if target.Arch == "arm64" {
		return NewARM64Builder(target, guiMode)
	}
	if target.Arch == "amd64" {
		return NewMachineCodeBuilder(target, guiMode)
	}
	return &unsupportedCodeEmitter{target: target}
}

// unsupportedCodeEmitter prevents an unknown target from accidentally using
// the AMD64 emitter through SelectCodeEmitter's default branch.
type unsupportedCodeEmitter struct{ target Target }

func (e *unsupportedCodeEmitter) Compile(_ *ir.Program) ([]byte, string, error) {
	return nil, "", fmt.Errorf("backend nativo: target no soportado %s (emisores disponibles: amd64, arm64)", e.target)
}

func (e *unsupportedCodeEmitter) CompileInMemory(_ *ir.Program) (InMemoryExecutable, error) {
	return nil, fmt.Errorf("JIT nativo: target no soportado %s (emisores disponibles: amd64, arm64)", e.target)
}

func (e *unsupportedCodeEmitter) NeedsHostBridge() bool                        { return false }
func (e *unsupportedCodeEmitter) SetSeedTables(map[string][]map[string]string) {}

// BuildProgram compila un ir.Program directamente a código máquina nativo (PE32+ / ELF64)
// sin invocar compiladores externos (sin Go, sin GCC, sin Clang, sin MSVC).
func BuildProgram(prog *ir.Program, opts BuildOptions) (*BuildResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("build native: programa IR nulo")
	}

	// 1. Verificación de la IR
	verifier := ir.NewVerifier()
	if err := verifier.Verify(prog); err != nil {
		return nil, fmt.Errorf("verificación de IR fallida: %w", err)
	}

	// 2. Resolver target y rutas de salida
	target := opts.Target
	if target.OS == "" {
		target = HostTarget()
	}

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

		// Emisión LLVM IR (.ll) para inspección
		llvmEmitter := NewLLVMEmitter()
		llvmText, err := llvmEmitter.Emit(prog)
		if err == nil {
			llFile := filepath.Join(traceDir, baseName+".ll")
			_ = os.WriteFile(llFile, []byte(llvmText), 0644)
			res.LLVMPath = llFile
		}
	}

	// 4. Selección del backend. Los programas de consola puros conservan el
	// emisor integrado; las aplicaciones HTTP requieren el ABI completo del
	// runtime C11, que sólo implementa BackendLLVM.
	selectedBackend := opts.Backend
	if selectedBackend == "" || selectedBackend == BackendAuto {
		var manifest LLVMManifestConfig
		if opts.LLVMManifest != nil {
			manifest = *opts.LLVMManifest
		} else {
			manifest = LoadLLVMManifestFromDir(opts.ProjectDir)
		}
		needsLLVMBridge, err := ValidateAndResolveLLVMBridge(prog, manifest)
		if err != nil {
			return nil, err
		}
		if needsLLVMBridge {
			if !NewNativeCompiler().HasNativeToolchain() {
				return nil, fmt.Errorf("%s\n\nEl puente LLVM declarado en joss.yaml requiere el toolchain LLVM/Zig de Joss", analyzer.FormatCapabilityError("LLVM extern bridge"))
			}
			selectedBackend = BackendLLVM
		} else if programRequiresC11WebRuntime(prog) {
			if !NewNativeCompiler().HasNativeToolchain() {
				return nil, fmt.Errorf("%s\n\nLa aplicación HTTP requiere BackendLLVM y el runtime C11 nativo; instala o distribuye el toolchain LLVM/Zig de Joss", analyzer.FormatCapabilityError("HTTP runtime C11"))
			}
			selectedBackend = BackendLLVM
		} else {
			selectedBackend = BackendNative
		}
	} else if (selectedBackend == BackendNative || selectedBackend == BackendStandalone) && programRequiresC11WebRuntime(prog) {
		return nil, fmt.Errorf("%s\n\nEl emisor integrado no implementa el ABI web completo. Compila esta aplicación con --backend=llvm", analyzer.FormatCapabilityError("HTTP runtime C11"))
	}
	res.BackendUsed = selectedBackend
	if target.OS == "darwin" && (selectedBackend == BackendNative || selectedBackend == BackendStandalone) && NewNativeCompiler().HasNativeToolchain() {
		if err := validateSharedBackendCapabilities(prog, target, false); err != nil {
			return nil, err
		}
		if opts.Trace {
			mcBuilder := SelectCodeEmitter(target, opts.GUI)
			if len(opts.SeedTables) > 0 {
				mcBuilder.SetSeedTables(opts.SeedTables)
			}
			if _, asmListing, err := mcBuilder.Compile(prog); err == nil {
				asmFile := filepath.Join(traceDir, baseName+".asm")
				_ = os.WriteFile(asmFile, []byte(asmListing), 0644)
				res.ASMPath = asmFile
				if selectedBackend == BackendStandalone {
					res.BootstrapPath = asmFile
				}
			}
		}
		selectedBackend = BackendLLVM
	}

	// 5. Compilación según el backend seleccionado
	switch selectedBackend {
	case BackendNative, BackendStandalone:
		mcBuilder := SelectCodeEmitter(target, opts.GUI)
		if len(opts.SeedTables) > 0 {
			mcBuilder.SetSeedTables(opts.SeedTables)
		}
		binBytes, asmListing, err := mcBuilder.Compile(prog)
		if err != nil {
			return nil, err
		}
		if opts.Trace {
			asmFile := filepath.Join(traceDir, baseName+".asm")
			_ = os.WriteFile(asmFile, []byte(asmListing), 0644)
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

	case BackendLLVM:
		compiler := NewNativeCompiler()
		if !compiler.HasNativeToolchain() {
			return nil, fmt.Errorf("el backend externo 'llvm' no está habilitado sin toolchain externo (clang/gcc); usa el compilador nativo integrado de 'joss build'")
		}
		llvmEmitter := NewLLVMEmitter()
		llvmEmitter.TargetOS = opts.Target.OS
		llvmEmitter.TargetArch = opts.Target.Arch
		llvmIR, err := llvmEmitter.Emit(prog)
		if err != nil {
			return nil, fmt.Errorf("error generando LLVM IR: %w", err)
		}
		if len(prog.ExternLibraries) > 0 {
			seen := make(map[string]bool, len(opts.StaticLibs))
			for _, s := range opts.StaticLibs {
				seen[s] = true
			}
			outDir := filepath.Dir(outExe)
			for _, lib := range prog.ExternLibraries {
				resolved := lib
				if !filepath.IsAbs(lib) {
					if _, err := os.Stat(lib); err != nil && outDir != "" {
						cand := filepath.Join(outDir, lib)
						if _, err := os.Stat(cand); err == nil {
							resolved = cand
						}
					}
				}
				if !seen[resolved] {
					seen[resolved] = true
					opts.StaticLibs = append(opts.StaticLibs, resolved)
				}
			}
		}
		if err := compiler.CompileLLVMWithOptions(llvmIR, outExe, opts); err != nil {
			return nil, err
		}

	default:
		return nil, fmt.Errorf("backend desconocido: %s (opciones válidas: auto, native, standalone, llvm)", selectedBackend)
	}

	// 6. Obtener tamaño del ejecutable
	if fi, err := os.Stat(outExe); err == nil {
		res.ExecutableSize = fi.Size()
	}

	return res, nil
}
