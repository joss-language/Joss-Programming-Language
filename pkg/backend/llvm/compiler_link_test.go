package llvm

import "testing"

func TestRustRuntimeSystemLinkArgsLinuxIncludesUnwind(t *testing.T) {
	args := rustRuntimeSystemLinkArgs("linux", true)
	want := map[string]bool{"-lpthread": false, "-ldl": false, "-lm": false, "-lunwind": false}
	for _, arg := range args {
		if _, ok := want[arg]; ok {
			want[arg] = true
		}
	}
	for arg, found := range want {
		if !found {
			t.Fatalf("Linux Rust runtime link args are missing %s: %v", arg, args)
		}
	}
}

func TestLinuxNativeExecutablesUsePIE(t *testing.T) {
	compileArgs, linkArgs := positionIndependentExecutableArgs("linux")
	if len(compileArgs) != 1 || compileArgs[0] != "-fPIE" {
		t.Fatalf("Linux compile PIE args = %v, want [-fPIE]", compileArgs)
	}
	if len(linkArgs) != 1 || linkArgs[0] != "-pie" {
		t.Fatalf("Linux link PIE args = %v, want [-pie]", linkArgs)
	}
	winCompile, winLink := positionIndependentExecutableArgs("windows")
	if len(winCompile) != 0 || len(winLink) != 0 {
		t.Fatalf("Windows unexpectedly received ELF PIE args: compile=%v link=%v", winCompile, winLink)
	}
}

func TestNativeLinuxSystemLibraryDirsUseHostMultiarch(t *testing.T) {
	dirs := nativeLinuxSystemLibraryDirs("linux", "amd64", "linux", "amd64")
	if len(dirs) == 0 || dirs[0] != "/usr/lib/x86_64-linux-gnu" {
		t.Fatalf("amd64 Linux library dirs = %v", dirs)
	}
	armDirs := nativeLinuxSystemLibraryDirs("linux", "arm64", "linux", "arm64")
	if len(armDirs) == 0 || armDirs[0] != "/usr/lib/aarch64-linux-gnu" {
		t.Fatalf("arm64 Linux library dirs = %v", armDirs)
	}
	if dirs := nativeLinuxSystemLibraryDirs("linux", "arm64", "linux", "amd64"); len(dirs) != 0 {
		t.Fatalf("cross target unexpectedly used host library dirs: %v", dirs)
	}
}

func TestNativeLinuxSystemIncludeDirsUseHostMultiarch(t *testing.T) {
	dirs := nativeLinuxSystemIncludeDirs("linux", "amd64", "linux", "amd64")
	if len(dirs) != 3 || dirs[1] != "/usr/include" || dirs[2] != "/usr/include/x86_64-linux-gnu" {
		t.Fatalf("amd64 Linux include dirs = %v", dirs)
	}
	if dirs := nativeLinuxSystemIncludeDirs("linux", "arm64", "linux", "amd64"); len(dirs) != 0 {
		t.Fatalf("cross target unexpectedly used host include dirs: %v", dirs)
	}
}
