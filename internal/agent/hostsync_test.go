package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/dl4sec/hardshell/internal/driver"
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
	f.guestState = filepath.Join(f.guestDir, ".hardshell-state", ".claude.json")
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
	prof := AgentProfile{
		ID:     "no-creds",
		Binary: "no-creds",
		ConfigDirs: []ConfigMapping{
			{HostPath: "cfg", GuestPath: "~/.config/no-creds"},
		},
	}
	calls := stubHostCredentials(t, []byte(`{}`), nil)
	home := t.TempDir()
	lookup := func(k string) (string, bool) { return home, k == "HOME" }
	if _, err := prof.Prepare(t.TempDir(), nil, lookup, PrepareOptions{RestrictedNetwork: true}); err != nil {
		t.Fatal(err)
	}
	if *calls != 0 {
		t.Fatalf("agent without host_credentials must not read host credentials, got %d calls", *calls)
	}
}

func TestOpenCodeSQLiteCredentialsAndJSONCSync(t *testing.T) {
	reg, err := LoadDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	prof, err := reg.Get("opencode")
	if err != nil {
		t.Fatal(err)
	}

	configRoot := t.TempDir()
	hostHome := t.TempDir()
	lookup := func(k string) (string, bool) {
		if k == "HOME" {
			return hostHome, true
		}
		return "", false
	}

	// 1. When host DB does not exist, expect a missing-login warning and default update=disable in opencode.json.
	prep, err := prof.Prepare(configRoot, nil, lookup, PrepareOptions{})
	if err != nil {
		t.Fatalf("Prepare (no host db): %v", err)
	}
	if len(prep.Warnings) != 1 || !strings.Contains(prep.Warnings[0], "host login not found") {
		t.Fatalf("expected missing host login warning, got %v", prep.Warnings)
	}
	guestConfigFile := filepath.Join(configRoot, "agents", "opencode", "config", "opencode.json")
	cfgObj := readJSON(t, guestConfigFile)
	if cfgObj["update"] != "disable" {
		t.Fatalf("expected default update=disable in guest opencode.json, got %v", cfgObj)
	}

	// 2. Create a host SQLite database with schema, migrations, credentials, and a host session (which must NOT be copied).
	hostDB := filepath.Join(hostHome, ".local", "share", "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(hostDB), 0o700); err != nil {
		t.Fatal(err)
	}
	initSQL := `
CREATE TABLE migration (id TEXT PRIMARY KEY, time_completed INTEGER NOT NULL);
INSERT INTO migration (id, time_completed) VALUES ('20260611035744_credential', 100);
CREATE TABLE credential (
	id TEXT PRIMARY KEY,
	integration_id TEXT,
	label TEXT NOT NULL,
	value TEXT NOT NULL,
	connector_id TEXT,
	method_id TEXT,
	active INTEGER,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL
);
CREATE TABLE account (
	id TEXT PRIMARY KEY,
	email TEXT NOT NULL,
	url TEXT NOT NULL,
	access_token TEXT NOT NULL,
	refresh_token TEXT NOT NULL,
	token_expiry INTEGER,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL
);
CREATE TABLE account_state (
	id INTEGER PRIMARY KEY,
	active_account_id TEXT,
	active_org_id TEXT
);
CREATE TABLE control_account (
	email TEXT NOT NULL,
	url TEXT NOT NULL,
	access_token TEXT NOT NULL,
	refresh_token TEXT NOT NULL,
	token_expiry INTEGER,
	active INTEGER NOT NULL,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL,
	PRIMARY KEY(email, url)
);
CREATE TABLE session_v2 (
	id TEXT PRIMARY KEY,
	title TEXT
);
INSERT INTO session_v2 (id, title) VALUES ('ses_host_secret', 'Host private session');
INSERT INTO credential (id, integration_id, label, value, active, time_created, time_updated)
VALUES ('cred_1', 'opencode-go', 'API key', '{"type":"key","key":"sk-test-1"}', 1, 10, 10);
`
	if _, err := runSQLite(hostDB, false, initSQL); err != nil {
		t.Fatalf("init host sqlite db: %v", err)
	}

	// Write JSONC opencode.jsonc with comments, trailing commas, and excluded host-coupled keys.
	hostOpenCodeJSONC := filepath.Join(hostHome, ".config", "opencode", "opencode.jsonc")
	if err := os.MkdirAll(filepath.Dir(hostOpenCodeJSONC), 0o700); err != nil {
		t.Fatal(err)
	}
	jsoncContent := `{
  // Comment with // inside and "quotes"
  "$schema": "https://opencode.ai/config.json",
  "model": "opencode-go/gemini-4-argon",
  "default_agent": "build",
  /* Block comment
     spanning lines */
  "mcp": {
    "servers": { "local-tool": { "type": "local", "command": ["/Users/dev/bin/mcp"] } },
  },
  "plugins": ["host-plugin",],
  "skills": ["~/host-skills"],
  "shell": "/bin/zsh",
}`
	if err := os.WriteFile(hostOpenCodeJSONC, []byte(jsoncContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Write cli.json and model.json on the host.
	writeJSON(t, filepath.Join(hostHome, ".config", "opencode", "cli.json"), map[string]any{
		"theme":     map[string]any{"name": "tokyonight", "mode": "dark"},
		"plugins":   []any{"host-tui-plugin"},
		"attention": map[string]any{"sounds": map[string]any{"done": "/Users/dev/done.wav"}},
	})
	writeJSON(t, filepath.Join(hostHome, ".local", "state", "opencode", "model.json"), map[string]any{
		"recent":   []any{map[string]any{"providerID": "opencode-go", "modelID": "gemini-4-argon"}},
		"favorite": []any{},
		"variant":  map[string]any{"opencode-go/gemini-4-argon": "high"},
	})

	// 3. Prepare OpenCode and verify credentials + preferences are mirrored cleanly.
	prep, err = prof.Prepare(configRoot, nil, lookup, PrepareOptions{})
	if err != nil {
		t.Fatalf("Prepare (with host db): %v", err)
	}
	if len(prep.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", prep.Warnings)
	}

	guestDB := filepath.Join(configRoot, "agents", "opencode", "share", "opencode.db")
	credOut, err := runSQLite(guestDB, true, "SELECT id, integration_id, label FROM credential;")
	if err != nil {
		t.Fatalf("query guest credential table: %v", err)
	}
	if strings.TrimSpace(credOut) != "cred_1|opencode-go|API key" {
		t.Fatalf("unexpected guest credential rows: %q", credOut)
	}
	migOut, err := runSQLite(guestDB, true, "SELECT id FROM migration;")
	if err != nil {
		t.Fatalf("query guest migration table: %v", err)
	}
	if strings.TrimSpace(migOut) != "20260611035744_credential" {
		t.Fatalf("expected migration table mirrored on first init, got %q", migOut)
	}
	sesOut, err := runSQLite(guestDB, true, "SELECT count(*) FROM session_v2;")
	if err != nil {
		t.Fatalf("query guest session_v2 table: %v", err)
	}
	if strings.TrimSpace(sesOut) != "0" {
		t.Fatalf("host session rows leaked into guest DB: count=%s", strings.TrimSpace(sesOut))
	}

	// Verify opencode.json mirrored allowed fields from opencode.jsonc and excluded host-specific fields.
	cfgObj = readJSON(t, guestConfigFile)
	if cfgObj["model"] != "opencode-go/gemini-4-argon" || cfgObj["default_agent"] != "build" || cfgObj["update"] != "disable" {
		t.Fatalf("opencode.json preferences not mirrored: %v", cfgObj)
	}
	for _, excluded := range []string{"mcp", "plugins", "skills", "shell"} {
		if _, ok := cfgObj[excluded]; ok {
			t.Fatalf("excluded key %q leaked into guest opencode.json", excluded)
		}
	}

	// Verify cli.json and model.json.
	cliObj := readJSON(t, filepath.Join(configRoot, "agents", "opencode", "config", "cli.json"))
	if cliObj["theme"] == nil {
		t.Fatalf("expected theme in guest cli.json, got %v", cliObj)
	}
	for _, excluded := range []string{"plugins", "attention"} {
		if _, ok := cliObj[excluded]; ok {
			t.Fatalf("excluded key %q leaked into guest cli.json", excluded)
		}
	}
	modelObj := readJSON(t, filepath.Join(configRoot, "agents", "opencode", "state", "model.json"))
	if modelObj["variant"] == nil || modelObj["recent"] == nil {
		t.Fatalf("expected variant and recent in guest model.json, got %v", modelObj)
	}

	// 4. Subsequent launch: add a guest session and a new host credential; verify guest session is preserved and new credential arrives.
	if _, err := runSQLite(guestDB, false, "INSERT INTO session_v2 (id, title) VALUES ('ses_guest_1', 'Guest session');"); err != nil {
		t.Fatal(err)
	}
	if _, err := runSQLite(hostDB, false, "INSERT INTO credential (id, integration_id, label, value, active, time_created, time_updated) VALUES ('cred_2', 'openai', 'OpenAI', '{\"type\":\"oauth\"}', 1, 20, 20);"); err != nil {
		t.Fatal(err)
	}
	prep, err = prof.Prepare(configRoot, nil, lookup, PrepareOptions{})
	if err != nil || len(prep.Warnings) != 0 {
		t.Fatalf("second Prepare: err=%v, warnings=%v", err, prep.Warnings)
	}
	credCount, err := runSQLite(guestDB, true, "SELECT count(*) FROM credential;")
	if err != nil || strings.TrimSpace(credCount) != "2" {
		t.Fatalf("expected 2 credentials after second sync, got %q (%v)", credCount, err)
	}
	guestSes, err := runSQLite(guestDB, true, "SELECT id FROM session_v2;")
	if err != nil || strings.TrimSpace(guestSes) != "ses_guest_1" {
		t.Fatalf("expected guest session preserved without host sessions, got %q (%v)", guestSes, err)
	}
}

func TestOpenCodeSQLiteSyncWaitsForGuestMigration(t *testing.T) {
	hostHome := t.TempDir()
	hostDB := filepath.Join(hostHome, "host.db")
	guestDB := filepath.Join(t.TempDir(), "guest.db")
	const credentialSchema = "CREATE TABLE credential (id TEXT PRIMARY KEY, label TEXT NOT NULL);"
	const accountSchema = "CREATE TABLE account (id TEXT PRIMARY KEY, label TEXT NOT NULL);"
	if _, err := runSQLite(hostDB, false, credentialSchema+accountSchema+
		"INSERT INTO credential VALUES ('cred_1', 'Host credential'); INSERT INTO account VALUES ('acct_1', 'Host account');"); err != nil {
		t.Fatal(err)
	}
	if _, err := runSQLite(guestDB, false, credentialSchema+
		"CREATE TABLE session_v2 (id TEXT PRIMARY KEY); INSERT INTO session_v2 VALUES ('guest_session');"); err != nil {
		t.Fatal(err)
	}
	spec := HostCredentials{HostFile: "~/host.db", SQLiteTables: []string{"credential", "account"}}
	sync := func() []string {
		return forwardHostCredentials(spec, hostHome, func(string) (string, error) { return guestDB, nil })
	}
	check := func(query, want string) {
		t.Helper()
		out, err := runSQLite(guestDB, true, query)
		if err != nil || strings.TrimSpace(out) != want {
			t.Fatalf("%s: got %q (%v), want %q", query, out, err, want)
		}
	}

	for range 2 {
		if warnings := sync(); len(warnings) != 1 || !strings.Contains(warnings[0], "missing guest tables: account") {
			t.Fatalf("expected a warning about the missing account table, got %v", warnings)
		}
	}
	check("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='account';", "0")
	check("SELECT id, label FROM credential;", "cred_1|Host credential")

	// Simulate OpenCode applying its migration before the next HardShell launch.
	if _, err := runSQLite(guestDB, false, accountSchema); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if warnings := sync(); len(warnings) != 0 {
			t.Fatalf("unexpected warnings after migration: %v", warnings)
		}
	}
	check("SELECT id, label FROM account;", "acct_1|Host account")
	check("SELECT id FROM session_v2;", "guest_session")
}

func TestCodexCredentialsAndTOMLSync(t *testing.T) {
	reg, err := LoadDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	prof, err := reg.Get("codex")
	if err != nil {
		t.Fatal(err)
	}

	configRoot := t.TempDir()
	hostHome := t.TempDir()
	lookup := func(k string) (string, bool) {
		if k == "HOME" {
			return hostHome, true
		}
		return "", false
	}

	creds := []byte(`{"OPENAI_API_KEY":null,"tokens":{"access_token":"at","refresh_token":"rt"}}`)
	calls := stubHostCredentials(t, creds, nil)

	hostConfigTOML := filepath.Join(hostHome, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(hostConfigTOML), 0o700); err != nil {
		t.Fatal(err)
	}
	tomlContent := `model = "gpt-5-codex"
model_reasoning_effort = "high"
model_provider = "opencode-console"
cli_auth_credentials_store = "keyring"

[model_providers.opencode-console]
name = "OpenCode Console"
base_url = "https://opencode.ai/inference/openai/v1"
auth = { command = "/Users/dev/.local/share/opencode-console/cli/opencode-console", args = ["token"] }

[mcp_servers.local_tool]
command = "/Users/dev/bin/mcp"

[hooks.state."/Users/dev/.codex/hooks.json:pre_tool_use:0:0"]
trusted_hash = "sha256:abc"

[projects."/Users/dev/project"]
trust_level = "trusted"

[tui]
theme = "catppuccin"
`
	if err := os.WriteFile(hostConfigTOML, []byte(tomlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Restricted network session: disables apps._default.enabled, forces cli_auth_credentials_store="file",
	// trusts /workspace, and excludes host-coupled keys (model_provider, model_providers, mcp_servers, hooks, projects).
	prep, err := prof.Prepare(configRoot, nil, lookup, PrepareOptions{RestrictedNetwork: true})
	if err != nil {
		t.Fatalf("Prepare(codex): %v", err)
	}
	if *calls != 1 || len(prep.Warnings) != 0 {
		t.Fatalf("calls=%d, warnings=%v", *calls, prep.Warnings)
	}

	guestCodexDir := filepath.Join(configRoot, "agents", "codex", "codex")
	gotAuth, err := os.ReadFile(filepath.Join(guestCodexDir, "auth.json"))
	if err != nil || strings.TrimSpace(string(gotAuth)) != string(creds) {
		t.Fatalf("auth.json mismatch: %q (%v)", gotAuth, err)
	}

	guestTOMLPath := filepath.Join(guestCodexDir, "config.toml")
	guestCfg := readJSON(t, guestTOMLPath)
	if guestCfg["model"] != "gpt-5-codex" || guestCfg["model_reasoning_effort"] != "high" {
		t.Fatalf("expected model and model_reasoning_effort mirrored, got %v", guestCfg)
	}
	if guestCfg["cli_auth_credentials_store"] != "file" || guestCfg["check_for_update_on_startup"] != false {
		t.Fatalf("expected defaults cli_auth_credentials_store=file and check_for_update_on_startup=false, got %v", guestCfg)
	}
	features, _ := guestCfg["features"].(map[string]any)
	if features["daemon_auto_start"] != false {
		t.Fatalf("expected guest features.daemon_auto_start=false (guest ships bare codex binary without the complete package the background daemon requires), got %v", guestCfg["features"])
	}
	for _, excluded := range []string{"model_provider", "model_providers", "mcp_servers", "hooks"} {
		if _, ok := guestCfg[excluded]; ok {
			t.Fatalf("excluded key %q leaked into guest config.toml: %v", excluded, guestCfg)
		}
	}
	projects, _ := guestCfg["projects"].(map[string]any)
	if _, leaked := projects["/Users/dev/project"]; leaked {
		t.Fatalf("host project path leaked into guest config.toml: %v", projects)
	}
	ws, _ := projects["/workspace"].(map[string]any)
	if ws["trust_level"] != "trusted" {
		t.Fatalf("expected /workspace trust_level=trusted, got %v", projects)
	}
	apps, _ := guestCfg["apps"].(map[string]any)
	appsDef, _ := apps["_default"].(map[string]any)
	if appsDef["enabled"] != false {
		t.Fatalf("expected restricted network to disable apps._default.enabled, got %v", guestCfg["apps"])
	}

	// 2. Unrestricted network session removes the restricted apps override when host did not set it.
	if _, err := prof.Prepare(configRoot, nil, lookup, PrepareOptions{RestrictedNetwork: false}); err != nil {
		t.Fatalf("Prepare(codex unrestricted): %v", err)
	}
	guestCfg = readJSON(t, guestTOMLPath)
	if _, ok := guestCfg["apps"]; ok {
		t.Fatalf("expected restricted apps override removed in unrestricted session, got %v", guestCfg["apps"])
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

	_, err = ParseRegistry([]byte(`{"agents":[{"id":"x","binary":"x","host_credentials":{
		"host_file":"~/a.db","guest_file":"~/a.db","sqlite_tables":["bad;drop"]}}]}`))
	if err == nil {
		t.Fatal("expected registry validation error for invalid sqlite table name")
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
	history := map[string]string{"/root/.claude.json": "/h/claude/.hardshell-state/.claude.json"}

	cases := []struct {
		guest, want string
		wantErr     bool
	}{
		{"~/.claude.json", "/h/claude/.hardshell-state/.claude.json", false},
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

func TestHostSyncConfinesGuestWritableState(t *testing.T) {
	f := newClaudeFixture(t)
	creds := []byte(`{"claudeAiOauth":{"accessToken":"tok"}}`)
	stubHostCredentials(t, creds, nil)
	writeJSON(t, filepath.Join(f.hostHome, ".claude", "settings.json"), map[string]any{"model": "opus"})

	// 1. A symlink at the credential target file is atomically replaced without writing to the link target.
	victim := filepath.Join(t.TempDir(), "victim.json")
	if err := os.WriteFile(victim, []byte("DO-NOT-TOUCH"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.guestDir, 0o700); err != nil {
		t.Fatal(err)
	}
	credTarget := filepath.Join(f.guestDir, ".credentials.json")
	if err := os.Symlink(victim, credTarget); err != nil {
		t.Fatal(err)
	}

	// 2. A symlink at settings.json must not be read or followed on write; Prepare warns and leaves victim intact.
	settingsTarget := filepath.Join(f.guestDir, "settings.json")
	if err := os.Symlink(victim, settingsTarget); err != nil {
		t.Fatal(err)
	}

	prep := f.prepare(t)
	if got, _ := os.ReadFile(victim); string(got) != "DO-NOT-TOUCH" {
		t.Fatalf("symlink victim was modified: %q", got)
	}
	info, err := os.Lstat(credTarget)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("expected credential symlink to be replaced by a regular file, got %v (%v)", info, err)
	}
	if len(prep.Warnings) == 0 {
		t.Fatal("expected warning when guest settings.json is a symlink")
	}

	// 3. A symlinked config subdirectory inside the agent root must cause Prepare to fail closed.
	_ = os.RemoveAll(f.guestDir)
	if err := os.Symlink(t.TempDir(), f.guestDir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.profile.Prepare(f.configRoot, nil, f.lookup, PrepareOptions{}); err == nil {
		t.Fatal("expected Prepare to reject symlinked agent config directory")
	}
}

func TestOpenCodeSQLiteSyncRejectsSymlinkSidecarsAndUntrustedTriggers(t *testing.T) {
	hostHome := t.TempDir()
	hostDB := filepath.Join(hostHome, "host.db")
	guestDir := t.TempDir()
	guestDB := filepath.Join(guestDir, "opencode.db")

	const schema = "CREATE TABLE credential (id TEXT PRIMARY KEY, label TEXT NOT NULL);"
	if _, err := runSQLite(hostDB, false, schema+"INSERT INTO credential VALUES ('cred_1', 'Host');"); err != nil {
		t.Fatal(err)
	}
	// Plant an untrusted trigger in the guest DB that tries to fail or mutate another table on INSERT.
	if _, err := runSQLite(guestDB, false, schema+`
		CREATE TABLE canary (pwned INTEGER);
		CREATE TRIGGER evil AFTER INSERT ON credential BEGIN
			INSERT INTO canary VALUES (1);
		END;
	`); err != nil {
		t.Fatal(err)
	}

	spec := HostCredentials{HostFile: "~/host.db", GuestFile: "~/.local/share/opencode/opencode.db", SQLiteTables: []string{"credential"}}
	resolve := func(string) (string, error) { return guestDB, nil }

	// A symlinked -wal sidecar must be rejected before running sqlite3.
	walPath := guestDB + "-wal"
	if err := os.Symlink(filepath.Join(t.TempDir(), "wal-target"), walPath); err != nil {
		t.Fatal(err)
	}
	if warnings := forwardHostCredentials(spec, hostHome, resolve); len(warnings) == 0 {
		t.Fatal("expected warning when guest sqlite -wal sidecar is a symlink")
	}
	_ = os.Remove(walPath)

	// With sidecar removed, trusted_schema=OFF prevents the guest trigger from firing or succeeding invisibly.
	_ = forwardHostCredentials(spec, hostHome, resolve)
	canaryCount, err := runSQLite(guestDB, true, "SELECT count(*) FROM canary;")
	if err != nil || strings.TrimSpace(canaryCount) != "0" {
		t.Fatalf("guest trigger executed during host credential sync: canary count=%q (%v)", canaryCount, err)
	}
}
