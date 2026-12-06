//go:build linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/dl4sec/hardshell/internal/driver"
	"golang.org/x/term"
)

const (
	ioctlTIOCGPTN   = 0x80045430
	ioctlTIOCSPTLCK = 0x40045431
	ioctlTIOCSWINSZ = 0x5414

	// Linux capability constants for locking down guest mounts & kernel modules before exec.
	linuxCapVer3      = 0x20080522
	capSysModule      = 16
	capSysRawio       = 17
	capSysAdmin       = 21
	capSysBoot        = 22
	prCapBSetDrop     = 24
	prCapAmbient      = 47
	prCapAmbientClear = 4
)

type capHeader struct {
	version uint32
	pid     int32
}

type capData struct {
	effective   uint32
	permitted   uint32
	inheritable uint32
}

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func main() {
	exitCode := runInit()
	reportAndPowerOff(exitCode)
}

func runInit() int {
	// 1. Mount core virtual filesystems (including devpts for interactive PTY allocation and /dev/shm)
	mustMount("proc", "/proc", "proc", 0, "")
	mustMount("sysfs", "/sys", "sysfs", 0, "")
	mustMount("devtmpfs", "/dev", "devtmpfs", 0, "")
	mustMount("devpts", "/dev/pts", "devpts", 0, "gid=5,mode=620,ptmxmode=0666")
	mustMount("tmpfs", "/dev/shm", "tmpfs", 0, "mode=1777")
	mustMount("tmpfs", "/tmp", "tmpfs", 0, "mode=1777")
	mustMount("tmpfs", "/run", "tmpfs", 0, "mode=0755")

	// 2. Configure hostname and loopback network interface (127.0.0.1) required by local agent servers
	setupNetworkingAndHostname()

	// 3. Load Virtio console, VirtioFS, and VirtioNet kernel modules
	loadKernelModules()

	// 4. Rebind stdio to /dev/hvc0 in raw mode so hvc0 is a clean 8-bit pipe
	bindConsoleRaw("/dev/hvc0")

	// 5. Parse GuestBootSpec from /proc/cmdline
	cmdlineBytes, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] failed to read /proc/cmdline: %v\n", err)
		return 1
	}

	spec, err := driver.DecodeKernelCmdline(string(cmdlineBytes))
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] invalid boot spec: %v\n", err)
		return 1
	}

	// 5b. Bring up eth0 via DHCP when NetworkEnabled is true and resolve host gateway IP
	gatewayIP := "192.168.64.1"
	if spec.NetworkEnabled {
		emitStatus(driver.GuestStatusNetwork)
		if gw := configureGuestNetwork(); gw != "" {
			gatewayIP = gw
		}
	}

	// 5. Mount VirtioFS shares (defaulting to /workspace if Mounts is empty)
	mounts := spec.Mounts
	if len(mounts) == 0 {
		mounts = []driver.MountSpec{
			{
				Tag:       "workspace",
				GuestPath: "/workspace",
				ReadOnly:  false,
			},
		}
	}

	var mountedPaths []string
	for _, m := range mounts {
		if err := os.MkdirAll(m.GuestPath, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "[hardshell-init] mkdir %s failed: %v\n", m.GuestPath, err)
			return 1
		}
		var flags uintptr
		if m.ReadOnly {
			flags |= syscall.MS_RDONLY
		}
		if err := syscall.Mount(m.Tag, m.GuestPath, "virtiofs", flags, ""); err != nil {
			fmt.Fprintf(os.Stderr, "[hardshell-init] mount virtiofs (%s -> %s) failed: %v\n", m.Tag, m.GuestPath, err)
			return 1
		}
		mountedPaths = append(mountedPaths, m.GuestPath)
	}
	for dst, src := range spec.FileBindings {
		f, err := os.OpenFile(dst, os.O_RDONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
		if err == nil {
			f.Close()
			err = syscall.Mount(src, dst, "", syscall.MS_BIND, "")
			if err == nil {
				err = syscall.Mount("", dst, "", syscall.MS_BIND|syscall.MS_REMOUNT|syscall.MS_RDONLY, "")
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "[hardshell-init] bind session file %s: %v\n", dst, err)
			return 1
		}
		mountedPaths = append(mountedPaths, dst)
	}
	defer func() {
		_ = os.Chdir("/")
		syscall.Sync()
		for i := len(mountedPaths) - 1; i >= 0; i-- {
			_ = syscall.Unmount(mountedPaths[i], 0)
		}
	}()

	// 6. Wire persistent symlinks (e.g. ~/.claude.json -> ~/.claude/.hardshell-state/.claude.json)
	for linkPath, targetPath := range spec.Symlinks {
		_ = os.MkdirAll(filepath.Dir(linkPath), 0o755)
		_ = os.Remove(linkPath)
		if err := os.Symlink(targetPath, linkPath); err != nil {
			fmt.Fprintf(os.Stderr, "[hardshell-init] symlink %s -> %s failed: %v\n", linkPath, targetPath, err)
		}
	}

	// Expose /opt/hardshell/bin tools in /usr/local/bin and /etc/profile.d so login shells
	// (which reset PATH in /etc/profile) can always invoke `claude` and `opencode` directly.
	linkToolchainBinaries("/opt/hardshell/bin", "/usr/local/bin")
	_ = os.MkdirAll("/etc/profile.d", 0o755)
	_ = os.WriteFile("/etc/profile.d/hardshell.sh", []byte("export PATH=\"/opt/hardshell/bin:$PATH\"\n"), 0o644)

	// 7. Configure environment and working directory
	defaultPath := "/opt/hardshell/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/root/.local/bin"
	_ = os.Setenv("PATH", defaultPath)
	_ = os.Setenv("HOME", "/root")
	_ = os.Setenv("USER", "root")
	_ = os.Setenv("TERM", "xterm-256color")
	_ = os.Setenv("COLORTERM", "truecolor")

	for k, v := range spec.Env {
		_ = os.Setenv(k, v)
	}
	if spec.HTTPProxy != "" {
		resolvedProxy := strings.ReplaceAll(spec.HTTPProxy, "host.hardshell.internal", gatewayIP)
		_ = os.Setenv("HTTP_PROXY", resolvedProxy)
		_ = os.Setenv("HTTPS_PROXY", resolvedProxy)
		_ = os.Setenv("http_proxy", resolvedProxy)
		_ = os.Setenv("https_proxy", resolvedProxy)
		_ = os.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")
		_ = os.Setenv("no_proxy", "localhost,127.0.0.1,::1")
	}

	workDir := spec.WorkDir
	if workDir == "" {
		workDir = "/workspace"
	}
	if err := os.Chdir(workDir); err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] chdir %s failed: %v\n", workDir, err)
		return 1
	}

	framedStdin := spec.FramedStdin && !spec.Interactive
	if framedStdin {
		emitStatus(driver.GuestStatusFramedStdin)
	}
	emitStatus(driver.GuestStatusReady)

	// 8. Resolve target executable
	binPath, err := exec.LookPath(spec.AgentBinary)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] executable %q not found in guest PATH: %v\n", spec.AgentBinary, err)
		return 127
	}

	// Drop mount and kernel-module capabilities from the bounding set so the guest
	// workload cannot unmount read-only shares (/workspace/.git, /opt/hardshell, rule bindings).
	if err := dropWorkloadCapabilities(); err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] drop workload capabilities: %v\n", err)
		return 1
	}

	cmd := exec.Command(binPath, spec.AgentArgs...)
	cmd.Dir = workDir
	cmd.Env = os.Environ()

	if spec.Interactive {
		return runInteractivePTY(cmd, spec.Cols, spec.Rows)
	}

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	var stdinReader, stdinWriter *os.File
	if framedStdin {
		stdinReader, stdinWriter, err = os.Pipe()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[hardshell-init] create command stdin: %v\n", err)
			return 1
		}
		defer stdinWriter.Close()
		cmd.Stdin = stdinReader
	}

	err = cmd.Start()
	if stdinReader != nil {
		_ = stdinReader.Close()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] execution error: %v\n", err)
		return 1
	}
	emitStatus(driver.GuestStatusExec)
	if stdinWriter != nil {
		go func() {
			defer stdinWriter.Close()
			err := driver.ReadStdinFrames(stdinWriter, os.Stdin)
			if err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, syscall.EPIPE) {
				fmt.Fprintf(os.Stderr, "[hardshell-init] forward stdin: %v\n", err)
			}
		}()
	}

	return commandExitCode(cmd.Wait())
}

func commandExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exitErr.ExitCode()
	}
	fmt.Fprintf(os.Stderr, "[hardshell-init] execution error: %v\n", err)
	return 1
}

func runInteractivePTY(cmd *exec.Cmd, cols, rows uint16) int {
	ptmx, pts, err := openPTY()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hardshell-init] openPTY failed (%v), falling back to direct stdio\n", err)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return 1
		}
		emitStatus(driver.GuestStatusExec)
		return commandExitCode(cmd.Wait())
	}
	defer ptmx.Close()

	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	setWinsize(ptmx.Fd(), cols, rows)

	// Listen for dynamic window resizes ("WINCH <cols> <rows>") from host over /dev/hvc1
	stopWinch := make(chan struct{})
	defer close(stopWinch)
	go watchHostWinch(ptmx.Fd(), stopWinch)

	cmd.Stdin = pts
	cmd.Stdout = pts
	cmd.Stderr = pts
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		fmt.Fprintf(os.Stderr, "[hardshell-init] start interactive command failed: %v\n", err)
		return 1
	}
	// Close slave fd in parent so EOF is detected when child exits
	_ = pts.Close()
	emitStatus(driver.GuestStatusExec)

	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(os.Stdout, ptmx)
	}()

	go func() {
		_, _ = io.Copy(ptmx, os.Stdin)
	}()

	err = cmd.Wait()
	_ = ptmx.Close()
	<-outDone

	return commandExitCode(err)
}

