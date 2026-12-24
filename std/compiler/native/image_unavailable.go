//go:build jossbootstrap || (!linux && !darwin && !windows) || (!amd64 && !arm64)

package nativeleaf

// The external bootstrap must build even when the image directory is absent.
var hostManifest, hostImage []byte
