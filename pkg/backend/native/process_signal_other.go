//go:build !linux

package native

func maskJITChildSignal() (uintptr, func(), error) {
	return 0, func() {}, nil
}
