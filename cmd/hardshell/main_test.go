package main

import (
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSourceGuestPublication(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required to exercise source guest publication")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	cache := filepath.Join(home, ".cache", "hardshell", "images")
	builds := filepath.Join(cache, "builds")
	publish := func(stage string) ([]byte, error) {
		cmd := exec.Command(python, "-B", "-c",
			"from build_alpine import publish; from pathlib import Path; import sys; print(publish(Path(sys.argv[1])))",
			stage)
		cmd.Dir = filepath.Join("..", "..", "guest")
		return cmd.CombinedOutput()
	}

	stage := func(id string, valid bool) string {
		t.Helper()
		dir := filepath.Join(builds, ".staging-"+id)
		if err := os.MkdirAll(filepath.Join(dir, "toolchain", "bin"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "vmlinuz"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "initramfs.cpio.gz"))
		if err != nil {
			t.Fatal(err)
		}
		if valid {
			writer := gzip.NewWriter(f)
			if _, err := writer.Write([]byte(id)); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
		} else if _, err := f.WriteString("truncated image"); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	check := func(id string) string {
		t.Helper()
		root := filepath.Join(builds, "build-"+id)
		assets, tools, err := resolveImageAssets("", "")
		if err != nil || assets.KernelPath != filepath.Join(root, "vmlinuz") ||
			assets.InitrdPath != filepath.Join(root, "initramfs.cpio.gz") ||
			tools != filepath.Join(root, "toolchain") {
			t.Fatalf("want build %s, got %+v and %q (%v)", id, assets, tools, err)
		}
		return assets.KernelPath
	}

	if out, err := publish(stage("old", true)); err != nil {
		t.Fatalf("publish old build: %v: %s", err, out)
	}
	oldKernel := check("old")

	if out, err := publish(stage("failed", false)); err == nil {
		t.Fatalf("invalid build was published: %s", out)
	}
	check("old")

	next := stage("new", true)
	check("old")
	if out, err := publish(next); err != nil {
		t.Fatalf("publish new build: %v: %s", err, out)
	}
	check("new")
	if data, err := os.ReadFile(oldKernel); err != nil || string(data) != "old" {
		t.Fatalf("old launch path did not retain the selected kernel: %q (%v)", data, err)
	}
}

func TestResolveAgentID(t *testing.T) {
	id, err := resolveAgentID("", true, false, false)
	if err != nil || id != "claude" {
		t.Fatalf("expected claude, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("", false, true, false)
	if err != nil || id != "opencode" {
		t.Fatalf("expected opencode, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("", false, false, true)
	if err != nil || id != "codex" {
		t.Fatalf("expected codex, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("claude", false, false, false)
	if err != nil || id != "claude" {
		t.Fatalf("expected claude, got %q (err=%v)", id, err)
	}

	if _, err := resolveAgentID("claude", false, true, false); err == nil {
		t.Fatal("expected error when specifying multiple agent flags")
	}
}

func TestRemovedPolicyFlagsFailBeforeBoot(t *testing.T) {
	for _, flag := range []string{"--git=local-only", "--network=offline", "--memory=4G", "--cpus=2"} {
		if got := run([]string{"shell", flag}); got != 2 {
			t.Errorf("%s: got %d", flag, got)
		}
	}
}
