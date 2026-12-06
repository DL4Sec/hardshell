//go:build darwin && arm64

package release

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixtureTag = "v1.2.3"

func TestMain(m *testing.M) {
	// The signed test executable doubles as a staged release artifact.
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println("hardshell " + fixtureTag)
		return
	}
	os.Exit(m.Run())
}

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestInstallVerifiedUpdate(t *testing.T) {
	if _, err := os.Stat(os.Args[0]); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(contents))
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	http.DefaultTransport = transportFunc(func(req *http.Request) (*http.Response, error) {
		var body io.Reader
		switch filepath.Base(req.URL.Path) {
		case cliName:
			body = bytes.NewReader(contents)
		case "SHA256SUMS":
			body = strings.NewReader(digest + "  " + cliName + "\n")
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body), Header: make(http.Header)}, nil
	})
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "hardshell")
	if err := os.Symlink("previous", link); err != nil {
		t.Fatal(err)
	}
	original := digest
	digest = strings.Repeat("0", 64)
	if err := installUpdate(root, link, fixtureTag); err == nil {
		t.Fatal("corrupt update accepted")
	}
	if target, _ := os.Readlink(link); target != "previous" {
		t.Fatalf("switched on failure to %q", target)
	}
	digest = original
	if err := installUpdate(root, link, fixtureTag); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(link); target != filepath.Join(root, fixtureTag, cliName) {
		t.Fatalf("unexpected updated target %q", target)
	}
}

func TestPruneReleasesKeepsLatestTwo(t *testing.T) {
	root := t.TempDir()
	for _, tag := range []string{"v0.1.0", "v0.2.0", "v0.3.0"} {
		if err := os.MkdirAll(filepath.Join(root, tag), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pruneReleases(root, "v0.3.0", "v0.2.0")
	if _, err := os.Stat(filepath.Join(root, "v0.1.0")); !os.IsNotExist(err) {
		t.Fatalf("expected v0.1.0 to be pruned, err=%v", err)
	}
	for _, kept := range []string{"v0.2.0", "v0.3.0"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Fatalf("expected %s to be kept: %v", kept, err)
		}
	}
}
