package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/dl4sec/agentbox/internal/driver"
)

// stubHostCredentials replaces the platform reader for the duration of a test,
// so tests never hit the real Keychain or ~/.claude. It returns a call counter.
func stubHostCredentials(t *testing.T, blob []byte, err error) *int {
	t.Helper()
	calls := 0
	orig := readHostCredentials
	readHostCredentials = func(HostCredentials, string) ([]byte, error) {
		calls++
		return blob, err
	}
	t.Cleanup(func() { readHostCredentials = orig })
	return &calls
}

func writeJSON(t *testing.T, p string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, p string) map[string]any {
	t.Helper()
	obj, err := readJSONObject(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return obj
}

type claudeFixture struct {
	profile    AgentProfile
	configRoot string
	hostHome   string
	lookup     func(string) (string, bool)
	guestDir   string // host backing dir of guest ~/.claude
	guestState string // host backing file of guest ~/.claude.json
}

func newClaudeFixture(t *testing.T) claudeFixture {
	t.Helper()
	reg, err := LoadDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	prof, err := reg.Get("claude")
	if err != nil {
		t.Fatal(err)
	}
	f := claudeFixture{profile: prof, configRoot: t.TempDir(), hostHome: t.TempDir()}
	f.lookup = func(k string) (string, bool) {
		if k == "HOME" {
			return f.hostHome, true
		}
		return "", false
	}
	f.guestDir = filepath.Join(f.configRoot, "agents", "claude", "claude")
	f.guestState = filepath.Join(f.guestDir, ".agentbox-state", ".claude.json")
	return f
}

func (f claudeFixture) prepare(t *testing.T) PreparedAgent {
	t.Helper()
	return f.prepareWith(t, PrepareOptions{})
}

func (f claudeFixture) prepareWith(t *testing.T, opts PrepareOptions) PreparedAgent {
	t.Helper()
	prep, err := f.profile.Prepare(f.configRoot, nil, f.lookup, opts)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return prep
}

func TestForwardHostCredentials(t *testing.T) {
	f := newClaudeFixture(t)
	creds := []byte(`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r","expiresAt":1}}`)
	calls := stubHostCredentials(t, append(creds, '\n'), nil)

	prep := f.prepare(t)
	if *calls != 1 {
		t.Fatalf("expected 1 credential read, got %d", *calls)
	}
	if len(prep.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", prep.Warnings)
	}
	target := filepath.Join(f.guestDir, ".credentials.json")
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(creds)+"\n" {
		t.Fatalf("credential content mismatch: %q", got)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600, got %v", info.Mode().Perm())
	}
}

func TestForwardHostCredentialsFailuresAreWarnings(t *testing.T) {
	cases := map[string]struct {
		blob []byte
		err  error
	}{
		"not found":    {nil, errHostCredentialsNotFound},
		"read error":   {nil, errors.New("user denied")},
		"invalid json": {[]byte("not-json"), nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newClaudeFixture(t)
			target := filepath.Join(f.guestDir, ".credentials.json")
			if err := os.MkdirAll(f.guestDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(`{"old":true}`), 0o600); err != nil {
				t.Fatal(err)
			}
			stubHostCredentials(t, tc.blob, tc.err)

			prep := f.prepare(t)
			if len(prep.Warnings) == 0 {
				t.Fatal("expected a warning")
			}
			got, _ := os.ReadFile(target)
			if string(got) != `{"old":true}` {
				t.Fatalf("existing guest credentials were modified: %q", got)
			}
		})
	}
}

func TestAgentWithoutHostCredentialsNeverReads(t *testing.T) {
	reg, err := LoadDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	prof, err := reg.Get("opencode")
	if err != nil {
		t.Fatal(err)
	}
	calls := stubHostCredentials(t, []byte(`{}`), nil)
	home := t.TempDir()
	lookup := func(k string) (string, bool) { return home, k == "HOME" }
	if _, err := prof.Prepare(t.TempDir(), nil, lookup, PrepareOptions{RestrictedNetwork: true}); err != nil {
		t.Fatal(err)
	}
	if *calls != 0 {
		t.Fatalf("opencode must not read host credentials, got %d calls", *calls)
	}
}

