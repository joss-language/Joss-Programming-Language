package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureTransport struct{ server *httptest.Server }

func (tr fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return tr.server.Client().Get(tr.server.URL + req.URL.Path)
}

func TestRejectUnverifiedFixturePackage(t *testing.T) {
	dir := t.TempDir()
	const body = "not a signed archive"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/joss-language/joss_notify/releases/download/v2.2.7/joss_notify.jp" {
			t.Errorf("unexpected release path %s", r.URL.Path)
		}
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	client := &http.Client{Transport: fixtureTransport{server}}
	pkg := fixturePackage{Version: "2.2.7", KeyID: "test", Checksum: strings.Repeat("0", 64)}
	if err := installFixturePackage(client, dir, "../joss_notify", pkg); err == nil {
		t.Fatal("accepted invalid package name")
	}
	if err := installFixturePackage(client, dir, "joss_notify", pkg); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("wrong checksum: %v", err)
	}
	pkg.Checksum = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	if err := installFixturePackage(client, dir, "joss_notify", pkg); err == nil {
		t.Fatal("accepted unsigned archive")
	}
	if _, err := os.Stat(filepath.Join(dir, "plugins")); !os.IsNotExist(err) {
		t.Fatal("wrote unverified data")
	}
}

func TestLockedFixtureDownloads(t *testing.T) {
	if os.Getenv("JOSS_TEST_FIXTURE_DOWNLOADS") != "1" {
		t.Skip("requires network and JosSecurity checkout")
	}
	dir := t.TempDir()
	lock, err := os.ReadFile(filepath.Join("..", "..", josSecurityDir, "joss.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "joss.lock"), lock, 0600); err != nil {
		t.Fatal(err)
	}
	if err := installFixturePlugins(dir); err != nil {
		t.Fatal(err)
	}
	if files, err := filepath.Glob(filepath.Join(dir, "plugins", "joss_notify", "*", "joss_notify.jp")); err != nil || len(files) != 1 {
		t.Fatalf("expected one Notify archive, found %v: %v", files, err)
	}
}
