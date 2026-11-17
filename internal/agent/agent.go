package agent

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/dl4sec/agentbox/internal/driver"
)

const guestHomeDir = "/root"

// AgentProfile defines the declarative specification for a supported coding agent.
type AgentProfile struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Binary        string            `json:"binary"`
	DefaultArgs   []string          `json:"default_args"`
	ConfigDirs    []ConfigMapping   `json:"config_dirs"`
	EnvVars       []string          `json:"env_vars"`
	DefaultEnv    map[string]string `json:"default_env,omitempty"`
	HistoryFiles  []string          `json:"history_files"`
	GlobalRuleRel string            `json:"global_rule_rel"`
}

// ConfigMapping maps an isolated host directory under ~/.config/agentbox/agents/<id>/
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

// DefaultHostConfigRoot returns ~/.config/agentbox on the host.
func DefaultHostConfigRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".config", "agentbox"), nil
}

// Prepare provisions isolated host storage under <hostConfigRoot>/agents/<id>/,
// constructs VirtioFS MountSpecs, maps HistoryFiles symlinks, and filters host environment variables.
func (p AgentProfile) Prepare(hostConfigRoot string, extraArgs []string, lookupEnv func(string) (string, bool)) (PreparedAgent, error) {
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

	agentBaseDir := filepath.Join(hostConfigRoot, "agents", p.ID)
	if err := os.MkdirAll(agentBaseDir, 0o700); err != nil {
		return PreparedAgent{}, fmt.Errorf("create agent storage directory %s: %w", agentBaseDir, err)
	}

	mounts := make([]driver.MountSpec, 0, len(p.ConfigDirs))
	var primaryHostDir, primaryGuestDir string

	for i, cfg := range p.ConfigDirs {
		hostDir := filepath.Join(agentBaseDir, cfg.HostPath)
		if err := os.MkdirAll(hostDir, 0o700); err != nil {
			return PreparedAgent{}, fmt.Errorf("create agent config dir %s: %w", hostDir, err)
		}

		guestDir := ExpandGuestPath(cfg.GuestPath)
		tag := fmt.Sprintf("agent_%s_%d", p.ID, i)

		mounts = append(mounts, driver.MountSpec{
			Tag:       tag,
			HostPath:  hostDir,
			GuestPath: guestDir,
			ReadOnly:  false,
		})

		if i == 0 {
			primaryHostDir = hostDir
			primaryGuestDir = guestDir
		}
	}

	symlinks := make(map[string]string)
	if primaryHostDir != "" && len(p.HistoryFiles) > 0 {
		stateHostDir := filepath.Join(primaryHostDir, ".agentbox-state")
		if err := os.MkdirAll(stateHostDir, 0o700); err != nil {
			return PreparedAgent{}, fmt.Errorf("create agent state dir %s: %w", stateHostDir, err)
		}
		stateGuestDir := path.Join(primaryGuestDir, ".agentbox-state")

		for _, hf := range p.HistoryFiles {
			guestLinkPath := ExpandGuestPath(hf)
			baseName := path.Base(guestLinkPath)
			hostTargetFile := filepath.Join(stateHostDir, baseName)
			if _, err := os.Stat(hostTargetFile); os.IsNotExist(err) {
				initialContent := []byte{}
				if strings.HasSuffix(baseName, ".json") {
					initialContent = []byte("{}\n")
				}
				if err := os.WriteFile(hostTargetFile, initialContent, 0o600); err != nil {
					return PreparedAgent{}, fmt.Errorf("init history file %s: %w", hostTargetFile, err)
				}
			}
			symlinks[guestLinkPath] = path.Join(stateGuestDir, baseName)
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
	}, nil
}
