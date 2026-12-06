package provision

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/dl4sec/hardshell/internal/agent"
)

// DecideVersion returns whether to install the detected version. An empty
// installed version means this agent has never been provisioned.
type DecideVersion func(id, installed, detected string) bool

// Sync probes every supported host agent. Only the selected package is returned
// for mounting. Installation runs request all failures so a retry can finish it.
func Sync(selected string, install bool, decide DecideVersion, warn func(error)) (string, error) {
	return SyncWithStatus(selected, install, decide, warn, nil)
}

// SyncWithStatus behaves like Sync and reports provisioning status updates.
func SyncWithStatus(selected string, install bool, decide DecideVersion, warn func(error), status func(string)) (string, error) {
	registry, err := agent.LoadDefaultRegistry()
	if err != nil {
		return "", err
	}
	var problems []error
	var dir string
	for _, id := range registry.IDs() {
		profile, _ := registry.Get(id)
		version, err := hostVersion(profile)
		if errors.Is(err, exec.ErrNotFound) && id != selected {
			continue
		}
		if err == nil {
			var path string
			path, err = syncVersion(profile, version, id == selected, install, decide, status)
			if id == selected {
				dir = path
			}
		}
		if err != nil {
			if install || id == selected {
				problems = append(problems, fmt.Errorf("%s: %w", id, err))
			} else {
				warn(fmt.Errorf("%s: %w", id, err))
			}
		}
	}
	return dir, errors.Join(problems...)
}

// RefreshAgent explicitly approves the exact current host version.
func RefreshAgent(id string) error {
	_, err := RefreshAgentWithStatus(id, nil)
	return err
}

// RefreshAgentWithStatus refreshes id to match the host version, reporting
// progress via status and returning the provisioned version.
func RefreshAgentWithStatus(id string, status func(string)) (string, error) {
	registry, err := agent.LoadDefaultRegistry()
	if err != nil {
		return "", err
	}
	profile, err := registry.Get(id)
	if err != nil {
		return "", err
	}
	detected, err := hostVersion(profile)
	if err != nil {
		return "", err
	}
	_, err = syncVersion(profile, detected, true, true, nil, status)
	return detected, err
}

func syncVersion(profile agent.AgentProfile, detected string, selected, install bool, decide DecideVersion, status func(string)) (string, error) {
	root, err := agentRoot(profile)
	if err != nil {
		return "", err
	}
	unlock, err := Lock(root)
	if err != nil {
		return "", err
	}
	defer unlock()
	installed, err := installedVersion(root)
	if err != nil {
		return "", err
	}
	target := installed
	if installed != detected && (install || (installed == "" && selected) || decide(profile.ID, installed, detected)) {
		target = detected
	}
	if target == "" || (target == installed && !selected && !install) {
		return "", nil
	}
	dir, err := prepareVersion(root, profile, target, status)
	if err != nil {
		return "", err
	}
	if target != installed {
		if err = saveVersion(root, target); err != nil {
			return "", err
		}
		pruneAgentVersions(root, target, installed)
	}
	return dir, nil
}

func pruneAgentVersions(root string, keepVersions ...string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type verInfo struct {
		name string
		mod  time.Time
	}
	var versions []verInfo
	for _, e := range entries {
		if !e.IsDir() || versionPattern.FindString(e.Name()) != e.Name() {
			continue
		}
		var mod time.Time
		if info, err := os.Stat(filepath.Join(root, e.Name(), "current.json")); err == nil {
			mod = info.ModTime()
		}
		versions = append(versions, verInfo{name: e.Name(), mod: mod})
	}
	slices.SortFunc(versions, func(a, b verInfo) int { return b.mod.Compare(a.mod) })
	keep := map[string]bool{}
	for _, k := range keepVersions {
		if k != "" {
			keep[k] = true
		}
	}
	for _, v := range versions {
		if len(keep) >= 2 {
			break
		}
		keep[v.name] = true
	}
	for _, v := range versions {
		if !keep[v.name] {
			_ = os.RemoveAll(filepath.Join(root, v.name))
		}
	}
}

func saveVersion(root, version string) error {
	path := filepath.Join(root, "installed")
	if err := os.WriteFile(path+".tmp", []byte(version), 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func installedVersion(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "installed"))
	if err == nil {
		v := string(data)
		if v == "" || versionPattern.FindString(v) != v {
			return "", fmt.Errorf("invalid installed version in %s", root)
		}
		return v, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	// Older builds stored one completed package index per version. Adopt the
	// most recently prepared version on first use of the approval-aware CLI.
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	var newest time.Time
	var version string
	for _, entry := range entries {
		if !entry.IsDir() || versionPattern.FindString(entry.Name()) != entry.Name() {
			continue
		}
		info, err := os.Stat(filepath.Join(root, entry.Name(), "current.json"))
		if err == nil && info.ModTime().After(newest) {
			version, newest = entry.Name(), info.ModTime()
		}
	}
	if version != "" {
		return version, saveVersion(root, version)
	}
	return "", nil
}
