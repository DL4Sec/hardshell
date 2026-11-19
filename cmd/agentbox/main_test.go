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

func TestParseMemoryMiB(t *testing.T) {
	cases := []struct {
		in      string
		want    uint64
		wantErr bool
	}{
		{"", 0, false},
		{"4096", 4096, false},
		{"512M", 512, false},
		{"512m", 512, false},
		{"4G", 4096, false},
		{"4g", 4096, false},
		{"1.5G", 0, true},
		{"0", 0, true},
		{"0G", 0, true},
		{"-1", 0, true},
		{"4T", 0, true},
		{"G", 0, true},
		{"abc", 0, true},
		{"18014398509481985G", 0, true}, // overflows uint64 MiB
	}
	for _, c := range cases {
		got, err := parseMemoryMiB(c.in)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("parseMemoryMiB(%q) = (%d, %v), want (%d, wantErr=%v)", c.in, got, err, c.want, c.wantErr)
		}
	}
}
