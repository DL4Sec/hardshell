package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/dl4sec/hardshell/internal/agent"
	"github.com/dl4sec/hardshell/internal/config"
	"github.com/dl4sec/hardshell/internal/driver"
	"github.com/dl4sec/hardshell/internal/provision"
	"github.com/dl4sec/hardshell/internal/release"
	"github.com/dl4sec/hardshell/internal/session"
)

func launchImages(kernel, initrd string, status func(string)) (driver.ImageAssets, string, error) {
	if release.BaseTag == "" {
		return resolveImageAssets(kernel, initrd)
	}
	var assets driver.ImageAssets
	var err error
	assets.KernelPath, err = release.ImageWithStatus("vmlinuz", kernel, status)
	if err != nil {
		return assets, "", err
	}
	assets.InitrdPath, err = release.ImageWithStatus("initramfs.cpio.gz", initrd, status)
	if err != nil {
		return assets, "", err
	}
	return assets, "", nil
}

func confirmVersion(id, installed, detected string, quiet bool) bool {
	if quiet || !session.IsTerminal(int(os.Stdin.Fd())) || !session.IsTerminal(int(os.Stderr.Fd())) {
		return false
	}
	if installed == "" {
		fmt.Fprintf(os.Stderr, "Install newly detected %s %s in HardShell? [y/N] ", id, detected)
	} else {
		fmt.Fprintf(os.Stderr, "Host %s is %s; HardShell has %s. Switch to %s? [y/N] ", id, detected, installed, detected)
	}
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

func maintenance(args []string) int {
	var err error
	switch args[0] {
	case "provision-agent":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: hardshell provision-agent AGENT")
			return 2
		}
		var dir string
		dir, err = provision.Agent(args[1], true)
		if err == nil {
			fmt.Println(dir)
		}
	case "init":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: hardshell init")
			return 2
		}
		p := session.NewProgress(os.Stderr, session.IsTerminal(int(os.Stderr.Fd())), false)
		defer p.Finish()
		p.Step("Initializing HardShell")
		var root string
		root, err = agent.DefaultHostConfigRoot()
		if err == nil {
			err = config.Init(config.FilePath(root))
		}
		if err == nil {
			_, err = provision.SyncWithStatus("", true, nil, nil, p.Update)
		}
		if err != nil {
			p.Fail()
		} else {
			p.Complete("Initialized HardShell")
		}
	case "update":
		if len(args) > 2 || len(args) == 2 && args[1] != "--check" {
			fmt.Fprintln(os.Stderr, "usage: hardshell update [--check]")
			return 2
		}
		if len(args) == 2 {
			err = release.Update(true)
			break
		}
		p := session.NewProgress(os.Stderr, session.IsTerminal(int(os.Stderr.Fd())), false)
		defer p.Finish()
		p.Step("Checking latest release")
		var tag string
		var updated bool
		tag, updated, err = release.UpdateWithStatus(false, p.Update)
		if err != nil {
			p.Fail()
		} else {
			if updated {
				p.Complete(fmt.Sprintf("Updated hardshell %s -> %s", release.Version, tag))
			} else {
				p.Complete(fmt.Sprintf("HardShell %s is up to date", release.Version))
			}
		}
	case "refresh":
		id := ""
		if len(args) == 3 && args[1] == "--agent" && args[2] != "" {
			id = args[2]
		} else if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: hardshell refresh [--agent <id>]")
			return 2
		}
		if release.BaseTag == "" {
			err = fmt.Errorf("source build: run make guest to refresh local assets")
		} else {
			p := session.NewProgress(os.Stderr, session.IsTerminal(int(os.Stderr.Fd())), false)
			defer p.Finish()
			p.Step("Checking guest image")
			_, _, err = launchImages("", "", p.Update)
			if err != nil {
				p.Fail()
			} else {
				var refreshedVer string
				if id != "" {
					p.Step("Refreshing " + id)
					refreshedVer, err = provision.RefreshAgentWithStatus(id, p.Update)
				}
				if err != nil {
					p.Fail()
				} else if id != "" {
					p.Complete(fmt.Sprintf("Refreshed %s %s", id, refreshedVer))
				} else {
					p.Complete("Guest images verified")
				}
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, session.ErrorLine(session.IsTerminal(int(os.Stderr.Fd())), "%v", err))
		return 1
	}
	return 0
}
