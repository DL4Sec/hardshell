package session

import (
	"os"
	"strings"
	"testing"
)

func TestInjectGlobalAgentRulesIdempotentAndPreservesUserContent(t *testing.T) {
	cfgDir := t.TempDir()
	rulePath := "CLAUDE.md"

	// 1. Fresh injection
	writtenPath, err := InjectGlobalAgentRules(cfgDir, rulePath, "agent-only", "read-only")
	if err != nil {
		t.Fatalf("InjectGlobalAgentRules(1): %v", err)
	}

	content1, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("ReadFile(1): %v", err)
	}
	if !strings.Contains(string(content1), `Egress policy is "agent-only"`) {
		t.Fatalf("missing network policy in content: %s", string(content1))
	}

	// 2. Append custom user instructions and re-inject with updated policy
	withUserNotes := string(content1) + "\n# User Custom Preferences\nAlways use gofmt.\n"
	if err := os.WriteFile(writtenPath, []byte(withUserNotes), 0o600); err != nil {
		t.Fatalf("WriteFile(user notes): %v", err)
	}

	if _, err := InjectGlobalAgentRules(cfgDir, rulePath, "offline", "local-only"); err != nil {
		t.Fatalf("InjectGlobalAgentRules(2): %v", err)
	}

	content2, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("ReadFile(2): %v", err)
	}
	str2 := string(content2)
	if !strings.Contains(str2, `Egress policy is "offline"`) || !strings.Contains(str2, `Git policy is "local-only"`) {
		t.Fatalf("expected updated policy in rules, got:\n%s", str2)
	}
	if !strings.Contains(str2, "# User Custom Preferences\nAlways use gofmt.") {
		t.Fatalf("expected user notes to be preserved, got:\n%s", str2)
	}
	if strings.Count(str2, ruleBlockBegin) != 1 {
		t.Fatalf("expected exactly 1 AGENTBOX block, got %d", strings.Count(str2, ruleBlockBegin))
	}
}
