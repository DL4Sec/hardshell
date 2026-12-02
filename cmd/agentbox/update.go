package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/dl4sec/agentbox/internal/driver"
	"github.com/dl4sec/agentbox/internal/provision"
	"github.com/dl4sec/agentbox/internal/release"
	"github.com/dl4sec/agentbox/internal/session"
)

func launchImages(kernel, initrd string) (driver.ImageAssets, string, error) {
	if release.BaseTag == "" {
		return resolveImageAssets(kernel, initrd)
	}
	var assets driver.ImageAssets
	var err error
	assets.KernelPath, err = release.Image("vmlinuz", kernel)
	if err != nil {
		return assets, "", err
	}
	assets.InitrdPath, err = release.Image("initramfs.cpio.gz", initrd)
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
		fmt.Fprintf(os.Stderr, "Install newly detected %s %s in AgentBox? [y/N] ", id, detected)
	} else {
		fmt.Fprintf(os.Stderr, "Host %s is %s; AgentBox has %s. Switch to %s? [y/N] ", id, detected, installed, detected)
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
			fmt.Fprintln(os.Stderr, "usage: agentbox provision-agent AGENT")
			return 2
		}
		var dir string
		dir, err = provision.Agent(args[1], true)
		if err == nil {
			fmt.Println(dir)
		}
	case "install-agents":
		if len(args) != 1 {
			return 2
		}
		_, err = provision.Sync("", true, nil, nil)
	case "update":
		if len(args) > 2 || len(args) == 2 && args[1] != "--check" {
			fmt.Fprintln(os.Stderr, "usage: agentbox update [--check]")
			return 2
		}
		err = release.Update(len(args) == 2)
	case "refresh":
		id := ""
		if len(args) == 3 && args[1] == "--agent" && args[2] != "" {
			id = args[2]
		} else if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: agentbox refresh [--agent <id>]")
			return 2
		}
		if release.BaseTag == "" {
			err = fmt.Errorf("source build: run make guest to refresh local assets")
		} else {
			_, _, err = launchImages("", "")
			if err == nil && id != "" {
				err = provision.RefreshAgent(id)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "[agentbox]", err)
		return 1
	}
	return 0
}
