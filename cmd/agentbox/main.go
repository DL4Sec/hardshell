package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dl4sec/agentbox/internal/agent"
	"github.com/dl4sec/agentbox/internal/driver"
	"github.com/dl4sec/agentbox/internal/hardening"
	"github.com/dl4sec/agentbox/internal/session"
)

const version = "0.3.0-phase3"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return 2
	}

	switch args[0] {
	case "run":
		return runSubcommand(args[1:])
	case "--claude":
		return runSubcommand(append([]string{"--claude", "--"}, args[1:]...))
	case "--opencode":
		return runSubcommand(append([]string{"--opencode", "--"}, args[1:]...))
	case "shell":
		return runShellSubcommand(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("agentbox v%s\n", version)
		return 0
	case "help", "--help", "-h":
		printUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "[agentbox] unknown command %q\n\n", args[0])
		printUsage(os.Stderr)
		return 2
	}
}

func runShellSubcommand(args []string) int {
	fs := flag.NewFlagSet("shell", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	workDirFlag := fs.String("dir", ".", "Host workspace directory to mount at /workspace")
	networkFlag := fs.String("network", string(hardening.NetworkAgentOnly), "Network policy: agent-only, offline, unrestricted")
	gitFlag := fs.String("git", string(hardening.GitReadOnly), "Git policy: read-only, local-only, unrestricted")
	kernelFlag := fs.String("kernel", "", "Path to guest Linux kernel image (vmlinuz)")
	initrdFlag := fs.String("initrd", "", "Path to guest initramfs image (initramfs.cpio.gz)")
	cpusFlag := fs.Uint("cpus", 0, "Guest vCPUs (default 4)")
	memoryFlag := fs.String("memory", "", "Guest memory in MiB, or with M/G suffix (default 2048)")
	quietFlag := fs.Bool("q", false, "Hide startup progress")
	quietLongFlag := fs.Bool("quiet", false, "Hide startup progress")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	shellArgs := []string{
		"--dir", *workDirFlag,
		"--network", *networkFlag,
		"--git", *gitFlag,
		"-i",
	}
	if *quietFlag || *quietLongFlag {
		shellArgs = append(shellArgs, "-q")
	}
	if *cpusFlag != 0 {
		shellArgs = append(shellArgs, "--cpus", strconv.FormatUint(uint64(*cpusFlag), 10))
	}
	if *memoryFlag != "" {
		shellArgs = append(shellArgs, "--memory", *memoryFlag)
	}
	if *kernelFlag != "" {
		shellArgs = append(shellArgs, "--kernel", *kernelFlag)
	}
	if *initrdFlag != "" {
		shellArgs = append(shellArgs, "--initrd", *initrdFlag)
	}
	shellArgs = append(shellArgs, "--", "/bin/sh", "-l")
	return runSubcommand(shellArgs)
}

func runSubcommand(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	workDirFlag := fs.String("dir", ".", "Host workspace directory to mount at /workspace")
	agentFlag := fs.String("agent", "", "Coding agent ID from registry (claude, opencode)")
	claudeFlag := fs.Bool("claude", false, "Shorthand for --agent=claude")
	opencodeFlag := fs.Bool("opencode", false, "Shorthand for --agent=opencode")
	networkFlag := fs.String("network", string(hardening.NetworkAgentOnly), "Network policy: agent-only, offline, unrestricted")
	gitFlag := fs.String("git", string(hardening.GitReadOnly), "Git policy: read-only, local-only, unrestricted")
	interactiveFlag := fs.Bool("i", false, "Run in interactive PTY mode")
	interactiveLongFlag := fs.Bool("interactive", false, "Run in interactive PTY mode")
	kernelFlag := fs.String("kernel", "", "Path to guest Linux kernel image (vmlinuz)")
	initrdFlag := fs.String("initrd", "", "Path to guest initramfs image (initramfs.cpio.gz)")
	cpusFlag := fs.Uint("cpus", 0, "Guest vCPUs (default 4)")
	memoryFlag := fs.String("memory", "", "Guest memory in MiB, or with M/G suffix (default 2048)")
	quietFlag := fs.Bool("q", false, "Hide startup progress")
	quietLongFlag := fs.Bool("quiet", false, "Hide startup progress")

	// Split flags before "--" if explicitly provided
	flagArgs := args
	var passthroughArgs []string
	hasDashDash := false
	for i, a := range args {
		if a == "--" {
			flagArgs = args[:i]
			passthroughArgs = args[i+1:]
			hasDashDash = true
			break
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if !hasDashDash {
		passthroughArgs = fs.Args()
	}

	selectedAgentID, err := resolveAgentID(*agentFlag, *claudeFlag, *opencodeFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 2
	}

	netPolicy, err := hardening.ParseNetworkPolicy(*networkFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 2
	}

	gitPolicy, err := hardening.ParseGitPolicy(*gitFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 2
	}

	memoryMiB, err := parseMemoryMiB(*memoryFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 2
	}
	resources := driver.VMResources{CPUs: *cpusFlag, MemoryMiB: memoryMiB}

	resolvedDir, err := resolveWorkspaceDir(*workDirFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 1
	}

	p := session.NewProgress(os.Stderr, session.IsTerminal(int(os.Stderr.Fd())), *quietFlag || *quietLongFlag)
	defer p.Finish()
	// fail marks the active step as failed, then prints the error below it.
	fail := func(code int, format string, args ...any) int {
		p.Fail()
		p.Finish()
		fmt.Fprintf(os.Stderr, "[agentbox] "+format+"\n", args...)
		return code
	}

	p.Step("Checking guest image")
	assets, toolchainDir, err := resolveImageAssets(*kernelFlag, *initrdFlag)
	if err != nil {
		return fail(1, "%v", err)
	}

	eng := hardening.NewEngine()

	if netPolicy == hardening.NetworkAgentOnly {
		p.Step("Starting egress proxy")
	}
	proxyAddr, cleanupProxy, err := eng.StartEgressProxy(netPolicy, nil, nil)
	if err != nil {
		return fail(1, "failed to start egress proxy: %v", err)
	}
	defer cleanupProxy()
	p.Done()

	var extraMounts []driver.MountSpec
	if toolchainDir != "" {
		extraMounts = append(extraMounts, driver.MountSpec{
			Tag:       "agentbox_toolchain",
			HostPath:  toolchainDir,
			GuestPath: "/opt/agentbox",
			ReadOnly:  true,
		})
	}

	interactive := *interactiveFlag || *interactiveLongFlag
	var spec driver.GuestBootSpec
	var mounts []driver.MountSpec

	if selectedAgentID != "" {
		p.Step(fmt.Sprintf("Preparing %s config", selectedAgentID))
		reg, err := agent.LoadDefaultRegistry()
		if err != nil {
			return fail(1, "failed to load agent registry: %v", err)
		}
		profile, err := reg.Get(selectedAgentID)
		if err != nil {
			return fail(2, "%v", err)
		}
		prepared, err := profile.Prepare("", passthroughArgs, os.LookupEnv, agent.PrepareOptions{
			RestrictedNetwork: netPolicy != hardening.NetworkUnrestricted,
		})
		if err != nil {
			return fail(1, "failed to prepare agent %q: %v", selectedAgentID, err)
		}
		for _, w := range prepared.Warnings {
			p.Logf("[agentbox] warning: %s", w)
		}

		// Inject global sandbox boundary rules into isolated host agent config dir (never into /workspace)
		if len(prepared.Mounts) > 0 && profile.GlobalRuleRel != "" {
			if _, err := session.InjectGlobalAgentRules(
				prepared.Mounts[0].HostPath,
				profile.GlobalRuleRel,
				string(netPolicy),
				string(gitPolicy),
			); err != nil {
				p.Logf("[agentbox] warning: failed to inject global agent rules: %v", err)
			}
		}

		extraMounts = append(extraMounts, prepared.Mounts...)
		mounts, err = eng.BuildMounts(gitPolicy, resolvedDir, extraMounts)
		if err != nil {
			return fail(1, "failed to build mounts: %v", err)
		}

		spec, err = eng.BuildGuestBootSpec(prepared, gitPolicy, netPolicy, proxyAddr, mounts)
		if err != nil {
			return fail(1, "failed to build boot spec: %v", err)
		}
		p.Done()
	} else {
		if len(passthroughArgs) == 0 {
			return fail(2, "error: missing agent flag (--claude, --opencode) or command (agentbox run -- <cmd> [args...])")
		}
		mounts, err = eng.BuildMounts(gitPolicy, resolvedDir, extraMounts)
		if err != nil {
			return fail(1, "failed to build mounts: %v", err)
		}
		scopedEnv := hardening.FilterGitEnv(gitPolicy, map[string]string{}, os.LookupEnv)
		spec = driver.GuestBootSpec{
			AgentBinary:    passthroughArgs[0],
			AgentArgs:      passthroughArgs[1:],
			WorkDir:        "/workspace",
			Env:            scopedEnv,
			GitMode:        string(gitPolicy),
			HTTPProxy:      proxyAddr,
			NetworkEnabled: netPolicy != hardening.NetworkOffline,
			Interactive:    interactive,
			Mounts:         mounts,
		}
	}

	drv, err := driver.NewDriver()
	if err != nil {
		return fail(1, "failed to initialize hypervisor driver: %v", err)
	}

	launchName := selectedAgentID
	if launchName == "" {
		launchName = filepath.Base(spec.AgentBinary)
	}
	// hvc0 (console) and hvc1 (status) are read by separate goroutines, so a fast
	// command's first output can beat its "exec" status: wait briefly for it.
	execSeen := make(chan struct{})
	var execOnce, finishOnce sync.Once
	finishProgress := func() {
		finishOnce.Do(func() {
			select {
			case <-execSeen:
				p.Done()
			case <-time.After(200 * time.Millisecond):
				p.Fail()
			}
			p.Finish()
		})
	}
	drv.OnGuestStatus(func(status string) {
		switch status {
		case driver.GuestStatusNetwork:
			p.Step("Configuring guest network")
		case driver.GuestStatusReady:
			p.Step("Launching " + launchName)
		case driver.GuestStatusExec:
			execOnce.Do(func() { close(execSeen) })
		}
	})

	if err := drv.AttachConsole(os.Stdin, session.FirstWriteHook(os.Stdout, finishProgress), os.Stderr); err != nil {
		return fail(1, "failed to attach console: %v", err)
	}

	var cleanupTTY func() = func() {}
	if spec.Interactive {
		var cols, rows uint16
		cleanupTTY, cols, rows, err = session.StartRawSession(int(os.Stdin.Fd()), drv.ResizeConsole)
		if err != nil {
			return fail(1, "failed to initialize raw terminal: %v", err)
		}
		spec.Cols = cols
		spec.Rows = rows
	}

	p.Step("Booting micro-VM")
	if err := drv.Init(assets, mounts, spec, resources); err != nil {
		cleanupTTY()
		return fail(1, "failed to configure VM: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	if spec.Interactive {
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGHUP)
	} else {
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	}
	defer signal.Stop(sigCh)
	go func() {
		if _, ok := <-sigCh; ok {
			_ = drv.Stop()
		}
	}()

	if err := drv.Start(); err != nil {
		cleanupTTY()
		return fail(1, "failed to start VM: %v", err)
	}

	exitCode, waitErr := drv.Wait()
	finishProgress() // covers commands that exit without writing any output
	cleanupTTY()

	// Post-session symlink escape verification on /workspace
	if escapes, err := eng.VerifyWorkspaceSymlinks(resolvedDir); err == nil && len(escapes) > 0 {
		fmt.Fprintf(os.Stderr, "\n[AgentBox Security Warning] Detected %d symlink(s) in /workspace resolving outside the workspace boundary:\n", len(escapes))
		for _, esc := range escapes {
			fmt.Fprintf(os.Stderr, "  - %s\n", esc)
		}
	}

	if waitErr != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] VM execution error: %v\n", waitErr)
		return exitCode
	}

	return exitCode
}

func resolveAgentID(agentFlag string, claudeFlag, opencodeFlag bool) (string, error) {
	count := 0
	selected := ""
	if agentFlag != "" {
		count++
		selected = agentFlag
	}
	if claudeFlag {
		count++
		selected = "claude"
	}
	if opencodeFlag {
		count++
		selected = "opencode"
	}
	if count > 1 {
		return "", fmt.Errorf("cannot specify multiple agents simultaneously (--agent, --claude, --opencode)")
	}
	return selected, nil
}

func resolveWorkspaceDir(dirFlag string) (string, error) {
	absDir, err := filepath.Abs(dirFlag)
	if err != nil {
		return "", fmt.Errorf("error resolving workspace path %q: %w", dirFlag, err)
	}
	resolvedDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return "", fmt.Errorf("error evaluating workspace symlinks %q: %w", absDir, err)
	}
	info, err := os.Stat(resolvedDir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("workspace path %q is not a valid directory", resolvedDir)
	}
	return resolvedDir, nil
}

