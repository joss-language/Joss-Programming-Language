package nativeleaf

import (
	"bytes"
	"crypto/sha256"
	"fmt"
)

// CanonicalSource matches the LF representation of Joss files in Git.
// Use these same bytes for both compilation and the seed fingerprint.
func CanonicalSource(b []byte) []byte {
	if !bytes.Contains(b, []byte("\r\n")) {
		return b
	}
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
