package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dl4sec/hardshell/internal/agent"
	"github.com/dl4sec/hardshell/internal/config"
	"github.com/dl4sec/hardshell/internal/driver"
	"github.com/dl4sec/hardshell/internal/hardening"
	"github.com/dl4sec/hardshell/internal/provision"
	"github.com/dl4sec/hardshell/internal/release"
	"github.com/dl4sec/hardshell/internal/session"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return 2
	}

	switch args[0] {
	case "config":
		if err := configCommand(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "%v", err))
			return 2
		}
		return 0
	case "init", "update", "refresh", "provision-agent":
		return maintenance(args)
	case "run":
		return runSubcommand(args[1:])
	case "--claude":
		return runSubcommand(append([]string{"--claude", "--"}, args[1:]...))
	case "--opencode":
		return runSubcommand(append([]string{"--opencode", "--"}, args[1:]...))
	case "--codex":
		return runSubcommand(append([]string{"--codex", "--"}, args[1:]...))
	case "shell":
		return launch(args[1:], true)
	case "version", "--version", "-v":
		fmt.Printf("hardshell %s\n", release.Version)
		return 0
	case "help", "--help", "-h":
		printUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "%s\n\n", session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "unknown command %q", args[0]))
		printUsage(os.Stderr)
		return 2
	}
}

func runSubcommand(args []string) int {
	return launch(args, false)
}

