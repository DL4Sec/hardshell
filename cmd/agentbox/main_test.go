package main

import "testing"

func TestResolveAgentID(t *testing.T) {
	id, err := resolveAgentID("", true, false)
	if err != nil || id != "claude" {
		t.Fatalf("expected claude, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("", false, true)
	if err != nil || id != "opencode" {
		t.Fatalf("expected opencode, got %q (err=%v)", id, err)
	}

	id, err = resolveAgentID("claude", false, false)
	if err != nil || id != "claude" {
		t.Fatalf("expected claude, got %q (err=%v)", id, err)
	}

	if _, err := resolveAgentID("claude", false, true); err == nil {
		t.Fatal("expected error when specifying multiple agent flags")
	}
}
