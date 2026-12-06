//go:build darwin

package driver

import (
	"bytes"
	"fmt"
	"io"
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
		cacheDir := filepath.Join(home, ".cache", "hardshell", "images")
		if current, err := filepath.EvalSymlinks(filepath.Join(cacheDir, "current")); err == nil {
			cacheDir = current
		}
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

func releaseTestAssets(t *testing.T) ImageAssets {
	t.Helper()
	base := os.Getenv("HARDSHELL_TEST_RELEASE_BASE")
	if base == "" {
		t.Skip("set HARDSHELL_TEST_RELEASE_BASE to test with a rebuilt guest")
	}
	return ImageAssets{
		KernelPath: filepath.Join(base, "vmlinuz"),
		InitrdPath: filepath.Join(base, "initramfs.cpio.gz"),
	}
}

func TestVZDriverNoninteractiveStdinEOF(t *testing.T) {
	assets := releaseTestAssets(t)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"text", []byte("hello\n")},
		{"multiframe-binary", bytes.Repeat([]byte{0, 4, 10, 255}, stdinChunkSize/2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drv, err := NewDriver()
			if err != nil {
				t.Fatal(err)
			}
			var stdout bytes.Buffer
			if err := drv.AttachConsole(bytes.NewReader(tc.data), &stdout, &stdout); err != nil {
				t.Fatal(err)
			}
			spec := GuestBootSpec{AgentBinary: "/bin/cat", WorkDir: "/tmp", Mounts: []MountSpec{{
				Tag: "workspace", GuestPath: "/workspace", HostPath: t.TempDir(),
			}}}
			if err := drv.Init(assets, spec.Mounts, spec, VMResources{}); err != nil {
				t.Fatal(err)
			}
			if err := drv.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				code, err := drv.Wait()
				if err != nil || code != 0 {
					done <- fmt.Errorf("guest exit %d: %v", code, err)
					return
				}
				done <- nil
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				_ = drv.Stop()
				t.Fatal("guest command did not exit after stdin EOF")
			}
			if !bytes.Equal(stdout.Bytes(), tc.data) {
				t.Fatalf("guest returned %d bytes, expected %d matching bytes", stdout.Len(), len(tc.data))
			}
		})
	}
}