func launch(args []string, shell bool) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var diagnostics strings.Builder
	fs.SetOutput(&diagnostics)

	workDirFlag := fs.String("dir", ".", "Host workspace directory to mount at /workspace")
	agentFlag := fs.String("agent", "", "Coding agent ID from registry (claude, opencode, codex)")
	claudeFlag := fs.Bool("claude", false, "Shorthand for --agent=claude")
	opencodeFlag := fs.Bool("opencode", false, "Shorthand for --agent=opencode")
	codexFlag := fs.Bool("codex", false, "Shorthand for --agent=codex")
	profileFlag := fs.String("profile", "", "Named host sandbox profile")
	interactiveFlag := fs.Bool("i", false, "Run in interactive PTY mode")
	interactiveLongFlag := fs.Bool("interactive", false, "Run in interactive PTY mode")
	kernelFlag := fs.String("kernel", "", "Path to guest Linux kernel image (vmlinuz)")
	initrdFlag := fs.String("initrd", "", "Path to guest initramfs image (initramfs.cpio.gz)")
	quietFlag := fs.Bool("q", false, "Hide startup progress")
	fs.BoolVar(quietFlag, "quiet", false, "Hide startup progress")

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
		k := strings.TrimPrefix(err.Error(), "flag provided but not defined: -")
		switch k {
		case "git", "network", "memory", "cpus":
			field := k
			if k == "memory" {
				field = "memory_mb"
			}
			fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "--%s was removed. Use 'hardshell config profile set NAME %s VALUE', then launch with --profile NAME.", k, field))
			return 2
		}
		fmt.Fprint(os.Stderr, diagnostics.String())
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if !hasDashDash {
		passthroughArgs = fs.Args()
	}

	selectedAgentID, err := resolveAgentID(*agentFlag, *claudeFlag, *opencodeFlag, *codexFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "%v", err))
		return 2
	}

	if shell {
		if selectedAgentID != "" || len(passthroughArgs) > 0 {
			fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "shell takes no agent or command"))
			return 2
		}
		passthroughArgs = []string{"/bin/sh", "-l"}
	}

	resolvedDir, err := resolveWorkspaceDir(*workDirFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "%v", err))
		return 1
	}

	root, err := agent.DefaultHostConfigRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	path := config.FilePath(root)
	if err := config.Init(path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := checkWorkspace(resolvedDir, root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	policy, err := resolveConfig(path, *profileFlag, selectedAgentID)
	if err != nil {
		fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "%v", err))
		return 2
	}
	netPolicy, gitPolicy := hardening.NetworkPolicy(policy.Network), hardening.GitPolicy(policy.Git)
	resources := driver.VMResources{CPUs: policy.CPUs, MemoryMiB: policy.Memory}
	quiet := policy.Quiet
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "q" || f.Name == "quiet" {
			quiet = *quietFlag
		}
	})
	stderrTTY := session.IsTerminal(int(os.Stderr.Fd()))
	p := session.NewProgress(os.Stderr, stderrTTY, quiet)
	defer p.Finish()
	// fail marks the active step as failed, then prints the error below it.
	fail := func(code int, format string, args ...any) int {
		p.Fail()
		p.Finish()
		fmt.Fprintln(os.Stderr, session.ErrorLine(stderrTTY, format, args...))
		return code
	}

	p.Step("Checking guest image")
	assets, toolchainDir, err := launchImages(*kernelFlag, *initrdFlag, p.Update)
	if err != nil {
		return fail(1, "%v", err)
	}

	if release.BaseTag != "" {
		p.Step("Syncing host agents")
		decide := func(id, installed, detected string) bool {
			var approved bool
			p.WithPaused(func() {
				approved = confirmVersion(id, installed, detected, quiet)
			})
			return approved
		}
		toolchainDir, err = provision.SyncWithStatus(selectedAgentID, false, decide, func(err error) { p.Logf("%s", session.WarnLine(stderrTTY, "%v", err)) }, p.Update)
		if err != nil {
			return fail(1, "%v", err)
		}
	}
	p.Done()

	eng := hardening.NewEngine()

	if netPolicy == hardening.NetworkAgentOnly {
		p.Step("Starting egress proxy")
	}
	var rules hardening.EgressPolicy
	if policy.Egress != nil {
		rules = *policy.Egress
	}
	proxyAddr, cleanupProxy, err := eng.StartEgressProxy(netPolicy, rules)
	if err != nil {
		return fail(1, "failed to start egress proxy: %v", err)
	}
	defer cleanupProxy()
	p.Done()

	var extraMounts []driver.MountSpec
	if toolchainDir != "" {
		extraMounts = append(extraMounts, driver.MountSpec{
			Tag:       "hardshell_toolchain",
			HostPath:  toolchainDir,
			GuestPath: "/opt/hardshell",
			ReadOnly:  true,
		})
	}

	interactive := shell || *interactiveFlag || *interactiveLongFlag
	var spec driver.GuestBootSpec
	var mounts []driver.MountSpec
	var ruleBindings map[string]string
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
			p.Logf("%s", session.WarnLine(stderrTTY, "%s", w))
		}

		// Inject global sandbox boundary rules into isolated host agent config dir (never into /workspace)
		if len(prepared.Mounts) > 0 && profile.GlobalRuleRel != "" {
			sessionDir, err := os.MkdirTemp(root, "session-")
			if err != nil {
				return fail(1, "%v", err)
			}
			defer os.RemoveAll(sessionDir)
			const guestSession = "/run/hardshell/session"
			if _, err := session.StageAgentRules(sessionDir,
				prepared.Mounts[0].HostPath,
				profile.GlobalRuleRel,
				policy.Effective, policy.Egress,
			); err != nil {
				return fail(1, "stage agent rules: %v", err)
			}
			extraMounts = append(extraMounts, driver.MountSpec{Tag: "session_files", HostPath: sessionDir, GuestPath: guestSession, ReadOnly: true})
			ruleBindings = map[string]string{filepath.Join(prepared.Mounts[0].GuestPath, profile.GlobalRuleRel): guestSession + "/agent-rules.md"}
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
		spec.FileBindings = ruleBindings
		p.Done()
	} else {
		if len(passthroughArgs) == 0 {
			return fail(2, "error: missing agent flag (--claude, --opencode, --codex) or command (hardshell run -- <cmd> [args...])")
		}
		mounts, err = eng.BuildMounts(gitPolicy, resolvedDir, extraMounts)
		if err != nil {
			return fail(1, "failed to build mounts: %v", err)
		}
		scopedEnv := hardening.FilterGitEnv(nil)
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
				p.Complete("Started " + launchName)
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

	preEscapes, preEscapeErr := eng.VerifyWorkspaceSymlinks(resolvedDir)

	if err := drv.Start(); err != nil {
		cleanupTTY()
		return fail(1, "failed to start VM: %v", err)
	}

	exitCode, waitErr := drv.Wait()
	finishProgress() // covers commands that exit without writing any output
	cleanupTTY()

	// Post-session symlink escape verification on /workspace (new or modified symlinks only)
	if escapes, err := eng.VerifyWorkspaceSymlinks(resolvedDir); err == nil {
		if preEscapeErr == nil {
			escapes = hardening.DiffSymlinks(preEscapes, escapes)
		}
		if len(escapes) > 0 {
			fmt.Fprintf(os.Stderr, "\n%s\n", session.WarnLine(stderrTTY, "Detected %d new or modified symlink(s) in /workspace resolving outside the workspace boundary:", len(escapes)))
			for _, esc := range escapes {
				fmt.Fprintf(os.Stderr, "  - %s\n", esc)
			}
		}
	}

	if waitErr != nil {
		fmt.Fprintln(os.Stderr, session.ErrorLine(stderrTTY, "VM execution error: %v", waitErr))
		return exitCode
	}

	return exitCode
}

