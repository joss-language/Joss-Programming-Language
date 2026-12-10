//go:build !joss_legacy_cabi || !(amd64 || arm64) || !(darwin || freebsd || linux || netbsd || windows) || android || ios

package core

import "fmt"

func loadNativeDriver(name, libraryPath string) (*NativeDriverDefinition, error) {
	return nil, fmt.Errorf("los drivers C ABI v1 requieren una plataforma compatible y una compilación Go con -tags joss_legacy_cabi")
}

func unloadNativeDriverHandle(handle uintptr) error {
	return nil
}
