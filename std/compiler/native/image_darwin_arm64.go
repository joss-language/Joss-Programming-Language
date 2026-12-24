//go:build !jossbootstrap && darwin && arm64

package nativeleaf

import _ "embed"

//go:embed images/manifest.json
var hostManifest []byte

//go:embed images/darwin_arm64.jbc1.z
var hostImage []byte
