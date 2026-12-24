package nativeleaf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// The envelope identifies all shipped targets, but a CLI embeds and maps only
// its own compressed JBC1 image. No host-specific code is generated in Go.
type BackendImageRecord struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	SHA256 string `json:"sha256"`
}

type BackendManifest struct {
	Format    string               `json:"format"`
	SourceSHA string               `json:"source_sha256"`
	Images    []BackendImageRecord `json:"images"`
}

func NewBackendManifest(sourceSHA string) BackendManifest {
	m := BackendManifest{Format: "JBC1", SourceSHA: sourceSHA}
	for _, osName := range []string{"linux", "windows", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			m.Images = append(m.Images, BackendImageRecord{OS: osName, Arch: arch})
		}
	}
	return m
}

func (m BackendManifest) Marshal() ([]byte, error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func isImageDigest(s string) bool {
	if len(s) != sha256.Size*2 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Require a single canonical, ordered record per target. A second key, an
// unrecognized field or an alternate filename cannot shadow a valid record.
func ParseBackendManifest(raw []byte) (BackendManifest, error) {
	var m BackendManifest
	raw = CanonicalSource(raw)
	if err := json.Unmarshal(raw, &m); err != nil {
		return BackendManifest{}, fmt.Errorf("invalid JBC1 manifest: %w", err)
	}
	want := NewBackendManifest(m.SourceSHA)
	if m.Format != want.Format || !isImageDigest(m.SourceSHA) || len(m.Images) != len(want.Images) {
		return BackendManifest{}, fmt.Errorf("invalid JBC1 version, source digest or host count")
	}
	for i, record := range m.Images {
		expected := want.Images[i]
		if record.OS != expected.OS || record.Arch != expected.Arch || !isImageDigest(record.SHA256) {
			return BackendManifest{}, fmt.Errorf("invalid JBC1 record for %s/%s", expected.OS, expected.Arch)
		}
	}
	canonical, err := m.Marshal()
	if err != nil || !bytes.Equal(raw, canonical) {
		return BackendManifest{}, fmt.Errorf("noncanonical JBC1 manifest")
	}
	return m, nil
}