func openPTY() (ptmx *os.File, pts *os.File, err error) {
	ptmx, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}

	// Unlock slave pty
	var unlock int32 = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), ioctlTIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = ptmx.Close()
		return nil, nil, errno
	}

	// Query allocated slave pty number
	var ptyNum uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), ioctlTIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 {
		_ = ptmx.Close()
		return nil, nil, errno
	}

	slavePath := fmt.Sprintf("/dev/pts/%d", ptyNum)
	pts, err = os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = ptmx.Close()
		return nil, nil, err
	}

	return ptmx, pts, nil
}

func setWinsize(fd uintptr, cols, rows uint16) {
	ws := winsize{
		Row: rows,
		Col: cols,
	}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlTIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
}

func watchHostWinch(ptyFd uintptr, stop <-chan struct{}) {
	ctrlIn, err := os.OpenFile("/dev/hvc1", os.O_RDONLY, 0)
	if err != nil {
		return
	}
	defer ctrlIn.Close()

	go func() {
		<-stop
		_ = ctrlIn.Close()
	}()

	scanner := bufio.NewScanner(ctrlIn)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 3 && fields[0] == "WINCH" {
			c, errC := strconv.ParseUint(fields[1], 10, 16)
			r, errR := strconv.ParseUint(fields[2], 10, 16)
			if errC == nil && errR == nil && c > 0 && r > 0 {
				setWinsize(ptyFd, uint16(c), uint16(r))
			}
		}
	}
}

func mustMount(source, target, fstype string, flags uintptr, data string) {
	_ = os.MkdirAll(target, 0o755)
	_ = syscall.Mount(source, target, fstype, flags, data)
}

func setupNetworkingAndHostname() {
	_ = syscall.Sethostname([]byte("hardshell"))
	_ = os.WriteFile("/etc/hostname", []byte("hardshell\n"), 0o644)
	_ = os.WriteFile("/etc/hosts", []byte("127.0.0.1\tlocalhost hardshell\n::1\t\tlocalhost ip6-localhost ip6-loopback\n"), 0o644)
	if _, err := os.Stat("/sbin/ifconfig"); err == nil {
		_ = exec.Command("/sbin/ifconfig", "lo", "127.0.0.1", "up").Run()
	} else if _, err := os.Stat("/sbin/ip"); err == nil {
		_ = exec.Command("/sbin/ip", "link", "set", "lo", "up").Run()
	}
}