func TestHostSyncMirrorsAllowlistedKeys(t *testing.T) {
	f := newClaudeFixture(t)
	stubHostCredentials(t, nil, errHostCredentialsNotFound)

	writeJSON(t, filepath.Join(f.hostHome, ".claude.json"), map[string]any{
		"hasCompletedOnboarding":      true,
		"hasSeenAutoModeEntryWarning": true, // auto-mode opt-in dialog dismissal
		"theme":                       "light",
		"oauthAccount":                map[string]any{"emailAddress": "dev@example.com"},
		"numStartups":                 9007199254740993, // > 2^53: must survive without float rounding
		"machineID":                   "host-machine",
		"githubRepoPaths":             map[string]any{"dev/repo": []any{"/Users/dev/repo"}},
		"mcpServers":                  map[string]any{"x": map[string]any{"command": "/usr/local/bin/x"}},
		"projects":                    map[string]any{"/Users/dev/repo": map[string]any{"hasTrustDialogAccepted": true}},
	})
	writeJSON(t, filepath.Join(f.hostHome, ".claude", "settings.json"), map[string]any{
		"model":       "opus",
		"effortLevel": "high",
		"statusLine":  map[string]any{"type": "command", "command": "~/bin/sl"},
		"hooks":       map[string]any{"PreToolUse": []any{}},
	})
	// Pre-existing guest-only state must be preserved.
	writeJSON(t, f.guestState, map[string]any{
		"userID":    "guest-user",
		"machineID": "guest-machine",
		"projects":  map[string]any{"/workspace": map[string]any{"hasTrustDialogAccepted": false, "x": 1}},
	})

	prep := f.prepare(t)
	if len(prep.Warnings) != 1 { // only the missing-login warning
		t.Fatalf("unexpected warnings: %v", prep.Warnings)
	}

	state := readJSON(t, f.guestState)
	if state["hasCompletedOnboarding"] != true || state["hasSeenAutoModeEntryWarning"] != true || state["theme"] != "light" {
		t.Fatalf("onboarding/dismissal/theme state not mirrored: %v", state)
	}
	if n, _ := state["numStartups"].(json.Number); n.String() != "9007199254740993" {
		t.Fatalf("numStartups not mirrored losslessly: %v", state["numStartups"])
	}
	if acct, _ := state["oauthAccount"].(map[string]any); acct["emailAddress"] != "dev@example.com" {
		t.Fatalf("oauthAccount not mirrored: %v", state)
	}
	if state["userID"] != "guest-user" || state["machineID"] != "guest-machine" {
		t.Fatalf("guest-only keys lost: %v", state)
	}
	for _, k := range []string{"mcpServers", "githubRepoPaths"} {
		if _, ok := state[k]; ok {
			t.Fatalf("excluded key %q leaked into guest", k)
		}
	}
	projects := state["projects"].(map[string]any)
	if _, ok := projects["/Users/dev/repo"]; ok {
		t.Fatal("host project paths must not be synced")
	}
	ws := projects["/workspace"].(map[string]any)
	if ws["hasTrustDialogAccepted"] != false {
		t.Fatal("defaults must not override an existing guest value")
	}

	settings := readJSON(t, filepath.Join(f.guestDir, "settings.json"))
	if settings["model"] != "opus" || settings["effortLevel"] != "high" || settings["statusLine"] == nil {
		t.Fatalf("settings not mirrored: %v", settings)
	}
	if _, ok := settings["hooks"]; ok {
		t.Fatal("hooks must not be synced")
	}

	// Host changes propagate on the next launch.
	writeJSON(t, filepath.Join(f.hostHome, ".claude", "settings.json"), map[string]any{"model": "sonnet"})
	f.prepare(t)
	settings = readJSON(t, filepath.Join(f.guestDir, "settings.json"))
	if settings["model"] != "sonnet" || settings["effortLevel"] != "high" {
		t.Fatalf("expected model update with guest effort kept, got %v", settings)
	}
}

func TestRestrictedNetworkDisablesConnectors(t *testing.T) {
	f := newClaudeFixture(t)
	stubHostCredentials(t, nil, errHostCredentialsNotFound)
	settingsPath := filepath.Join(f.guestDir, "settings.json")
	hostSettings := filepath.Join(f.hostHome, ".claude", "settings.json")
	restricted := PrepareOptions{RestrictedNetwork: true}

	// Restricted forces the override even when the host explicitly enables connectors.
	writeJSON(t, hostSettings, map[string]any{"model": "opus", "disableClaudeAiConnectors": false})
	f.prepareWith(t, restricted)
	s := readJSON(t, settingsPath)
	if s["disableClaudeAiConnectors"] != true || s["model"] != "opus" {
		t.Fatalf("restricted: expected connectors disabled and model kept, got %v", s)
	}

	// Unrestricted with the host not setting the key: the persisted override is removed.
	writeJSON(t, hostSettings, map[string]any{"model": "opus"})
	f.prepare(t)
	s = readJSON(t, settingsPath)
	if _, ok := s["disableClaudeAiConnectors"]; ok {
		t.Fatalf("unrestricted: stale override not removed: %v", s)
	}

	// Unrestricted mirrors an explicit host value.
	writeJSON(t, hostSettings, map[string]any{"disableClaudeAiConnectors": true})
	f.prepare(t)
	s = readJSON(t, settingsPath)
	if s["disableClaudeAiConnectors"] != true {
		t.Fatalf("unrestricted: host value not mirrored: %v", s)
	}
}

