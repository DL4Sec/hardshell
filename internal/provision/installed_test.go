package provision

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type registryFixture func(*http.Request) (*http.Response, error)

func (fn registryFixture) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestInstallAllAndApproveDrift(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	host := func(name, version string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho "+version+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	host("claude", "1.0.0")
	host("opencode", "2.0.0")
	var pkg bytes.Buffer
	gz := gzip.NewWriter(&pkg)
	w := tar.NewWriter(gz)
	for _, src := range []string{"package/claude", "package/bin/opencode"} {
		if err := w.WriteHeader(&tar.Header{Name: src, Mode: 0755, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{w.Close(), gz.Close()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	hash := sha512.Sum512(pkg.Bytes())
	old := client
	defer func() { client = old }()
	downloads := 0
	client = &http.Client{Transport: registryFixture(func(r *http.Request) (*http.Response, error) {
		var data []byte
		switch v := filepath.Base(r.URL.Path); v {
		case "package.tgz":
			data = pkg.Bytes()
			downloads++
		case "9.0.0":
			return nil, fmt.Errorf("offline")
		default:
			m := metadata{Version: v}
			m.Dist.Tarball = "https://registry.npmjs.org/package.tgz"
			m.Dist.Integrity = "sha512-" + base64.StdEncoding.EncodeToString(hash[:])
			data, _ = json.Marshal(m)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	if _, err := Sync("", true, nil, nil); err != nil || downloads != 2 {
		t.Fatalf("install: %v (%d downloads)", err, downloads)
	}
	host("claude", "1.1.0")
	approve := false
	prompts := 0
	decide := func(id, installed, detected string) bool {
		prompts++
		if id != "claude" || installed != "1.0.0" || detected != "1.1.0" {
			t.Fatalf("unexpected prompt: %s %s %s", id, installed, detected)
		}
		return approve
	}
	warn := func(err error) { t.Fatal(err) }
	dir, err := Sync("claude", false, decide, warn)
	if err != nil || prompts != 1 || downloads != 2 || !strings.Contains(dir, "/1.0.0/") {
		t.Fatalf("decline: %s, %v", dir, err)
	}
	approve = true
	dir, err = Sync("opencode", false, decide, warn)
	if err != nil || prompts != 2 || downloads != 3 || !strings.Contains(dir, "/opencode/") {
		t.Fatalf("approve unrelated agent: %s, %v", dir, err)
	}
	host("claude", "9.0.0")
	if err := RefreshAgent("claude"); err == nil {
		t.Fatal("unavailable version succeeded")
	}
	dir, err = Sync("claude", false, func(_, _, _ string) bool { return false }, warn)
	if err != nil || !strings.Contains(dir, "/1.1.0/") {
		t.Fatalf("failed refresh lost installed version: %s, %v", dir, err)
	}

	// Simulate a 3rd version (1.2.0) and verify 1.0.0 is pruned while 1.1.0 and 1.2.0 are kept.
	claudeRoot := filepath.Dir(filepath.Dir(dir))
	stalePkg := filepath.Join(claudeRoot, "1.1.0", "pkg-stale")
	if err := os.MkdirAll(stalePkg, 0700); err != nil {
		t.Fatal(err)
	}
	prunePackageDirs(filepath.Join(claudeRoot, "1.1.0"), filepath.Base(dir))
	if _, err := os.Stat(stalePkg); !os.IsNotExist(err) {
		t.Fatalf("expected stale pkg dir to be pruned, err=%v", err)
	}
	if err := os.MkdirAll(filepath.Join(claudeRoot, "1.2.0"), 0700); err != nil {
		t.Fatal(err)
	}
	pruneAgentVersions(claudeRoot, "1.2.0", "1.1.0")
	if _, err := os.Stat(filepath.Join(claudeRoot, "1.0.0")); !os.IsNotExist(err) {
		t.Fatalf("expected 1.0.0 to be pruned, err=%v", err)
	}
	for _, kept := range []string{"1.1.0", "1.2.0"} {
		if _, err := os.Stat(filepath.Join(claudeRoot, kept)); err != nil {
			t.Fatalf("expected %s to be kept: %v", kept, err)
		}
	}
}
