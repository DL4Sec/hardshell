package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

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

	if err := fs.Parse(args); err != nil {
		return 2
	}

	shellArgs := []string{
		"--dir", *workDirFlag,
		"--network", *networkFlag,
		"--git", *gitFlag,
		"-i",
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

	resolvedDir, err := resolveWorkspaceDir(*workDirFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 1
	}

	assets, toolchainDir, err := resolveImageAssets(*kernelFlag, *initrdFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 1
	}

	eng := hardening.NewEngine()

	proxyAddr, cleanupProxy, err := eng.StartEgressProxy(netPolicy, nil, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] failed to start egress proxy: %v\n", err)
		return 1
	}
	defer cleanupProxy()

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
		reg, err := agent.LoadDefaultRegistry()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] failed to load agent registry: %v\n", err)
			return 1
		}
		profile, err := reg.Get(selectedAgentID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
			return 2
		}
		prepared, err := profile.Prepare("", passthroughArgs, os.LookupEnv, agent.PrepareOptions{
			RestrictedNetwork: netPolicy != hardening.NetworkUnrestricted,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] failed to prepare agent %q: %v\n", selectedAgentID, err)
			return 1
		}
		for _, w := range prepared.Warnings {
			fmt.Fprintf(os.Stderr, "[agentbox] warning: %s\n", w)
		}

		// Inject global sandbox boundary rules into isolated host agent config dir (never into /workspace)
		if len(prepared.Mounts) > 0 && profile.GlobalRuleRel != "" {
			if _, err := session.InjectGlobalAgentRules(
				prepared.Mounts[0].HostPath,
				profile.GlobalRuleRel,
				string(netPolicy),
				string(gitPolicy),
			); err != nil {
				fmt.Fprintf(os.Stderr, "[agentbox] warning: failed to inject global agent rules: %v\n", err)
			}
		}

		extraMounts = append(extraMounts, prepared.Mounts...)
		mounts, err = eng.BuildMounts(gitPolicy, resolvedDir, extraMounts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] failed to build mounts: %v\n", err)
			return 1
		}

		spec, err = eng.BuildGuestBootSpec(prepared, gitPolicy, netPolicy, proxyAddr, mounts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] failed to build boot spec: %v\n", err)
			return 1
		}
	} else {
		if len(passthroughArgs) == 0 {
			fmt.Fprintln(os.Stderr, "[agentbox] error: missing agent flag (--claude, --opencode) or command (agentbox run -- <cmd> [args...])")
			return 2
		}
		mounts, err = eng.BuildMounts(gitPolicy, resolvedDir, extraMounts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] failed to build mounts: %v\n", err)
			return 1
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
		fmt.Fprintf(os.Stderr, "[agentbox] failed to initialize hypervisor driver: %v\n", err)
		return 1
	}

	if err := drv.AttachConsole(os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] failed to attach console: %v\n", err)
		return 1
	}

	var cleanupTTY func() = func() {}
	if spec.Interactive {
		var cols, rows uint16
		cleanupTTY, cols, rows, err = session.StartRawSession(int(os.Stdin.Fd()), drv.ResizeConsole)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[agentbox] failed to initialize raw terminal: %v\n", err)
			return 1
		}
		spec.Cols = cols
		spec.Rows = rows
	}

	if err := drv.Init(assets, mounts, spec); err != nil {
		cleanupTTY()
		fmt.Fprintf(os.Stderr, "[agentbox] failed to configure VM: %v\n", err)
		return 1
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
		fmt.Fprintf(os.Stderr, "[agentbox] failed to start VM: %v\n", err)
		return 1
	}

	exitCode, waitErr := drv.Wait()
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
	fmt.Fprintln(out, "  agentbox run [--claude | --opencode | --agent=<id>] [--network=<agent-only|offline|unrestricted>] [--git=<read-only|local-only|unrestricted>] [--dir <path>] [-- <args...>]")
	fmt.Fprintln(out, "  agentbox run [-i] [--network=...] [--git=...] [--dir <path>] -- <command> [args...]")
	fmt.Fprintln(out, "  agentbox shell [--network=...] [--git=...] [--dir <path>]")
	fmt.Fprintln(out, "  agentbox version")
}