func configureGuestNetwork() string {
	// macOS Virtualization.framework NAT (vmnet) is IPv4-only; disable IPv6 on eth0
	// so getaddrinfo/Bun never attempts unreachable IPv6 AAAA connections.
	_ = os.WriteFile("/proc/sys/net/ipv6/conf/default/disable_ipv6", []byte("1\n"), 0o644)
	_ = os.WriteFile("/proc/sys/net/ipv6/conf/eth0/disable_ipv6", []byte("1\n"), 0o644)

	if _, err := os.Stat("/sbin/ifconfig"); err == nil {
		_ = exec.Command("/sbin/ifconfig", "eth0", "up").Run()
	}
	if _, err := os.Stat("/sbin/udhcpc"); err == nil {
		_ = exec.Command("/sbin/udhcpc", "-i", "eth0", "-n", "-q", "-T", "1", "-t", "3").Run()
	}
	gw := parseDefaultGatewayIP("/proc/net/route")
	if gw == "" {
		gw = "192.168.64.1"
	}
	hostsEntry := fmt.Sprintf("127.0.0.1\tlocalhost hardshell\n::1\t\tlocalhost ip6-localhost ip6-loopback\n%s\thost.hardshell.internal\n", gw)
	_ = os.WriteFile("/etc/hosts", []byte(hostsEntry), 0o644)
	return gw
}

func parseDefaultGatewayIP(routeFile string) string {
	data, err := os.ReadFile(routeFile)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[1] == "00000000" && len(fields[2]) == 8 {
			val, err := strconv.ParseUint(fields[2], 16, 32)
			if err == nil && val != 0 {
				b0 := byte(val & 0xff)
				b1 := byte((val >> 8) & 0xff)
				b2 := byte((val >> 16) & 0xff)
				b3 := byte((val >> 24) & 0xff)
				return fmt.Sprintf("%d.%d.%d.%d", b0, b1, b2, b3)
			}
		}
	}
	return ""
}

func linkToolchainBinaries(srcDir, dstDir string) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return
	}
	_ = os.MkdirAll(dstDir, 0o755)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		_ = os.Remove(dstPath)
		_ = os.Symlink(srcPath, dstPath)
	}
}

func loadKernelModules() {
	if _, err := os.Stat("/sbin/modprobe"); err == nil {
		for _, mod := range []string{"fuse", "virtiofs", "virtio-rng", "af_packet", "virtio_net"} {
			_ = exec.Command("/sbin/modprobe", "-q", mod).Run()
		}
	}
}

func dropWorkloadCapabilities() error {
	var dropMask uint32
	for _, capNum := range []uintptr{capSysModule, capSysRawio, capSysAdmin} {
		if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prCapBSetDrop, capNum, 0, 0, 0, 0); errno != 0 {
			return fmt.Errorf("prctl(PR_CAPBSET_DROP, %d): %w", capNum, errno)
		}
		dropMask |= 1 << uint(capNum)
	}
	_, _, _ = syscall.Syscall6(syscall.SYS_PRCTL, prCapAmbient, prCapAmbientClear, 0, 0, 0, 0)

	hdr := capHeader{version: linuxCapVer3}
	var data [2]capData
	if _, _, errno := syscall.Syscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return fmt.Errorf("capget: %w", errno)
	}
	data[0].effective &^= dropMask
	data[0].permitted &^= dropMask
	data[0].inheritable &^= dropMask
	if _, _, errno := syscall.Syscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
		return fmt.Errorf("capset: %w", errno)
	}
	return nil
}

func bindConsoleRaw(devPath string) {
	f, err := os.OpenFile(devPath, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = term.MakeRaw(int(f.Fd()))
	_, _, _ = syscall.Syscall(syscall.SYS_DUP3, f.Fd(), os.Stdin.Fd(), 0)
	_, _, _ = syscall.Syscall(syscall.SYS_DUP3, f.Fd(), os.Stdout.Fd(), 0)
	_, _, _ = syscall.Syscall(syscall.SYS_DUP3, f.Fd(), os.Stderr.Fd(), 0)
}

// emitStatus reports a boot milestone to the host over hvc1.
func emitStatus(token string) {
	ctrl, err := os.OpenFile("/dev/hvc1", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(ctrl, "%s%s\n", driver.ControlStatusPrefix, token)
	_ = ctrl.Close()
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
