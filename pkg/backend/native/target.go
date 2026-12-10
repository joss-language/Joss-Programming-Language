package native

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
)

// Target define la plataforma y arquitectura destino de compilación.
type Target struct {
	OS   string
	Arch string
}

func (t Target) String() string {
	if t.OS == "" && t.Arch == "" {
		return HostTarget().String()
	}
	return t.OS + "/" + t.Arch
}

func (t Target) DashString() string {
	if t.OS == "" && t.Arch == "" {
		return HostTarget().DashString()
	}
	return t.OS + "-" + t.Arch
}

// HostTarget devuelve el target de la máquina actual que ejecuta el compilador.
func HostTarget() Target {
	return Target{
		OS:   runtime.GOOS,
		Arch: runtime.GOARCH,
	}
}

// SupportLevel distinguishes artifact emission from execution proven on real
// hardware. A target must never be promoted by a cross-compilation-only test.
type SupportLevel string

const (
	SupportUnsupported    SupportLevel = "unsupported"
	SupportEmitOnly       SupportLevel = "emit-only"
	SupportCoreVerified   SupportLevel = "core-verified"
	SupportStdlibVerified SupportLevel = "stdlib-verified"
)

// TargetCapabilities is the canonical support record consumed by the CLI,
// emitter selection and CI. Services contains only capabilities verified for
// the whole target, not features that merely happen to emit machine code.
type TargetCapabilities struct {
	Target           Target       `json:"target"`
	Level            SupportLevel `json:"level"`
	Format           string       `json:"format"`
	ABI              string       `json:"abi"`
	AOT              bool         `json:"aot"`
	JIT              bool         `json:"jit"`
	ExecutableOnHost bool         `json:"executable_on_host"`
	Services         []string     `json:"services"`
	Reasons          []string     `json:"reasons,omitempty"`
}

// CoreVerified reports whether binaries for the target have passed execution
// probes on real hardware. Format emission alone is deliberately insufficient.
func (c TargetCapabilities) CoreVerified() bool {
	return c.Level == SupportCoreVerified || c.Level == SupportStdlibVerified
}

var targetCapabilityRegistry = map[string]TargetCapabilities{
	"windows-amd64": {
		Target: Target{OS: "windows", Arch: "amd64"}, Level: SupportCoreVerified,
		Format: "PE32+", ABI: "Win64 AMD64", AOT: true, JIT: true,
		Services: []string{"console", "files", "sockets"},
		Reasons:  []string{"stdlib and native memory lifecycle are not yet verified as a complete target"},
	},
	"windows-arm64": {
		Target: Target{OS: "windows", Arch: "arm64"}, Level: SupportEmitOnly,
		Format: "PE32+", ABI: "Windows AArch64", AOT: true,
		Services: []string{"console", "files", "memory", "sockets"},
		Reasons:  []string{"core Win32 and Winsock imports, including resolver/connect, are emitted but require real Windows ARM64 execution"},
	},
	"linux-amd64": {
		Target: Target{OS: "linux", Arch: "amd64"}, Level: SupportCoreVerified,
		Format: "ELF64", ABI: "System V AMD64", AOT: true, JIT: true,
		Services: []string{"console", "files", "sockets"},
		Reasons:  []string{"OS-neutral HTTP, crypto and native memory lifecycle are not yet verified"},
	},
	"linux-arm64": {
		Target: Target{OS: "linux", Arch: "arm64"}, Level: SupportEmitOnly,
		Format: "ELF64", ABI: "AAPCS64", AOT: true, JIT: true,
		Services: []string{"console", "files", "memory", "sockets"},
		Reasons:  []string{"core Linux syscalls and libc resolver binding are emitted; awaiting execution and memory verification on real Linux ARM64 hardware"},
	},
	"darwin-amd64": {
		Target: Target{OS: "darwin", Arch: "amd64"}, Level: SupportEmitOnly,
		Format: "Mach-O 64", ABI: "System V AMD64", AOT: true, JIT: true,
		Services: []string{"console", "files", "memory", "sockets", "extern-ffi"},
		Reasons:  []string{"Darwin sockets, dyld extern binding, and ad-hoc signing are emitted but require real macOS Intel execution"},
	},
	"darwin-arm64": {
		Target: Target{OS: "darwin", Arch: "arm64"}, Level: SupportEmitOnly,
		Format: "Mach-O 64", ABI: "AAPCS64", AOT: true, JIT: true,
		Services: []string{"console", "files", "memory", "sockets", "extern-ffi"},
		Reasons:  []string{"Darwin sockets, dyld extern binding, PIE relocations, and ad-hoc signing are emitted but require real Apple Silicon execution"},
	},
	"android-arm64": {
		Target: Target{OS: "android", Arch: "arm64"}, Level: SupportEmitOnly,
		Format: "ELF64", ABI: "AAPCS64 Android", AOT: true,
		Services: []string{"console", "files", "memory", "sockets"},
		Reasons:  []string{"Linux-compatible core syscalls and Android libc resolver binding are emitted; awaiting execution on real Android ARM64 hardware"},
	},
}

