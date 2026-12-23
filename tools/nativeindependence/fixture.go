package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jossecurity/joss/pkg/pluginpkg"
)

type fixturePackage struct {
	Version  string
	Checksum string
	KeyID    string `json:"key_id"`
}

var fixtureName = regexp.MustCompile(`^joss_[a-z0-9_]+$`)
var fixtureVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// Only the test project receives these dependencies. Never use the developer's
// untracked plugin tree or follow arbitrary download URLs from a fixture.
func installFixturePlugins(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, "joss.lock"))
	if err != nil {
		return err
	}
	var lock struct{ Packages map[string]fixturePackage }
	if err := json.Unmarshal(data, &lock); err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	for name, pkg := range lock.Packages {
		if err := installFixturePackage(client, dir, name, pkg); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func installFixturePackage(client *http.Client, dir, name string, pkg fixturePackage) error {
	if !fixtureName.MatchString(name) || (pkg.Version != "latest" && !fixtureVersion.MatchString(pkg.Version)) || len(pkg.Checksum) != 64 || pkg.KeyID == "" {
		return fmt.Errorf("invalid package identity in joss.lock")
	}
	release := "latest/download"
	if pkg.Version != "latest" {
		release = "download/v" + pkg.Version
	}
	url := "https://github.com/joss-language/" + name + "/releases/" + release + "/" + name + ".jp"
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: %s", resp.Status)
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit || fmt.Sprintf("%x", sha256.Sum256(data)) != pkg.Checksum {
		return fmt.Errorf("archive does not match joss.lock checksum")
	}
	archive, err := pluginpkg.ReadVerified(data)
	if err != nil {
		return err
	}
	if archive.Metadata.KeyID != pkg.KeyID || archive.Metadata.Name != name {
		return fmt.Errorf("signed plugin identity does not match joss.lock")
	}
	dest := filepath.Join(dir, "plugins", name, pkg.Version)
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dest, name+".jp"), data, 0600)
}
