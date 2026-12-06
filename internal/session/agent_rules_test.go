package session

import (
	"github.com/dl4sec/hardshell/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectGlobalAgentRulesIdempotentAndPreservesUserContent(t *testing.T) {
	cfgDir := t.TempDir()
	rulePath := "CLAUDE.md"

	// 1. Fresh injection
	writtenPath, err := StageAgentRules(t.TempDir(), cfgDir, rulePath, config.Effective{Network: "agent-only", Git: "read-only"}, nil)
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
	if err := os.WriteFile(filepath.Join(cfgDir, rulePath), []byte(withUserNotes), 0o600); err != nil {
		t.Fatalf("WriteFile(user notes): %v", err)
	}

	second, err := StageAgentRules(t.TempDir(), cfgDir, rulePath, config.Effective{Network: "offline", Git: "local-only", Profile: "dev"}, nil)
	if err != nil {
		t.Fatalf("InjectGlobalAgentRules(2): %v", err)
	}

	first, err := os.ReadFile(writtenPath)
	if err != nil || string(first) != string(content1) {
		t.Fatal("concurrent launch overwrote first session's rules")
	}
	content2, err := os.ReadFile(second)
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
		t.Fatalf("expected exactly 1 HARDSHELL block, got %d", strings.Count(str2, ruleBlockBegin))
	}
}
