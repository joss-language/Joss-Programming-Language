package native

// SupportsNativeTarget returns true if the integrated native code generator supports the target OS/Arch.
func SupportsNativeTarget(t Target) bool {
	if t.OS == "" && t.Arch == "" {
		t = HostTarget()
	}
	capability, ok := LookupTargetCapabilities(t)
	return ok && capability.AOT
}

// isSupportedHostService reports host-service calls with a concrete AOT implementation.
func isSupportedHostService(target Target, className, methodName string) bool {
	if className != "Socket" {
		return false
	}
	switch methodName {
	case "tcp", "tls":
		if target.Arch == "amd64" {
			return target.OS == "windows" || target.OS == "linux" || target.OS == "darwin"
		}
		return target.Arch == "arm64" && (target.OS == "windows" || target.OS == "linux" || target.OS == "darwin" || target.OS == "android")
	case "listen", "accept", "close":
	default:
		return false
	}
	// Socket intrinsics use Winsock on Windows and platform syscalls/libc on Unix.
	switch target.Arch {
	case "amd64":
		return target.OS == "windows" || target.OS == "linux" || target.OS == "android" || target.OS == "darwin"
	case "arm64":
		return target.OS == "windows" || target.OS == "linux" || target.OS == "android" || target.OS == "darwin"
	default:
		return false
	}
}

func normalizeMachODylib(library string) string {
	if library == "" || library == "c" || library == "libc" || library == "libSystem" || library == "/usr/lib/libSystem.B.dylib" {
		return "/usr/lib/libSystem.B.dylib"
	}
	if library == "sqlite3" || library == "libsqlite3" {
		return "/usr/lib/libsqlite3.dylib"
	}
	return library
}