func resolveImageAssets(kernelOverride, initrdOverride string) (driver.ImageAssets, string, error) {
	type candidate struct {
		assets       driver.ImageAssets
		toolchainDir string
	}
	var candidates []candidate
	if home, err := os.UserHomeDir(); err == nil {
		cacheDir := filepath.Join(home, ".cache", "agentbox", "images")
		candidates = append(candidates, candidate{
			assets: driver.ImageAssets{
				KernelPath: filepath.Join(cacheDir, "vmlinuz"),
				InitrdPath: filepath.Join(cacheDir, "initramfs.cpio.gz"),
			},
			toolchainDir: filepath.Join(cacheDir, "toolchain"),
		})
	}
	candidates = append(candidates, candidate{
		assets: driver.ImageAssets{
			KernelPath: filepath.Join("guest", "out", "vmlinuz"),
			InitrdPath: filepath.Join("guest", "out", "initramfs.cpio.gz"),
		},
		toolchainDir: filepath.Join("guest", "out", "toolchain"),
	})

	for _, c := range candidates {
		kPath := c.assets.KernelPath
		iPath := c.assets.InitrdPath
		if kernelOverride != "" {
			kPath = kernelOverride
		}
		if initrdOverride != "" {
			iPath = initrdOverride
		}
		if fileExists(kPath) && fileExists(iPath) {
			tcDir := ""
			if absTC, err := filepath.Abs(c.toolchainDir); err == nil && dirExists(absTC) {
				tcDir = absTC
			}
			return driver.ImageAssets{
				KernelPath: kPath,
				InitrdPath: iPath,
			}, tcDir, nil
		}
	}

	if kernelOverride != "" && initrdOverride != "" && fileExists(kernelOverride) && fileExists(initrdOverride) {
		return driver.ImageAssets{
			KernelPath: kernelOverride,
			InitrdPath: initrdOverride,
		}, "", nil
	}

	return driver.ImageAssets{}, "", fmt.Errorf("guest kernel/initramfs not found; run `make guest` first")
}

