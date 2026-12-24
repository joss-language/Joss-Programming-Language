//go:build !jossbootstrap && windows && amd64

package nativeleaf

import _ "embed"

//go:embed images/manifest.json
var hostManifest []byte

//go:embed images/windows_amd64.jbc1.z
var hostImage []byte
