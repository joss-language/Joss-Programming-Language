package native

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

// LLVMManifestConfig describes the optional LLVM bridge and external library
// allowlist declared in a project's joss.yaml.
type LLVMManifestConfig struct {
	Enabled   bool
	Libraries []string
}

// ParseLLVMManifest parses `llvm: true/false` and `libraries:` / `native_libs:`
// from a joss.yaml manifest (supports both top-level and under `build:`).
func ParseLLVMManifest(yamlContent string) LLVMManifestConfig {
	cfg := LLVMManifestConfig{}
	if strings.TrimSpace(yamlContent) == "" {
		return cfg
	}
	lines := strings.Split(strings.ReplaceAll(yamlContent, "\r\n", "\n"), "\n")
	inBuild := false
	activeList := ""
	seenLib := make(map[string]bool)

	addLib := func(raw string) {
		item := strings.Trim(strings.TrimSpace(raw), "\"'")
		if item == "" || seenLib[item] {
			return
		}
		seenLib[item] = true
		cfg.Libraries = append(cfg.Libraries, item)
	}

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if indent == 0 {
			inBuild = (trimmed == "build:")
			activeList = ""
		}

		if activeList != "" {
			if strings.HasPrefix(trimmed, "- ") {
				addLib(strings.TrimPrefix(trimmed, "- "))
				continue
			}
			if indent == 0 || strings.Contains(trimmed, ":") {
				activeList = ""
			}
		}

		if key, val, ok := strings.Cut(trimmed, ":"); ok {
			k := strings.TrimSpace(key)
			v := strings.TrimSpace(val)
			if k == "llvm" && (indent == 0 || inBuild) {
				lower := strings.ToLower(strings.Trim(v, "\"'"))
				cfg.Enabled = (lower == "true" || lower == "1" || lower == "yes")
			} else if (k == "libraries" || k == "native_libs") && (indent == 0 || inBuild) {
				if v == "" {
					activeList = k
				} else if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
					inner := strings.TrimSuffix(strings.TrimPrefix(v, "["), "]")
					for _, part := range strings.Split(inner, ",") {
						addLib(part)
					}
				} else {
					addLib(v)
				}
			}
		}
	}
	return cfg
}

// LoadLLVMManifestFromDir reads joss.yaml from dir (or current working directory if empty).
func LoadLLVMManifestFromDir(dir string) LLVMManifestConfig {
	path := "joss.yaml"
	if strings.TrimSpace(dir) != "" {
		path = filepath.Join(dir, "joss.yaml")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return LLVMManifestConfig{}
	}
	return ParseLLVMManifest(string(data))
}

// IsCoreOSLibrary reports whether lib is a standard OS DLL / system library
// handled directly by Joss Native + extern without needing LLVM.
func IsCoreOSLibrary(lib string) bool {
	norm := strings.ToLower(strings.TrimSpace(lib))
	switch norm {
	case "", "c", "libc",
		"kernel32", "kernel32.dll",
		"ws2_32", "ws2_32.dll",
		"bcrypt", "bcrypt.dll",
		"crypt32", "crypt32.dll",
		"user32", "user32.dll",
		"gdi32", "gdi32.dll",
		"advapi32", "advapi32.dll",
		"shell32", "shell32.dll",
		"ole32", "ole32.dll",
		"ucrtbase", "ucrtbase.dll",
		"msvcrt", "msvcrt.dll",
		"sqlite3", "sqlite3.dll", "winsqlite3", "winsqlite3.dll",
		"libsqlite3", "libsqlite3.so.0", "libsqlite3.dylib",
		"winhttp", "winhttp.dll",
		"libsystem.b.dylib", "libsystem.dylib", "libc.so.6":
		return true
	}
	return false
}

// ValidateAndResolveLLVMBridge inspects extern libraries used by prog against
// joss.yaml. Standard OS libraries run on Joss Native without LLVM; third-party
// external libraries require explicit `llvm: true` and declaration in `libraries:`.
func ValidateAndResolveLLVMBridge(prog *ir.Program, manifest LLVMManifestConfig) (bool, error) {
	if prog == nil {
		return false, nil
	}
	nonCoreSet := make(map[string]bool)
	addIfNonCore := func(lib string) {
		trimmed := strings.TrimSpace(lib)
		if trimmed == "" || IsCoreOSLibrary(trimmed) {
			return
		}
		nonCoreSet[trimmed] = true
	}

	for _, lib := range prog.ExternLibraries {
		addIfNonCore(lib)
	}
	for _, fn := range prog.Functions {
		for _, bb := range fn.Blocks {
			for _, inst := range bb.Instructions {
				if ext, ok := inst.(*ir.ExternCallInst); ok {
					addIfNonCore(ext.LibraryPath)
				}
			}
		}
	}

	if len(nonCoreSet) == 0 {
		return false, nil
	}

	nonCoreLibs := make([]string, 0, len(nonCoreSet))
	for lib := range nonCoreSet {
		nonCoreLibs = append(nonCoreLibs, lib)
	}
	sort.Strings(nonCoreLibs)

	if !manifest.Enabled {
		return false, fmt.Errorf("[JOSS-LLVM-001] La librería externa %q requiere declarar 'llvm: true' y 'libraries: [%s]' en joss.yaml. Los autoimports son exclusivos del lenguaje Joss.", nonCoreLibs[0], nonCoreLibs[0])
	}

	allowed := make(map[string]bool, len(manifest.Libraries)*2)
	for _, declared := range manifest.Libraries {
		norm := strings.ToLower(strings.TrimSpace(declared))
		if norm == "" {
			continue
		}
		allowed[norm] = true
		allowed[strings.ToLower(filepath.Base(norm))] = true
	}

	for _, lib := range nonCoreLibs {
		norm := strings.ToLower(lib)
		base := strings.ToLower(filepath.Base(lib))
		if !allowed[norm] && !allowed[base] {
			return false, fmt.Errorf("[JOSS-EXTERN-001] La librería externa %q usada en 'extern' no está declarada en joss.yaml bajo 'libraries:'. Declárala explícitamente para habilitar el puente LLVM.", lib)
		}
	}

	return true, nil
}
