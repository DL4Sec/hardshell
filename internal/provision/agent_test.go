package provision

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/dl4sec/hardshell/internal/agent"
)

func TestRegistryDrivenExtraction(t *testing.T) {
	reg, err := agent.ParseRegistry([]byte(`{"agents":[{"id":"sample","binary":"tool","distribution":{"packages":[{"name":"sample-{arch}","version":"{version}"}],"files":[{"source":"package/{target}/tool","binary":"tool"},{"source":"package/helper","binary":"helper","optional":true}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reg.Get("sample")
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "sample.tgz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, src := range []string{"package/aarch64-unknown-linux-musl/tool", "package/unlisted"} {
		if err := tw.WriteHeader(&tar.Header{Name: src, Size: 1, Mode: 0755}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{tw.Close(), gz.Close(), f.Close()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	sums, err := unpack(archive, dir, profile.Distribution, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "tool" || !Verified(filepath.Join(dir, "tool"), sums["tool"]) {
		t.Fatalf("invalid extraction: %v, %v", entries, err)
	}
	if _, err := unpack(archive, t.TempDir(), profile.Distribution, "x64"); err == nil {
		t.Fatal("missing architecture-specific executable accepted")
	}
}
