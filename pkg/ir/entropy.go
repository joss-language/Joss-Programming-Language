package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

func entropySource(osName string) string { return "<std/sys/entropy." + osName + ".joss>" }

func entropyLibrary(osName string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{entropySource(osName): true}
		env := analyzer.NewEnvironment()
		if osName == "windows" {
			paths["<std/sys/win32.joss>"] = true
		}
		if osName == "linux" {
			paths[posixABISource] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		return prepareEmbeddedUnits("operating system entropy", paths, env, std.GetStdlibUnitsForTarget(osName, "amd64"))
	})
}

var entropyLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"linux":   entropyLibrary("linux"),
	"darwin":  entropyLibrary("darwin"),
	"windows": entropyLibrary("windows"),
}

func LinkEntropy(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := entropyLibraries[osName]
	if prepare == nil || (arch != "amd64" && arch != "arm64") {
		return nil, fmt.Errorf("no entropy ABI for %s/%s", osName, arch)
	}
	return linkRuntimeFunction(prog, "__joss_csprng_fill", entropySource(osName), prepare, TypeI64, TypeI64, TypeI64)
}
