package main

import "testing"

func TestResolveAgentID(t *testing.T) {
	id, err := resolveAgentID("", true, false, false)
	if err != nil || id != "claude" {
		t.Fatalf("expected claude, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("", false, true, false)
	if err != nil || id != "opencode" {
		t.Fatalf("expected opencode, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("", false, false, true)
	if err != nil || id != "codex" {
		t.Fatalf("expected codex, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("claude", false, false, false)
	if err != nil || id != "claude" {
		t.Fatalf("expected claude, got %q (err=%v)", id, err)
	}

	if _, err := resolveAgentID("claude", false, true, false); err == nil {
		t.Fatal("expected error when specifying multiple agent flags")
	}
}

func TestRemovedPolicyFlagsFailBeforeBoot(t *testing.T) {
	for _, flag := range []string{"--git=local-only", "--network=offline", "--memory=4G", "--cpus=2"} {
		if got := run([]string{"shell", flag}); got != 2 {
			t.Errorf("%s: got %d", flag, got)
		}
	}
}
