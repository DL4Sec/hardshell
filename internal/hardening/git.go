package hardening

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dl4sec/agentbox/internal/driver"
)

var withheldGitEnvKeys = []string{
	"SSH_AUTH_SOCK",
	"SSH_AGENT_PID",
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"GITLAB_TOKEN",
	"GIT_ASKPASS",
	"SSH_ASKPASS",
	"GCM_INTERACTIVE",
}

var unrestrictedPassthroughGitEnvKeys = []string{
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"GIT_AUTHOR_NAME",
	"GIT_AUTHOR_EMAIL",
	"GIT_COMMITTER_NAME",
	"GIT_COMMITTER_EMAIL",
}

// FilterGitEnv scopes environment variables according to the active GitPolicy.
func FilterGitEnv(gitPolicy GitPolicy, baseEnv map[string]string, lookupEnv func(string) (string, bool)) map[string]string {
	out := make(map[string]string, len(baseEnv)+4)
	for k, v := range baseEnv {
		out[k] = v
	}

	if gitPolicy == GitReadOnly || gitPolicy == GitLocalOnly {
		for _, k := range withheldGitEnvKeys {
			delete(out, k)
		}
		// Disable interactive terminal prompts if git tries to authenticate to a remote
		out["GIT_TERMINAL_PROMPT"] = "0"
		return out
	}

	// GitUnrestricted: forward ambient Git identity and remote tokens if present on host
	if lookupEnv != nil {
		for _, k := range unrestrictedPassthroughGitEnvKeys {
			if val, ok := lookupEnv(k); ok && val != "" {
				out[k] = val
			}
		}
	}
	return out
}

// BuildGitMounts constructs the VirtioFS MountSpecs required to enforce gitPolicy on workspacePath.
func BuildGitMounts(gitPolicy GitPolicy, workspacePath string) ([]driver.MountSpec, error) {
	var gitMounts []driver.MountSpec

	switch gitPolicy {
	case GitReadOnly:
		gitDir := filepath.Join(workspacePath, ".git")
		if info, err := os.Lstat(gitDir); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s: refusing a symlinked Git mount", gitDir)
		} else if err == nil && info.IsDir() {
			gitMounts = append(gitMounts, driver.MountSpec{
				Tag:       "workspace_git",
				HostPath:  gitDir,
				GuestPath: "/workspace/.git",
				ReadOnly:  true,
			})
		}
	case GitUnrestricted:
		if home, err := os.UserHomeDir(); err == nil {
			sshDir := filepath.Join(home, ".ssh")
			if info, err := os.Stat(sshDir); err == nil && info.IsDir() {
				gitMounts = append(gitMounts, driver.MountSpec{
					Tag:       "host_ssh",
					HostPath:  sshDir,
					GuestPath: "/root/.ssh",
					ReadOnly:  true,
				})
			}
		}
	}

	return gitMounts, nil
}
