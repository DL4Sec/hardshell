package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dl4sec/hardshell/internal/driver"
	toml "github.com/pelletier/go-toml/v2"
)

// errHostCredentialsNotFound signals that the host agent is not logged in.
var errHostCredentialsNotFound = errors.New("host credentials not found")

// readHostCredentials returns the host agent's raw credential blob. It is a
// variable so tests can stub it and never touch the real Keychain or home dir.
// The platform implementation lives in hostcreds_darwin.go / hostcreds_other.go.
var readHostCredentials = readHostCredentialsPlatform

// syncHostSQLiteCredentials mirrors the credential tables listed in spec from
// the host SQLite database into the guest SQLite database. It is a variable so
// tests can stub it when needed.
var syncHostSQLiteCredentials = syncHostSQLiteCredentialsDefault

// resolveHostHome returns the host user's home, preferring $HOME from lookupEnv
// so tests can redirect it.
func resolveHostHome(lookupEnv func(string) (string, bool)) (string, error) {
	if home, ok := lookupEnv("HOME"); ok && home != "" {
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve host home dir: %w", err)
	}
	return home, nil
}

// expandHostPath converts a leading "~/" to the host home directory.
func expandHostPath(p, hostHome string) string {
	if p == "~" {
		return hostHome
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(hostHome, strings.TrimPrefix(p, "~/"))
	}
	return p
}

// guestToHostPath maps a guest file path to the host file backing it: either a
// history file (symlinked into .hardshell-state) or a file under a VirtioFS
// config mount. Paths outside those mappings are rejected.
func guestToHostPath(guestFile string, mounts []driver.MountSpec, historyHostFiles map[string]string) (string, error) {
	g := path.Clean(ExpandGuestPath(guestFile))
	if hostFile, ok := historyHostFiles[g]; ok {
		return hostFile, nil
	}
	for _, m := range mounts {
		prefix := path.Clean(m.GuestPath) + "/"
		if !strings.HasPrefix(g, prefix) {
			continue
		}
		rel := strings.TrimPrefix(g, prefix)
		if rel == "" || rel == ".." || strings.HasPrefix(rel, "../") {
			break
		}
		return filepath.Join(m.HostPath, filepath.FromSlash(rel)), nil
	}
	return "", fmt.Errorf("guest path %q is not backed by an agent config mount or history file", guestFile)
}

// forwardHostCredentials copies the host login into the guest-backing credential
// file or SQLite database. Failures are returned as warnings: the guest can
// still authenticate manually inside the session.
func forwardHostCredentials(spec HostCredentials, hostHome string, resolve func(string) (string, error)) []string {
	target, err := resolve(spec.GuestFile)
	if err != nil {
		return []string{fmt.Sprintf("cannot forward host credentials: %v", err)}
	}
	if len(spec.SQLiteTables) > 0 {
		skipped, err := syncHostSQLiteCredentials(spec, hostHome, target)
		if errors.Is(err, errHostCredentialsNotFound) {
			return []string{"host login not found; run /login inside the guest"}
		}
		if err != nil {
			return []string{fmt.Sprintf("cannot read host credentials (%v); run /login inside the guest", err)}
		}
		if len(skipped) > 0 {
			return []string{fmt.Sprintf("skipped host credential sync for missing guest tables: %s; HardShell will retry after OpenCode creates them", strings.Join(skipped, ", "))}
		}
		return nil
	}
	blob, err := readHostCredentials(spec, hostHome)
	if errors.Is(err, errHostCredentialsNotFound) {
		return []string{"host login not found; run /login inside the guest"}
	}
	if err != nil {
		return []string{fmt.Sprintf("cannot read host credentials (%v); run /login inside the guest", err)}
	}
	blob = bytes.TrimSpace(blob)
	if !json.Valid(blob) {
		// Never echo the blob: it holds tokens.
		return []string{"host credentials are not valid JSON; not forwarded"}
	}
	if err := writeFileAtomic(target, append(blob, '\n'), 0o600); err != nil {
		return []string{fmt.Sprintf("cannot write guest credentials: %v", err)}
	}
	return nil
}