// LookupTargetCapabilities returns an immutable copy of the canonical record.
func LookupTargetCapabilities(target Target) (TargetCapabilities, bool) {
	normalized := normalizeTarget(target)
	capability, ok := targetCapabilityRegistry[normalized.DashString()]
	if !ok {
		return TargetCapabilities{Target: normalized, Level: SupportUnsupported}, false
	}
	capability.ExecutableOnHost = normalized == normalizeTarget(HostTarget()) && capability.CoreVerified()
	capability.Services = append([]string(nil), capability.Services...)
	capability.Reasons = append([]string(nil), capability.Reasons...)
	return capability, true
}

// ResolveBuildTarget normalizes aliases and rejects targets absent from the
// canonical capability registry. All build backends call this before creating
// artifacts so the CLI, integrated emitter and LLVM bridge cannot disagree.
func ResolveBuildTarget(target Target) (Target, TargetCapabilities, error) {
	if target.OS == "" && target.Arch == "" {
		target = HostTarget()
	}
	normalized := normalizeTarget(target)
	capability, ok := LookupTargetCapabilities(normalized)
	if !ok || !capability.AOT {
		return normalized, capability, fmt.Errorf("JOSS-NATIVE-001: target no soportado %s", normalized.String())
	}
	return normalized, capability, nil
}

// KnownTargetCapabilities returns all targets in stable OS/architecture order.
func KnownTargetCapabilities() []TargetCapabilities {
	keys := make([]string, 0, len(targetCapabilityRegistry))
	for key := range targetCapabilityRegistry {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]TargetCapabilities, 0, len(keys))
	for _, key := range keys {
		capability, _ := LookupTargetCapabilities(targetCapabilityRegistry[key].Target)
		result = append(result, capability)
	}
	return result
}

func normalizeTarget(target Target) Target {
	osName := strings.ToLower(strings.TrimSpace(target.OS))
	archName := strings.ToLower(strings.TrimSpace(target.Arch))
	switch osName {
	case "macos", "mac", "osx":
		osName = "darwin"
	case "win":
		osName = "windows"
	}
	switch archName {
	case "x86_64", "x64", "amd69":
		archName = "amd64"
	case "aarch64", "arm69":
		archName = "arm64"
	}
	return Target{OS: osName, Arch: archName}
}

// ParseTarget valida y normaliza un objetivo de compilación (ej. "windows-amd64", "linux-arm64", "linux", "macos").
func ParseTarget(s string) (Target, error) {
	if s == "" {
		return HostTarget(), nil
	}
	s = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(s, "/", "-")))
	switch s {
	case "windows", "win":
		return Target{OS: "windows", Arch: "amd64"}, nil
	case "linux":
		return Target{OS: "linux", Arch: "amd64"}, nil
	case "darwin", "macos", "mac", "osx":
		return Target{OS: "darwin", Arch: "arm64"}, nil
	case "android", "termux":
		return Target{OS: "android", Arch: "arm64"}, nil
	}
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return Target{}, fmt.Errorf("formato de target inválido '%s'. Debe ser <os>-<arch> (ej. windows-amd64, linux-amd64, linux-arm64, darwin-arm64)", s)
	}

	osName := strings.ToLower(parts[0])
	if osName == "macos" || osName == "mac" || osName == "osx" {
		osName = "darwin"
	} else if osName == "win" {
		osName = "windows"
	}
	target := normalizeTarget(Target{OS: osName, Arch: parts[1]})
	if _, ok := LookupTargetCapabilities(target); !ok {
		knownOS := false
		var archs []string
		for _, capability := range targetCapabilityRegistry {
			if capability.Target.OS == target.OS {
				knownOS = true
				archs = append(archs, capability.Target.Arch)
			}
		}
		if knownOS {
			sort.Strings(archs)
			return Target{}, fmt.Errorf("arquitectura '%s' no soportada para %s. Opciones soportadas: %s", target.Arch, target.OS, strings.Join(archs, ", "))
		}
		return Target{}, fmt.Errorf("sistema operativo '%s' no soportado para compilación nativa en Joss", osName)
	}
	return target, nil
}
