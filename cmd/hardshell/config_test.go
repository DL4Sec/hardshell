package main

import (
	"github.com/dl4sec/hardshell/internal/config"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigWorkflowAndAgentPreview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cmd := func(args ...string) {
		t.Helper()
		if err := configCommand(args); err != nil {
			t.Fatal(err)
		}
	}
	cmd("init", "--global")
	cmd("profile", "add", "work", "--from", "agent-only")
	cmd("profile", "set", "work", "memory_mb", "4096")
	cmd("profile", "default", "work")
	p := config.FilePath(filepath.Join(home, ".config", "hardshell"))
	cmd("set", "--global", "hardening.allowed_domains", "[]")
	for _, agent := range []string{"", "claude", "opencode"} {
		r, err := resolveConfig(p, "", agent)
		if err != nil {
			t.Fatal(err)
		}
		if r.Profile != "work" || r.Memory != 4096 || r.Egress == nil || (len(r.Egress.Allowed) == 0) != (agent == "") || len(r.Egress.ConnectorBlocks) == 0 {
			t.Fatalf("incorrect %s preview: %+v", agent, r)
		}
	}
	for _, content := range []string{"version: 1\noverrides: {network: offline}", "not: [valid YAML"} {
		dir := t.TempDir()
		t.Chdir(dir)
		if err := os.WriteFile(filepath.Join(dir, ".hardshell.yaml"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := resolveConfig(p, "", "claude")
		if err != nil || r.Profile != "work" || r.Network != "agent-only" || r.Memory != 4096 {
			t.Fatalf("project changed configuration: %+v %v", r, err)
		}
	}
	if err := configCommand([]string{"profile", "remove", "work"}); err == nil {
		t.Fatal("removed default")
	}
}