// syncHostSQLiteCredentialsDefault mirrors spec.SQLiteTables from the host
// SQLite database into target. If target does not exist yet, it initializes the
// schema and migration state from the host database so the guest agent can open
// and migrate the database without treating it as an uninitialized partial file.
// In an existing database, missing tables are left for OpenCode to migrate.
func syncHostSQLiteCredentialsDefault(spec HostCredentials, hostHome, target string) ([]string, error) {
	if spec.HostFile == "" {
		return nil, errHostCredentialsNotFound
	}
	hostDB := expandHostPath(spec.HostFile, hostHome)
	if _, err := os.Stat(hostDB); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errHostCredentialsNotFound
		}
		return nil, err
	}

	var existingTables []string
	totalRows := 0
	for _, tbl := range spec.SQLiteTables {
		if !sqliteIdentRe.MatchString(tbl) {
			return nil, fmt.Errorf("invalid sqlite table %q", tbl)
		}
		out, err := runSQLite(hostDB, true, fmt.Sprintf("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='%s';", tbl))
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(out) != "1" {
			continue
		}
		existingTables = append(existingTables, tbl)
		cntOut, err := runSQLite(hostDB, true, fmt.Sprintf("SELECT count(*) FROM \"%s\";", tbl))
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(strings.TrimSpace(cntOut))
		if err != nil {
			return nil, fmt.Errorf("count rows in %s: %w", tbl, err)
		}
		totalRows += n
	}
	if totalRows == 0 {
		return nil, errHostCredentialsNotFound
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return nil, err
	}

	guestExists := true
	if info, err := os.Stat(target); errors.Is(err, os.ErrNotExist) || (err == nil && info.Size() == 0) {
		guestExists = false
	} else if err != nil {
		return nil, err
	}

	var skipped []string
	if !guestExists {
		schema, err := runSQLite(hostDB, true, ".schema")
		if err != nil {
			return nil, fmt.Errorf("read host db schema: %w", err)
		}
		if _, err := runSQLite(target, false, schema); err != nil {
			_ = os.Remove(target)
			return nil, fmt.Errorf("init guest db schema: %w", err)
		}
		_ = os.Chmod(target, 0o600)
	} else {
		// These names passed the identifier check above.
		filter := "'" + strings.Join(existingTables, "','") + "'"
		names, err := runSQLite(target, true, "SELECT name FROM main.sqlite_master WHERE type='table' AND name IN ("+filter+");")
		if err != nil {
			return nil, fmt.Errorf("read guest db tables: %w", err)
		}
		guestTables := strings.Fields(names)
		syncTables := existingTables[:0]
		for _, tbl := range existingTables {
			if slices.Contains(guestTables, tbl) {
				syncTables = append(syncTables, tbl)
			} else {
				skipped = append(skipped, tbl)
			}
		}
		existingTables = syncTables
		if len(existingTables) == 0 {
			return skipped, nil
		}
	}

	escapedHostURI := "file:" + strings.ReplaceAll(hostDB, "'", "''") + "?mode=ro"
	var sql strings.Builder
	sql.WriteString(".bail on\n")
	fmt.Fprintf(&sql, "ATTACH DATABASE '%s' AS host_db;\n", escapedHostURI)
	sql.WriteString("BEGIN;\n")
	if !guestExists {
		migOut, err := runSQLite(hostDB, true, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='migration';")
		if err == nil && strings.TrimSpace(migOut) == "1" {
			sql.WriteString("INSERT OR REPLACE INTO main.\"migration\" SELECT * FROM host_db.\"migration\";\n")
		}
	}
	for _, tbl := range existingTables {
		fmt.Fprintf(&sql, "INSERT OR REPLACE INTO main.\"%s\" SELECT * FROM host_db.\"%s\";\n", tbl, tbl)
	}
	sql.WriteString("COMMIT;\n")

	if _, err := runSQLite(target, false, sql.String()); err != nil {
		return nil, fmt.Errorf("sync guest db credentials: %w", err)
	}
	_ = os.Chmod(target, 0o600)
	return skipped, nil
}

