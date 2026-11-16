//go:build darwin

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func findTestAssets(t *testing.T) ImageAssets {
	t.Helper()
	var candidates []ImageAssets
	if home, err := os.UserHomeDir(); err == nil {
		cacheDir := filepath.Join(home, ".cache", "agentbox", "images")
		candidates = append(candidates, ImageAssets{
			KernelPath: filepath.Join(cacheDir, "vmlinuz"),
			InitrdPath: filepath.Join(cacheDir, "initramfs.cpio.gz"),
		})
	}
	candidates = append(candidates, ImageAssets{
		KernelPath: filepath.Join("..", "..", "guest", "out", "vmlinuz"),
		InitrdPath: filepath.Join("..", "..", "guest", "out", "initramfs.cpio.gz"),
	})

	for _, c := range candidates {
		if _, errK := os.Stat(c.KernelPath); errK == nil {
			if _, errI := os.Stat(c.InitrdPath); errI == nil {
				return c
			}
		}
	}
	t.Skip("skipping VZDriver integration test: guest kernel/initramfs not built yet")
	return ImageAssets{}
}

func TestVZDriverBootMountAndExitCode(t *testing.T) {
	assets := findTestAssets(t)
	workDir := t.TempDir()

	// Resolve symlinks on macOS (/var -> /private/var)
	resolvedWorkDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	hostFile := filepath.Join(resolvedWorkDir, "input.txt")
	if err := os.WriteFile(hostFile, []byte("from-host"), 0o644); err != nil {
		t.Fatalf("write host file: %v", err)
	}

	drv, err := NewDriver()
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}

	var stdout bytes.Buffer
	if err := drv.AttachConsole(strings.NewReader(""), &stdout, &stdout); err != nil {
		t.Fatalf("AttachConsole: %v", err)
	}

	mounts := []MountSpec{
		{
			Tag:       "workspace",
			HostPath:  resolvedWorkDir,
			GuestPath: "/workspace",
			ReadOnly:  false,
		},
	}

	spec := GuestBootSpec{
		AgentBinary: "/bin/sh",
		AgentArgs: []string{
			"-c",
			"cat /workspace/input.txt && echo -n 'from-guest' > /workspace/output.txt && exit 42",
		},
		WorkDir: "/workspace",
		Env: map[string]string{
			"TEST_ENV": "ok",
		},
		GitMode:     "unrestricted",
		Interactive: false,
	}

	start := time.Now()
	if err := drv.Init(assets, mounts, spec); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := drv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	exitCode, err := drv.Wait()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}

	t.Logf("Micro-VM boot + execution + shutdown completed in %v", elapsed)

	if exitCode != 42 {
		t.Fatalf("expected exit code 42, got %d", exitCode)
	}

	if !strings.Contains(stdout.String(), "from-host") {
		t.Fatalf("expected stdout to contain 'from-host', got %q", stdout.String())
	}

	guestOutput, err := os.ReadFile(filepath.Join(resolvedWorkDir, "output.txt"))
	if err != nil {
		t.Fatalf("failed to read file created by guest in /workspace: %v", err)
	}
	if string(guestOutput) != "from-guest" {
		t.Fatalf("unexpected guest file content: got %q, want %q", string(guestOutput), "from-guest")
	}
}