func resolveAgentID(agentFlag string, claudeFlag, opencodeFlag, codexFlag bool) (string, error) {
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
	if codexFlag {
		count++
		selected = "codex"
	}
	if count > 1 {
		return "", fmt.Errorf("cannot specify multiple agents simultaneously (--agent, --claude, --opencode, --codex)")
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
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil {
		cacheDir := filepath.Join(home, ".cache", "hardshell", "images")
		build, err := resolveSourceBuild(cacheDir)
		if err != nil {
			if fileExists(kernelOverride) && fileExists(initrdOverride) {
				return driver.ImageAssets{KernelPath: kernelOverride, InitrdPath: initrdOverride}, "", nil
			}
			return driver.ImageAssets{}, "", err
		}
		candidates = append(candidates, build)
	}
	candidates = append(candidates, filepath.Join("guest", "out"))

	for _, root := range candidates {
		kPath := filepath.Join(root, "vmlinuz")
		iPath := filepath.Join(root, "initramfs.cpio.gz")
		if kernelOverride != "" {
			kPath = kernelOverride
		}
		if initrdOverride != "" {
			iPath = initrdOverride
		}
		if fileExists(kPath) && fileExists(iPath) {
			tcDir := ""
			if absTC, err := filepath.Abs(filepath.Join(root, "toolchain")); err == nil && dirExists(absTC) {
				tcDir = absTC
			}
			return driver.ImageAssets{
				KernelPath: kPath,
				InitrdPath: iPath,
			}, tcDir, nil
		}
	}

	return driver.ImageAssets{}, "", fmt.Errorf("guest kernel/initramfs not found; run `make guest` first")
}

// Resolve the cache pointer once so all three assets come from one generation,
// even if a concurrent build publishes a new generation during launch.
func resolveSourceBuild(cacheDir string) (string, error) {
	target, err := os.Readlink(filepath.Join(cacheDir, "current"))
	if os.IsNotExist(err) {
		return cacheDir, nil
	}
	if err != nil {
		return "", fmt.Errorf("read source guest build pointer: %w", err)
	}
	if filepath.Dir(target) != "builds" || !strings.HasPrefix(filepath.Base(target), "build-") {
		return "", fmt.Errorf("invalid source guest build pointer %q; run `make guest`", target)
	}
	root, err := filepath.Abs(filepath.Join(cacheDir, target))
	if err != nil {
		return "", err
	}
	if !fileExists(filepath.Join(root, "vmlinuz")) ||
		!fileExists(filepath.Join(root, "initramfs.cpio.gz")) ||
		!dirExists(filepath.Join(root, "toolchain", "bin")) {
		return "", fmt.Errorf("incomplete source guest build %q; run `make guest`", root)
	}
	return root, nil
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
	fmt.Fprintln(out, "  hardshell --claude [agent-args...]")
	fmt.Fprintln(out, "  hardshell --opencode [agent-args...]")
	fmt.Fprintln(out, "  hardshell --codex [agent-args...]")
	fmt.Fprintln(out, "  hardshell run [-q] [--claude | --opencode | --codex | --agent=<id>] [--profile NAME] [--dir PATH] [-- <args...>]")
	fmt.Fprintln(out, "  hardshell run [-i] [--profile NAME] [--dir PATH] -- <command> [args...]")
	fmt.Fprintln(out, "  hardshell shell [--profile NAME] [--dir PATH]")
	fmt.Fprintln(out, "  hardshell config --help")
	fmt.Fprintln(out, "  hardshell init")
	fmt.Fprintln(out, "  hardshell update [--check]")
	fmt.Fprintln(out, "  hardshell refresh [--agent <id>]")
	fmt.Fprintln(out, "  hardshell version")
}
