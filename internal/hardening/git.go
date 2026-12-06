package hardening

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dl4sec/hardshell/internal/driver"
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

func (p GitPolicy) validate() error {
	if p != GitReadOnly && p != GitLocalOnly {
		return fmt.Errorf("invalid Git policy %q: choose read-only or local-only", p)
	}
	return nil
}

// FilterGitEnv removes Git credentials even if an agent requested them.
func FilterGitEnv(baseEnv map[string]string) map[string]string {
	out := make(map[string]string, len(baseEnv)+1)
	for k, v := range baseEnv {
		out[k] = v
	}

	for _, k := range withheldGitEnvKeys {
		delete(out, k)
	}
	out["GIT_TERMINAL_PROMPT"] = "0"
	return out
}

// BuildGitMounts constructs the VirtioFS MountSpecs required to enforce gitPolicy on workspacePath.
func BuildGitMounts(gitPolicy GitPolicy, workspacePath string) ([]driver.MountSpec, error) {
	if err := gitPolicy.validate(); err != nil {
		return nil, err
	}
	var gitMounts []driver.MountSpec

	if gitPolicy == GitReadOnly {
		gitDir := filepath.Join(workspacePath, ".git")
		info, err := os.Lstat(gitDir)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, err
			}
			return gitMounts, nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s: refusing a symlinked Git mount", gitDir)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s: read-only Git policy requires a .git directory (linked worktrees or .git files require --git=local-only)", gitDir)
		}
		gitMounts = append(gitMounts, driver.MountSpec{
			Tag:       "workspace_git",
			HostPath:  gitDir,
			GuestPath: "/workspace/.git",
			ReadOnly:  true,
		})
	}

	return gitMounts, nil
}
