package hardening

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dl4sec/hardshell/internal/driver"
)

// BuildMounts assembles the ordered VirtioFS MountSpec list:
// 1. /workspace (RW)
// 2. /workspace/.git (RO overlay when gitPolicy == GitReadOnly and .git directory exists)
// 3. Extra mounts (read-only toolchain /opt/hardshell and isolated agent config dirs)
func (e *Engine) BuildMounts(gitPolicy GitPolicy, workspacePath string, extraMounts []driver.MountSpec) ([]driver.MountSpec, error) {
	absWork, err := filepath.Abs(workspacePath)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace path: %w", err)
	}
	resolvedWork, err := filepath.EvalSymlinks(absWork)
	if err != nil {
		return nil, fmt.Errorf("eval workspace symlinks: %w", err)
	}

	mounts := []driver.MountSpec{
		{
			Tag:       "workspace",
			HostPath:  resolvedWork,
			GuestPath: "/workspace",
			ReadOnly:  false,
		},
	}

	gitMounts, err := BuildGitMounts(gitPolicy, resolvedWork)
	if err != nil {
		return nil, err
	}
	mounts = append(mounts, gitMounts...)
	mounts = append(mounts, extraMounts...)
	return mounts, nil
}

// VerifyWorkspaceSymlinks scans workspacePath for symlinks whose target resolves
// outside the workspace root (e.g. "../../.ssh" or "/etc/passwd").
func (e *Engine) VerifyWorkspaceSymlinks(workspacePath string) ([]string, error) {
	absWork, err := filepath.Abs(workspacePath)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace path: %w", err)
	}
	resolvedWork, err := filepath.EvalSymlinks(absWork)
	if err != nil {
		resolvedWork = absWork
	}

	var escaping []string

	err = filepath.WalkDir(resolvedWork, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}

		target, err := os.Readlink(path)
		if err != nil {
			return nil
		}

		relLink, err := filepath.Rel(resolvedWork, path)
		if err != nil {
			relLink = path
		}

		// Any absolute symlink inside /workspace (e.g. -> /etc/shadow or /Users/...) escapes workspace portability/containment
		if filepath.IsAbs(target) {
			if !isWithinRoot(resolvedWork, filepath.Clean(target)) {
				escaping = append(escaping, fmt.Sprintf("%s -> %s", relLink, target))
			}
			return nil
		}

		candidate := filepath.Clean(filepath.Join(filepath.Dir(path), target))
		if !isWithinRoot(resolvedWork, candidate) {
			escaping = append(escaping, fmt.Sprintf("%s -> %s", relLink, target))
			return nil
		}

		// If the target exists on the host, also verify its canonical EvalSymlinks resolution
		if evalTarget, err := filepath.EvalSymlinks(candidate); err == nil {
			if !isWithinRoot(resolvedWork, evalTarget) {
				escaping = append(escaping, fmt.Sprintf("%s -> %s", relLink, target))
			}
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk workspace for symlink check: %w", err)
	}

	sort.Strings(escaping)
	return escaping, nil
}

// DiffSymlinks returns escaping symlinks present in after that were not identical in before,
// capturing both newly created escaping symlinks and pre-existing symlinks whose target changed.
func DiffSymlinks(before, after []string) []string {
	seen := make(map[string]bool, len(before))
	for _, s := range before {
		seen[s] = true
	}
	var diff []string
	for _, s := range after {
		if !seen[s] {
			diff = append(diff, s)
		}
	}
	return diff
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
