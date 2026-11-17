package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/dl4sec/agentbox/internal/driver"
)

// errHostCredentialsNotFound signals that the host agent is not logged in.
var errHostCredentialsNotFound = errors.New("host credentials not found")

// readHostCredentials returns the host agent's raw credential blob. It is a
// variable so tests can stub it and never touch the real Keychain or home dir.
// The platform implementation lives in hostcreds_darwin.go / hostcreds_other.go.
var readHostCredentials = readHostCredentialsPlatform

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
// history file (symlinked into .agentbox-state) or a file under a VirtioFS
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
// file. Failures are returned as warnings: the guest can still /login manually.
func forwardHostCredentials(spec HostCredentials, hostHome string, resolve func(string) (string, error)) []string {
	target, err := resolve(spec.GuestFile)
	if err != nil {
		return []string{fmt.Sprintf("cannot forward host credentials: %v", err)}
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

	hostFile := expandHostPath(rule.HostFile, hostHome)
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

// readJSONObject decodes a JSON object file. A missing or empty file yields an
// empty object. Numbers are kept as json.Number to avoid float rounding.
func readJSONObject(p string) (map[string]any, error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	obj := map[string]any{}
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	return obj, nil
}

// writeJSONObject writes obj as indented JSON, skipping the write when unchanged.
func writeJSONObject(p string, obj map[string]any) error {
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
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