func TestRegistryRejectsExcludedOverride(t *testing.T) {
	_, err := ParseRegistry([]byte(`{"agents":[{"id":"x","binary":"x","host_sync":[{
		"host_file":"~/a.json","guest_file":"~/a.json","keys":["*"],
		"exclude_keys":["k"],"restricted_network_overrides":{"k":true}}]}]}`))
	if err == nil {
		t.Fatal("expected registry validation error")
	}
}

func TestSelectSyncKeys(t *testing.T) {
	host := map[string]any{"a": 1, "b": 2, "c": 3}
	cases := []struct {
		name string
		rule HostSyncRule
		want []string
	}{
		{"allowlist skips absent", HostSyncRule{Keys: []string{"a", "zz"}}, []string{"a"}},
		{"allowlist minus exclude", HostSyncRule{Keys: []string{"a", "b"}, ExcludeKeys: []string{"b"}}, []string{"a"}},
		{"wildcard minus exclude", HostSyncRule{Keys: []string{"*"}, ExcludeKeys: []string{"c"}}, []string{"a", "b"}},
		{"no keys", HostSyncRule{}, nil},
	}
	for _, tc := range cases {
		got := selectSyncKeys(tc.rule, host)
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestHostSyncFillsDefaultsOnFreshGuest(t *testing.T) {
	f := newClaudeFixture(t)
	stubHostCredentials(t, nil, errHostCredentialsNotFound)

	f.prepare(t) // no host files at all
	state := readJSON(t, f.guestState)
	ws := state["projects"].(map[string]any)["/workspace"].(map[string]any)
	if ws["hasTrustDialogAccepted"] != true {
		t.Fatalf("expected /workspace trusted by default, got %v", state)
	}
	// The profile's defaults must not be aliased into the guest document.
	ws["hasTrustDialogAccepted"] = false
	d := f.profile.HostSync[0].Defaults["projects"].(map[string]any)["/workspace"].(map[string]any)
	if d["hasTrustDialogAccepted"] != true {
		t.Fatal("profile defaults were mutated")
	}
}

func TestHostSyncCorruptFiles(t *testing.T) {
	f := newClaudeFixture(t)
	stubHostCredentials(t, nil, errHostCredentialsNotFound)

	hostFile := filepath.Join(f.hostHome, ".claude.json")
	if err := os.WriteFile(hostFile, []byte(`{"theme": "li`), 0o600); err != nil {
		t.Fatal(err)
	}
	prep := f.prepare(t)
	if len(prep.Warnings) != 2 {
		t.Fatalf("expected login + corrupt host warnings, got %v", prep.Warnings)
	}

	// A corrupt guest file is left untouched rather than reset.
	if err := os.WriteFile(f.guestState, []byte(`{"broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, hostFile, map[string]any{"theme": "dark"})
	prep = f.prepare(t)
	if len(prep.Warnings) != 2 {
		t.Fatalf("expected login + corrupt guest warnings, got %v", prep.Warnings)
	}
	got, _ := os.ReadFile(f.guestState)
	if string(got) != `{"broken` {
		t.Fatalf("corrupt guest file was overwritten: %q", got)
	}
}

func TestGuestToHostPath(t *testing.T) {
	mounts := []driver.MountSpec{{HostPath: "/h/claude", GuestPath: "/root/.claude"}}
	history := map[string]string{"/root/.claude.json": "/h/claude/.agentbox-state/.claude.json"}

	cases := []struct {
		guest, want string
		wantErr     bool
	}{
		{"~/.claude.json", "/h/claude/.agentbox-state/.claude.json", false},
		{"~/.claude/settings.json", "/h/claude/settings.json", false},
		{"~/.claude/sub/../.credentials.json", "/h/claude/.credentials.json", false},
		{"~/.claude", "", true},
		{"~/.claude/../.ssh/id_rsa", "", true},
		{"~/.claudex/settings.json", "", true},
		{"/etc/passwd", "", true},
	}
	for _, tc := range cases {
		got, err := guestToHostPath(tc.guest, mounts, history)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s: expected error, got %q", tc.guest, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.guest, got, err, tc.want)
		}
	}
}