// parseMemoryMiB parses --memory: plain MiB ("4096") or an M/G suffix ("512M", "4G").
// Empty means unset (0, driver default).
func parseMemoryMiB(s string) (uint64, error) {
	if s == "" {
		return 0, nil
	}
	num, mult := s, uint64(1)
	switch strings.ToUpper(s[len(s)-1:]) {
	case "G":
		num, mult = s[:len(s)-1], 1024
	case "M":
		num = s[:len(s)-1]
	}
	n, err := strconv.ParseUint(num, 10, 64)
	if err != nil || n == 0 || n > math.MaxUint64/mult {
		return 0, fmt.Errorf("invalid --memory %q: want a positive integer of MiB or an M/G suffix (e.g. 4096, 512M, 4G)", s)
	}
	return n * mult, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func printUsage(out *os.File) {
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  agentbox --claude [agent-args...]")
	fmt.Fprintln(out, "  agentbox --opencode [agent-args...]")
	fmt.Fprintln(out, "  agentbox run [-q] [--claude | --opencode | --agent=<id>] [--network=<agent-only|offline|unrestricted>] [--git=<read-only|local-only|unrestricted>] [--cpus <n>] [--memory <size>] [--dir <path>] [-- <args...>]")
	fmt.Fprintln(out, "  agentbox run [-i] [--network=...] [--git=...] [--cpus <n>] [--memory <size>] [--dir <path>] -- <command> [args...]")
	fmt.Fprintln(out, "  agentbox shell [--network=...] [--git=...] [--cpus <n>] [--memory <size>] [--dir <path>]")
	fmt.Fprintln(out, "  agentbox version")
}
