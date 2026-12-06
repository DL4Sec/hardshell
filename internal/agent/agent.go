package agent

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/dl4sec/hardshell/internal/driver"
)

const guestHomeDir = "/root"

// AgentProfile defines the declarative specification for a supported coding agent.
type AgentProfile struct {
	Distribution     Distribution      `json:"distribution"`
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Binary           string            `json:"binary"`
	DefaultArgs      []string          `json:"default_args"`
	ConfigDirs       []ConfigMapping   `json:"config_dirs"`
	EnvVars          []string          `json:"env_vars"`
	DefaultEnv       map[string]string `json:"default_env,omitempty"`
	HistoryFiles     []string          `json:"history_files"`
	GlobalRuleRel    string            `json:"global_rule_rel"`
	AllowedDomains   []string          `json:"allowed_domains"`
	ConnectorDomains []string          `json:"connector_domains"`
	HostCredentials  *HostCredentials  `json:"host_credentials,omitempty"`
	HostSync         []HostSyncRule    `json:"host_sync,omitempty"`
}

// HostCredentials describes where the host agent keeps its login and where the
// guest expects it. On macOS KeychainService is tried first, then HostFile.
// When SQLiteTables is non-empty, HostFile and GuestFile name SQLite databases
// and the listed tables are mirrored from the host database into the guest database.
type HostCredentials struct {
	KeychainService string   `json:"keychain_service,omitempty"`
	HostFile        string   `json:"host_file"`
	GuestFile       string   `json:"guest_file"`
	SQLiteTables    []string `json:"sqlite_tables,omitempty"`
}

// HostSyncRule copies the allowlisted top-level Keys of a host JSON file into the
// guest-backing copy of GuestFile. Keys ["*"] copies every host key except
// ExcludeKeys. Defaults are deep-filled only where missing.
// RestrictedNetworkOverrides are forced when the network policy is restricted
// (agent-only, offline) and removed again under unrestricted unless the host
// sets them, so a value persisted by a previous restricted run never leaks.
type HostSyncRule struct {
	HostFile                   string         `json:"host_file"`
	GuestFile                  string         `json:"guest_file"`
	Keys                       []string       `json:"keys"`
	ExcludeKeys                []string       `json:"exclude_keys,omitempty"`
	Defaults                   map[string]any `json:"defaults,omitempty"`
	RestrictedNetworkOverrides map[string]any `json:"restricted_network_overrides,omitempty"`
}

// syncAllKeys is the Keys wildcard selecting every host key not in ExcludeKeys.
const syncAllKeys = "*"

// PrepareOptions carries launch-time policy that affects agent preparation.
type PrepareOptions struct {
	// RestrictedNetwork is true for --network=agent-only and --network=offline.
	RestrictedNetwork bool
}

// ConfigMapping maps an isolated host directory under ~/.config/hardshell/agents/<id>/
// to a target path inside the guest VM.
type ConfigMapping struct {
	HostPath  string `json:"host_path"`
	GuestPath string `json:"guest_path"`
}

// PreparedAgent holds the resolved mounts, symlinks, args, and scoped environment for an agent run.
type PreparedAgent struct {
	Profile  AgentProfile
	Binary   string
	Args     []string
	Env      map[string]string
	Mounts   []driver.MountSpec
	Symlinks map[string]string
	// Warnings are non-fatal issues (e.g. host login not found) to show the user.
	Warnings []string
}

// ExpandGuestPath converts a leading "~/" to the guest root home directory ("/root/").
func ExpandGuestPath(p string) string {
	if p == "~" {
		return guestHomeDir
	}
	if strings.HasPrefix(p, "~/") {
		return path.Join(guestHomeDir, strings.TrimPrefix(p, "~/"))
	}
	return p
}

// DefaultHostConfigRoot returns ~/.config/hardshell on the host.
func DefaultHostConfigRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".config", "hardshell"), nil
}