func runSQLite(dbPath string, readonly bool, script string) (string, error) {
	args := []string{"-cmd", ".timeout 5000"}
	if readonly {
		args = append(args, "-readonly")
	}
	args = append(args, dbPath)
	cmd := exec.Command("sqlite3", args...)
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("sqlite3: %s", msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

// syncHostState mirrors the rule's allowlisted keys from the host JSON file into
// the guest-backing file, after deep-filling Defaults. Host values win; guest-only
// keys are preserved. RestrictedNetworkOverrides are applied last (see HostSyncRule).
// Problems are returned as warnings and never abort the launch.
func syncHostState(rule HostSyncRule, hostHome string, resolve func(string) (string, error), restrictedNetwork bool) []string {
	target, err := resolve(rule.GuestFile)
	if err != nil {
		return []string{fmt.Sprintf("cannot sync %s: %v", rule.HostFile, err)}
	}

	guest, err := readJSONObject(target)
	if err != nil {
		// Do not overwrite a guest file we cannot parse: it may hold guest state.
		return []string{fmt.Sprintf("cannot sync %s: guest copy %s: %v", rule.HostFile, target, err)}
	}

	var warnings []string
	if len(rule.Defaults) > 0 {
		defaults, err := deepCopyJSON(rule.Defaults)
		if err != nil {
			return []string{fmt.Sprintf("cannot sync %s: invalid defaults: %v", rule.HostFile, err)}
		}
		fillDefaults(guest, defaults)
	}

	hostFile := resolveHostSyncFile(rule.HostFile, hostHome)
	copied := map[string]bool{}
	host, err := readJSONObject(hostFile)
	switch {
	case err != nil:
		// The host agent may be rewriting the file right now; skip this launch.
		warnings = append(warnings, fmt.Sprintf("skipped host sync from %s: %v", hostFile, err))
	default:
		for _, key := range selectSyncKeys(rule, host) {
			guest[key] = host[key]
			copied[key] = true
		}
	}

	if len(rule.RestrictedNetworkOverrides) > 0 {
		overrides, err := deepCopyJSON(rule.RestrictedNetworkOverrides)
		if err != nil {
			return append(warnings, fmt.Sprintf("cannot sync %s: invalid restricted_network_overrides: %v", rule.HostFile, err))
		}
		for key, v := range overrides {
			switch {
			case restrictedNetwork:
				guest[key] = v
			case !copied[key]:
				// Drop a value persisted by an earlier restricted launch.
				delete(guest, key)
			}
		}
	}

	if err := writeJSONObject(target, guest); err != nil {
		warnings = append(warnings, fmt.Sprintf("cannot write synced %s: %v", target, err))
	}
	return warnings
}

// selectSyncKeys returns the host keys to copy: the explicit allowlist, or with
// the "*" wildcard every host key, minus ExcludeKeys in both cases.
func selectSyncKeys(rule HostSyncRule, host map[string]any) []string {
	excluded := make(map[string]bool, len(rule.ExcludeKeys))
	for _, k := range rule.ExcludeKeys {
		excluded[k] = true
	}
	var candidates []string
	for _, k := range rule.Keys {
		if k == syncAllKeys {
			candidates = candidates[:0]
			for hk := range host {
				candidates = append(candidates, hk)
			}
			break
		}
		candidates = append(candidates, k)
	}
	keys := make([]string, 0, len(candidates))
	for _, k := range candidates {
		if _, ok := host[k]; ok && !excluded[k] {
			keys = append(keys, k)
		}
	}
	return keys
}

// resolveHostSyncFile expands a host file path and falls back between .jsonc
// and .json when the primary path does not exist on the host.
func resolveHostSyncFile(rawPath, hostHome string) string {
	primary := expandHostPath(rawPath, hostHome)
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	var alt string
	switch {
	case strings.HasSuffix(primary, ".jsonc"):
		alt = strings.TrimSuffix(primary, ".jsonc") + ".json"
	case strings.HasSuffix(primary, ".json"):
		alt = primary + "c"
	}
	if alt != "" {
		if _, err := os.Stat(alt); err == nil {
			return alt
		}
	}
	return primary
}

// readJSONObject decodes a JSON, JSONC, or TOML object file. A missing or empty
// file yields an empty object. Numbers in JSON/JSONC are kept as json.Number to
// avoid float rounding.
func readJSONObject(p string) (map[string]any, error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(p, ".toml") {
		if len(bytes.TrimSpace(data)) == 0 {
			return map[string]any{}, nil
		}
		obj := map[string]any{}
		if err := toml.Unmarshal(data, &obj); err != nil {
			return nil, fmt.Errorf("parse TOML: %w", err)
		}
		return obj, nil
	}
	cleaned := bytes.TrimSpace(stripJSONC(data))
	if len(cleaned) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(cleaned))
	dec.UseNumber()
	obj := map[string]any{}
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	return obj, nil
}

// stripJSONC removes // line comments, /* */ block comments, and trailing commas
// outside JSON string literals so standard encoding/json can parse JSONC files.
func stripJSONC(in []byte) []byte {
	noComments := make([]byte, 0, len(in))
	inString := false
	for i := 0; i < len(in); i++ {
		c := in[i]
		if inString {
			noComments = append(noComments, c)
			if c == '\\' && i+1 < len(in) {
				i++
				noComments = append(noComments, in[i])
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < len(in) {
			if in[i+1] == '/' {
				i += 2
				for i < len(in) && in[i] != '\n' {
					i++
				}
				if i < len(in) {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if in[i+1] == '*' {
				i += 2
				for i+1 < len(in) && !(in[i] == '*' && in[i+1] == '/') {
					i++
				}
				i++ // advance past '/'
				continue
			}
		}
		noComments = append(noComments, c)
	}

	out := make([]byte, 0, len(noComments))
	inString = false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if c == '\\' && i+1 < len(noComments) {
				i++
				out = append(out, noComments[i])
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// writeJSONObject writes obj as indented JSON (or TOML when p ends with .toml),
// skipping the write when unchanged.
func writeJSONObject(p string, obj map[string]any) error {
	var (
		data []byte
		err  error
	)
	if strings.HasSuffix(p, ".toml") {
		data, err = toml.Marshal(obj)
		if err != nil {
			return err
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
	} else {
		data, err = json.MarshalIndent(obj, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
	}
	if existing, err := os.ReadFile(p); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	return writeFileAtomic(p, data, 0o600)
}

// fillDefaults sets keys from defaults that are missing in dst, recursing into
// nested objects present on both sides. Existing values are never replaced.
func fillDefaults(dst, defaults map[string]any) {
	for k, dv := range defaults {
		cur, ok := dst[k]
		if !ok {
			dst[k] = dv
			continue
		}
		dm, dIsMap := dv.(map[string]any)
		cm, cIsMap := cur.(map[string]any)
		if dIsMap && cIsMap {
			fillDefaults(cm, dm)
		}
	}
}

// deepCopyJSON clones a JSON-compatible map so profile defaults are never
// aliased into (and mutated through) a guest document.
func deepCopyJSON(m map[string]any) (map[string]any, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	out := map[string]any{}
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// writeFileAtomic writes data to a temp file in the target dir, then renames it
// over p, so the guest never observes a partially written file.
func writeFileAtomic(p string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		cleanup()
		return err
	}
	return nil
}
