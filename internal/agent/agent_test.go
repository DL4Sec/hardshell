package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultRegistryAndPrepare(t *testing.T) {
	reg, err := LoadDefaultRegistry()
	if err != nil {
		t.Fatalf("LoadDefaultRegistry failed: %v", err)
	}

	ids := reg.IDs()
	if len(ids) != 3 || ids[0] != "claude" || ids[1] != "codex" || ids[2] != "opencode" {
		t.Fatalf("unexpected registered agent IDs: %v", ids)
	}

	if _, err := reg.Get("nonexistent"); err == nil {
		t.Fatal("expected error for unknown agent ID")
	}

	stubHostCredentials(t, nil, errHostCredentialsNotFound)
	tmpConfigRoot := t.TempDir()
	fakeEnv := map[string]string{
		"HOME":                    t.TempDir(),
		"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat-test",
		"ANTHROPIC_API_KEY":       "sk-ant-test",
		"OPENAI_API_KEY":          "sk-openai-test",
		"AWS_SECRET_ACCESS_KEY":   "should-not-leak",
		"SSH_AUTH_SOCK":           "/tmp/ssh.sock",
	}
	lookup := func(k string) (string, bool) {
		v, ok := fakeEnv[k]
		return v, ok
	}

	// Verify Claude profile preparation
	claudeProf, err := reg.Get("claude")
	if err != nil {
		t.Fatalf("Get(claude): %v", err)
	}
	prepClaude, err := claudeProf.Prepare(tmpConfigRoot, []string{"--help"}, lookup, PrepareOptions{})
	if err != nil {
		t.Fatalf("Prepare(claude): %v", err)
	}

	if prepClaude.Binary != "claude" {
		t.Fatalf("expected binary 'claude', got %q", prepClaude.Binary)
	}
	if len(prepClaude.Mounts) != 1 || prepClaude.Mounts[0].GuestPath != "/root/.claude" {
		t.Fatalf("unexpected claude mounts: %+v", prepClaude.Mounts)
	}
	if prepClaude.Env["ANTHROPIC_API_KEY"] != "sk-ant-test" {
		t.Fatalf("expected ANTHROPIC_API_KEY to be passed through, got %+v", prepClaude.Env)
	}
	if prepClaude.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-ant-oat-test" {
		t.Fatalf("expected CLAUDE_CODE_OAUTH_TOKEN to be passed through, got %+v", prepClaude.Env)
	}
	if prepClaude.Env["DISABLE_AUTOUPDATER"] != "1" {
		t.Fatalf("expected DISABLE_AUTOUPDATER=1 for claude, got %+v", prepClaude.Env)
	}
	if _, leaked := prepClaude.Env["AWS_SECRET_ACCESS_KEY"]; leaked {
		t.Fatal("AWS_SECRET_ACCESS_KEY leaked into guest env")
	}
	if target, ok := prepClaude.Symlinks["/root/.claude.json"]; !ok || target != "/root/.claude/.hardshell-state/.claude.json" {
		t.Fatalf("unexpected claude history symlinks: %+v", prepClaude.Symlinks)
	}
	expectedStateFile := filepath.Join(tmpConfigRoot, "agents", "claude", "claude", ".hardshell-state", ".claude.json")
	if _, err := os.Stat(expectedStateFile); err != nil {
		t.Fatalf("expected initialized history file at %s: %v", expectedStateFile, err)
	}

	// Verify OpenCode profile preparation
	opencodeProf, err := reg.Get("opencode")
	if err != nil {
		t.Fatalf("Get(opencode): %v", err)
	}
	prepOpenCode, err := opencodeProf.Prepare(tmpConfigRoot, nil, lookup, PrepareOptions{})
	if err != nil {
		t.Fatalf("Prepare(opencode): %v", err)
	}
	if len(prepOpenCode.Mounts) != 3 || prepOpenCode.Mounts[0].GuestPath != "/root/.config/opencode" {
		t.Fatalf("unexpected opencode mounts: %+v", prepOpenCode.Mounts)
	}
	if prepOpenCode.Mounts[1].GuestPath != "/root/.local/share/opencode" || prepOpenCode.Mounts[2].GuestPath != "/root/.local/state/opencode" {
		t.Fatalf("expected share and state mounts for opencode, got: %+v", prepOpenCode.Mounts)
	}
	if prepOpenCode.Env["OPENAI_API_KEY"] != "sk-openai-test" || prepOpenCode.Env["ANTHROPIC_API_KEY"] != "sk-ant-test" {
		t.Fatalf("unexpected opencode env: %+v", prepOpenCode.Env)
	}
}