// Prepare provisions isolated host storage under <hostConfigRoot>/agents/<id>/,
// constructs VirtioFS MountSpecs, maps HistoryFiles symlinks, and filters host environment variables.
func (p AgentProfile) Prepare(hostConfigRoot string, extraArgs []string, lookupEnv func(string) (string, bool), opts PrepareOptions) (PreparedAgent, error) {
	if hostConfigRoot == "" {
		var err error
		hostConfigRoot, err = DefaultHostConfigRoot()
		if err != nil {
			return PreparedAgent{}, err
		}
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	if err := os.MkdirAll(hostConfigRoot, 0o700); err != nil {
		return PreparedAgent{}, fmt.Errorf("create config root %s: %w", hostConfigRoot, err)
	}
	cfgRoot, err := os.OpenRoot(hostConfigRoot)
	if err != nil {
		return PreparedAgent{}, fmt.Errorf("open config root %s: %w", hostConfigRoot, err)
	}
	defer cfgRoot.Close()

	agentRelDir := filepath.Join("agents", p.ID)
	if err := mkdirAllRoot(cfgRoot, agentRelDir, 0o700); err != nil {
		return PreparedAgent{}, fmt.Errorf("create agent storage directory %s: %w", agentRelDir, err)
	}
	agentBaseDir := filepath.Join(hostConfigRoot, agentRelDir)
	root, err := cfgRoot.OpenRoot(agentRelDir)
	if err != nil {
		return PreparedAgent{}, fmt.Errorf("open agent storage root %s: %w", agentBaseDir, err)
	}
	defer root.Close()

	mounts := make([]driver.MountSpec, 0, len(p.ConfigDirs))
	var primaryRelDir, primaryGuestDir string

	for i, cfg := range p.ConfigDirs {
		relDir := filepath.Clean(cfg.HostPath)
		if err := mkdirAllRoot(root, relDir, 0o700); err != nil {
			return PreparedAgent{}, fmt.Errorf("create agent config dir %s: %w", relDir, err)
		}
		hostDir := filepath.Join(agentBaseDir, relDir)

		guestDir := ExpandGuestPath(cfg.GuestPath)
		tag := fmt.Sprintf("agent_%s_%d", p.ID, i)

		mounts = append(mounts, driver.MountSpec{
			Tag:       tag,
			HostPath:  hostDir,
			GuestPath: guestDir,
			ReadOnly:  false,
		})

		if i == 0 {
			primaryRelDir = relDir
			primaryGuestDir = guestDir
		}
	}

	symlinks := make(map[string]string)
	// historyHostFiles maps guest history paths (e.g. /root/.claude.json) to their host backing files.
	historyHostFiles := make(map[string]string)
	if primaryRelDir != "" && len(p.HistoryFiles) > 0 {
		stateRelDir := filepath.Join(primaryRelDir, ".hardshell-state")
		if err := mkdirAllRoot(root, stateRelDir, 0o700); err != nil {
			return PreparedAgent{}, fmt.Errorf("create agent state dir %s: %w", stateRelDir, err)
		}
		stateGuestDir := path.Join(primaryGuestDir, ".hardshell-state")

		for _, hf := range p.HistoryFiles {
			guestLinkPath := ExpandGuestPath(hf)
			baseName := path.Base(guestLinkPath)
			relTargetFile := filepath.Join(stateRelDir, baseName)
			hostTargetFile := filepath.Join(agentBaseDir, relTargetFile)
			if info, err := root.Lstat(relTargetFile); os.IsNotExist(err) {
				initialContent := []byte{}
				if strings.HasSuffix(baseName, ".json") {
					initialContent = []byte("{}\n")
				}
				if err := writeFileAtomicRoot(root, relTargetFile, initialContent, 0o600); err != nil {
					return PreparedAgent{}, fmt.Errorf("init history file %s: %w", hostTargetFile, err)
				}
			} else if err != nil {
				return PreparedAgent{}, fmt.Errorf("stat history file %s: %w", hostTargetFile, err)
			} else if !info.Mode().IsRegular() {
				return PreparedAgent{}, fmt.Errorf("history file %s is not a regular file", hostTargetFile)
			}
			symlinks[guestLinkPath] = path.Join(stateGuestDir, baseName)
			historyHostFiles[guestLinkPath] = hostTargetFile
		}
	}

	var warnings []string
	if p.HostCredentials != nil || len(p.HostSync) > 0 {
		hostHome, err := resolveHostHome(lookupEnv)
		if err != nil {
			return PreparedAgent{}, err
		}
		resolve := func(guestFile string) (string, error) {
			return guestToHostPath(guestFile, mounts, historyHostFiles)
		}
		if p.HostCredentials != nil {
			warnings = append(warnings, forwardHostCredentialsInRoot(root, agentBaseDir, *p.HostCredentials, hostHome, resolve)...)
		}
		for _, rule := range p.HostSync {
			warnings = append(warnings, syncHostStateInRoot(root, agentBaseDir, rule, hostHome, resolve, opts.RestrictedNetwork)...)
		}
	}

	env := make(map[string]string)
	for k, v := range p.DefaultEnv {
		env[k] = v
	}
	for _, key := range p.EnvVars {
		if val, ok := lookupEnv(key); ok && val != "" {
			env[key] = val
		}
	}

	args := make([]string, 0, len(p.DefaultArgs)+len(extraArgs))
	args = append(args, p.DefaultArgs...)
	args = append(args, extraArgs...)

	return PreparedAgent{
		Profile:  p,
		Binary:   p.Binary,
		Args:     args,
		Env:      env,
		Mounts:   mounts,
		Symlinks: symlinks,
		Warnings: warnings,
	}, nil
}
