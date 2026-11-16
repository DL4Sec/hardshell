package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/dl4sec/agentbox/internal/driver"
)

const version = "0.1.0-phase1"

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

func runSubcommand(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	workDirFlag := fs.String("dir", ".", "Host workspace directory to mount at /workspace")
	kernelFlag := fs.String("kernel", "", "Path to guest Linux kernel image (vmlinuz)")
	initrdFlag := fs.String("initrd", "", "Path to guest initramfs image (initramfs.cpio.gz)")

	// Split flags before "--" if explicitly provided
	flagArgs := args
	var cmdArgs []string
	for i, a := range args {
		if a == "--" {
			flagArgs = args[:i]
			cmdArgs = args[i+1:]
			break
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(cmdArgs) == 0 {
		cmdArgs = fs.Args()
	}
	if len(cmdArgs) == 0 {
		fmt.Fprintln(os.Stderr, "[agentbox] error: missing command to execute inside guest (usage: agentbox run -- <cmd> [args...])")
		return 2
	}

	absDir, err := filepath.Abs(*workDirFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] error resolving workspace path %q: %v\n", *workDirFlag, err)
		return 1
	}
	resolvedDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] error evaluating workspace symlinks %q: %v\n", absDir, err)
		return 1
	}
	info, err := os.Stat(resolvedDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "[agentbox] workspace path %q is not a valid directory\n", resolvedDir)
		return 1
	}

	assets, err := resolveImageAssets(*kernelFlag, *initrdFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] %v\n", err)
		return 1
	}

	mounts := []driver.MountSpec{
		{
			Tag:       "workspace",
			HostPath:  resolvedDir,
			GuestPath: "/workspace",
			ReadOnly:  false,
		},
	}

	spec := driver.GuestBootSpec{
		AgentBinary: cmdArgs[0],
		AgentArgs:   cmdArgs[1:],
		WorkDir:     "/workspace",
		Env:         map[string]string{},
		GitMode:     "unrestricted",
		Interactive: false,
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

	if err := drv.Init(assets, mounts, spec); err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] failed to configure VM: %v\n", err)
		return 1
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		if _, ok := <-sigCh; ok {
			_ = drv.Stop()
		}
	}()

	if err := drv.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] failed to start VM: %v\n", err)
		return 1
	}

	exitCode, err := drv.Wait()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agentbox] VM execution error: %v\n", err)
		return exitCode
	}

	return exitCode
}

func resolveImageAssets(kernelOverride, initrdOverride string) (driver.ImageAssets, error) {
	if kernelOverride != "" && initrdOverride != "" {
		return driver.ImageAssets{
			KernelPath: kernelOverride,
			InitrdPath: initrdOverride,
		}, nil
	}

	var candidates []driver.ImageAssets
	if home, err := os.UserHomeDir(); err == nil {
		cacheDir := filepath.Join(home, ".cache", "agentbox", "images")
		candidates = append(candidates, driver.ImageAssets{
			KernelPath: filepath.Join(cacheDir, "vmlinuz"),
			InitrdPath: filepath.Join(cacheDir, "initramfs.cpio.gz"),
		})
	}
	candidates = append(candidates, driver.ImageAssets{
		KernelPath: filepath.Join("guest", "out", "vmlinuz"),
		InitrdPath: filepath.Join("guest", "out", "initramfs.cpio.gz"),
	})

	for _, c := range candidates {
		kPath := c.KernelPath
		iPath := c.InitrdPath
		if kernelOverride != "" {
			kPath = kernelOverride
		}
		if initrdOverride != "" {
			iPath = initrdOverride
		}
		if fileExists(kPath) && fileExists(iPath) {
			return driver.ImageAssets{
				KernelPath: kPath,
				InitrdPath: iPath,
			}, nil
		}
	}

	return driver.ImageAssets{}, fmt.Errorf("guest kernel/initramfs not found; run ./guest/build_alpine.sh first")
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func printUsage(out *os.File) {
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  agentbox run [--dir <path>] -- <command> [args...]")
	fmt.Fprintln(out, "  agentbox version")
}