func TestVZDriverGuestSignalExit(t *testing.T) {
	assets := releaseTestAssets(t)
	for _, tc := range []struct {
		name        string
		script      string
		interactive bool
		want        int
	}{
		{"raw-SIGTERM", "kill -TERM $$", false, 143},
		{"raw-SIGKILL", "kill -KILL $$", false, 137},
		{"pty-SIGTERM", "test -t 0 || exit 99; kill -TERM $$", true, 143},
		{"normal-exit", "exit 42", false, 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drv, err := NewDriver()
			if err != nil {
				t.Fatal(err)
			}
			if err := drv.AttachConsole(strings.NewReader(""), io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			spec := GuestBootSpec{
				AgentBinary: "/bin/sh",
				AgentArgs:   []string{"-c", tc.script},
				WorkDir:     "/tmp",
				Interactive: tc.interactive,
				Mounts:      []MountSpec{{Tag: "workspace", GuestPath: "/workspace", HostPath: t.TempDir()}},
			}
			if err := drv.Init(assets, spec.Mounts, spec, VMResources{}); err != nil {
				t.Fatal(err)
			}
			if err := drv.Start(); err != nil {
				t.Fatal(err)
			}
			defer drv.Stop()
			code, err := drv.Wait()
			if err != nil || code != tc.want {
				t.Fatalf("guest exit %d (%v), want %d", code, err, tc.want)
			}
		})
	}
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
			`test "$TEST_ENV" = ok && cat /workspace/input.txt && echo -n 'from-guest' > /workspace/output.txt && exit 42`,
		},
		WorkDir: "/workspace",
		Env: map[string]string{
			"TEST_ENV": "ok",
		},
		GitMode:     "local-only",
		Interactive: false,
	}

	start := time.Now()
	if err := drv.Init(assets, mounts, spec, VMResources{}); err != nil {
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

func TestVZDriverCustomResources(t *testing.T) {
	assets := findTestAssets(t)

	drv, err := NewDriver()
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	var stdout bytes.Buffer
	if err := drv.AttachConsole(strings.NewReader(""), &stdout, &stdout); err != nil {
		t.Fatalf("AttachConsole: %v", err)
	}

	workDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	mounts := []MountSpec{{Tag: "workspace", HostPath: workDir, GuestPath: "/workspace"}}
	spec := GuestBootSpec{
		AgentBinary: "/bin/sh",
		AgentArgs:   []string{"-c", "echo cpus=$(nproc); grep MemTotal /proc/meminfo"},
		WorkDir:     "/workspace",
		GitMode:     "local-only",
	}
	if err := drv.Init(assets, mounts, spec, VMResources{CPUs: 2, MemoryMiB: 1024}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := drv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if code, err := drv.Wait(); err != nil || code != 0 {
		t.Fatalf("Wait: code=%d err=%v output=%q", code, err, stdout.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "cpus=2") {
		t.Fatalf("expected cpus=2 in guest output, got %q", out)
	}
	var memKiB uint64
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			_, _ = fmt.Sscanf(line, "MemTotal: %d kB", &memKiB)
		}
	}
	// The kernel reserves part of RAM, so MemTotal sits slightly under 1024 MiB.
	if memKiB < 800*1024 || memKiB > 1024*1024 {
		t.Fatalf("expected MemTotal near 1024 MiB, got %d KiB (output %q)", memKiB, out)
	}
}

func TestVZDriverRejectsOutOfRangeResources(t *testing.T) {
	assets := findTestAssets(t)
	drv, err := NewDriver()
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	spec := GuestBootSpec{AgentBinary: "/bin/true", WorkDir: "/"}
	if err := drv.Init(assets, nil, spec, VMResources{MemoryMiB: 256}); err == nil {
		t.Fatal("expected Init to reject 256 MiB (below MinMemoryMiB)")
	}
}

func TestVZDriverInteractivePTYResizeAndAgentMounts(t *testing.T) {
	assets := findTestAssets(t)
	workDir := t.TempDir()
	resolvedWorkDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(workDir): %v", err)
	}

	agentCfgDir := t.TempDir()
	resolvedAgentCfgDir, err := filepath.EvalSymlinks(agentCfgDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(agentCfgDir): %v", err)
	}
	stateDir := filepath.Join(resolvedAgentCfgDir, ".hardshell-state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("MkdirAll(stateDir): %v", err)
	}
	hostHistFile := filepath.Join(stateDir, ".claude.json")
	if err := os.WriteFile(hostHistFile, []byte(`{"init":true}`), 0o600); err != nil {
		t.Fatalf("WriteFile(hostHistFile): %v", err)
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
		{
			Tag:       "agent_claude_0",
			HostPath:  resolvedAgentCfgDir,
			GuestPath: "/root/.claude",
			ReadOnly:  false,
		},
	}

	spec := GuestBootSpec{
		AgentBinary: "/bin/sh",
		AgentArgs: []string{
			"-c",
			"tty && stty size && echo -n '{\"persisted\":true}' > /root/.claude.json && echo -n 'cfg-ok' > /root/.claude/settings.json",
		},
		WorkDir:     "/workspace",
		Interactive: true,
		Cols:        132,
		Rows:        43,
		Mounts:      mounts,
		Symlinks: map[string]string{
			"/root/.claude.json": "/root/.claude/.hardshell-state/.claude.json",
		},
	}

	if err := drv.Init(assets, mounts, spec, VMResources{}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := drv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Exercise ResizeConsole over hvc1 control channel
	_ = drv.ResizeConsole(132, 43)

	exitCode, err := drv.Wait()
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d (output: %q)", exitCode, stdout.String())
	}

	outStr := stdout.String()
	if !strings.Contains(outStr, "/dev/pts/0") {
		t.Fatalf("expected interactive command to run on /dev/pts/0, got %q", outStr)
	}
	if !strings.Contains(outStr, "43 132") {
		t.Fatalf("expected stty size '43 132', got %q", outStr)
	}

	// Verify symlinked history file persisted back to isolated host storage
	histBytes, err := os.ReadFile(hostHistFile)
	if err != nil {
		t.Fatalf("ReadFile(hostHistFile): %v", err)
	}
	if string(histBytes) != `{"persisted":true}` {
		t.Fatalf("unexpected persisted history content: %q", string(histBytes))
	}

	// Verify agent config dir persisted back to isolated host storage
	cfgBytes, err := os.ReadFile(filepath.Join(resolvedAgentCfgDir, "settings.json"))
	if err != nil {
		t.Fatalf("ReadFile(settings.json): %v", err)
	}
	if string(cfgBytes) != "cfg-ok" {
		t.Fatalf("unexpected persisted config content: %q", string(cfgBytes))
	}
}

func TestVZDriverHardeningGitReadOnlyAndNetworkOffline(t *testing.T) {
	assets := findTestAssets(t)
	workDir := t.TempDir()
	resolvedWorkDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(workDir): %v", err)
	}

	gitDir := filepath.Join(resolvedWorkDir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(.git): %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(HEAD): %v", err)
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
		{
			Tag:       "workspace_git",
			HostPath:  gitDir,
			GuestPath: "/workspace/.git",
			ReadOnly:  true,
		},
	}

	spec := GuestBootSpec{
		AgentBinary: "/bin/sh",
		AgentArgs: []string{
			"-c",
			"echo ok > /workspace/allowed.txt && (echo evil > /workspace/.git/HEAD 2>&1 || echo GIT_RO_ENFORCED) && (umount /workspace/.git 2>&1 || echo GIT_UMOUNT_BLOCKED) && (ifconfig eth0 2>&1 || echo NET_OFFLINE_ENFORCED)",
		},
		WorkDir:        "/workspace",
		GitMode:        "read-only",
		NetworkEnabled: false,
		Interactive:    false,
		Mounts:         mounts,
	}

	if err := drv.Init(assets, mounts, spec, VMResources{}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := drv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	exitCode, err := drv.Wait()
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d (out: %q)", exitCode, stdout.String())
	}

	outStr := stdout.String()
	if !strings.Contains(outStr, "GIT_RO_ENFORCED") {
		t.Fatalf("expected read-only .git mount enforcement, got %q", outStr)
	}
	if !strings.Contains(outStr, "GIT_UMOUNT_BLOCKED") {
		t.Fatalf("expected CAP_SYS_ADMIN drop to block unmounting /workspace/.git, got %q", outStr)
	}
	if !strings.Contains(outStr, "NET_OFFLINE_ENFORCED") {
		t.Fatalf("expected offline network enforcement (no eth0), got %q", outStr)
	}
}
