//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/dl4sec/agentbox/internal/driver"
)

func main() {
	exitCode := runInit()
	reportAndPowerOff(exitCode)
}

func runInit() int {
	// 1. Mount core virtual filesystems
	mustMount("proc", "/proc", "proc", 0, "")
	mustMount("sysfs", "/sys", "sysfs", 0, "")
	mustMount("devtmpfs", "/dev", "devtmpfs", 0, "")
	mustMount("tmpfs", "/tmp", "tmpfs", 0, "")

	// 2. Load Virtio console and VirtioFS kernel modules if built as modules
	loadKernelModules()

	// 3. Rebind stdio to /dev/hvc0 if available so command output streams cleanly
	bindConsole("/dev/hvc0")

	// 4. Parse GuestBootSpec from /proc/cmdline
	cmdlineBytes, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox-init] failed to read /proc/cmdline: %v\n", err)
		return 1
	}

	spec, err := driver.DecodeKernelCmdline(string(cmdlineBytes))
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox-init] invalid boot spec: %v\n", err)
		return 1
	}

	// 5. Mount VirtioFS workspace share at /workspace
	if err := os.MkdirAll("/workspace", 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox-init] mkdir /workspace failed: %v\n", err)
		return 1
	}
	if err := syscall.Mount("workspace", "/workspace", "virtiofs", 0, ""); err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox-init] mount virtiofs workspace failed: %v\n", err)
		return 1
	}
	defer func() {
		_ = os.Chdir("/")
		syscall.Sync()
		_ = syscall.Unmount("/workspace", 0)
	}()

	// 6. Configure environment and working directory
	defaultPath := "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	_ = os.Setenv("PATH", defaultPath)
	_ = os.Setenv("HOME", "/root")
	_ = os.Setenv("TERM", "xterm-256color")

	for k, v := range spec.Env {
		_ = os.Setenv(k, v)
	}
	if spec.HTTPProxy != "" {
		_ = os.Setenv("HTTP_PROXY", spec.HTTPProxy)
		_ = os.Setenv("HTTPS_PROXY", spec.HTTPProxy)
		_ = os.Setenv("http_proxy", spec.HTTPProxy)
		_ = os.Setenv("https_proxy", spec.HTTPProxy)
	}

	workDir := spec.WorkDir
	if workDir == "" {
		workDir = "/workspace"
	}
	if err := os.Chdir(workDir); err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox-init] chdir %s failed: %v\n", workDir, err)
		return 1
	}

	// 7. Execute target command from GuestBootSpec
	binPath, err := exec.LookPath(spec.AgentBinary)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox-init] executable %q not found: %v\n", spec.AgentBinary, err)
		return 127
	}

	cmd := exec.Command(binPath, spec.AgentArgs...)
	cmd.Dir = workDir
	cmd.Env = os.Environ()
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "[agentbox-init] execution error: %v\n", err)
		return 1
	}

	return 0
}

func mustMount(source, target, fstype string, flags uintptr, data string) {
	_ = os.MkdirAll(target, 0o755)
	_ = syscall.Mount(source, target, fstype, flags, data)
}

func loadKernelModules() {
	if _, err := os.Stat("/sbin/modprobe"); err == nil {
		for _, mod := range []string{"fuse", "virtiofs", "virtio-rng", "virtio_net"} {
			_ = exec.Command("/sbin/modprobe", "-q", mod).Run()
		}
	}
}

func bindConsole(devPath string) {
	f, err := os.OpenFile(devPath, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_, _, _ = syscall.Syscall(syscall.SYS_DUP3, f.Fd(), os.Stdin.Fd(), 0)
	_, _, _ = syscall.Syscall(syscall.SYS_DUP3, f.Fd(), os.Stdout.Fd(), 0)
	_, _, _ = syscall.Syscall(syscall.SYS_DUP3, f.Fd(), os.Stderr.Fd(), 0)
}

func reportAndPowerOff(exitCode int) {
	syscall.Sync()
	if ctrl, err := os.OpenFile("/dev/hvc1", os.O_WRONLY, 0); err == nil {
		_, _ = fmt.Fprintf(ctrl, "%d\n", exitCode)
		_ = ctrl.Sync()
		_ = ctrl.Close()
	}
	syscall.Sync()
	_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	os.Exit(exitCode)
}
