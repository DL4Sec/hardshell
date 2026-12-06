//go:build darwin

package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// securityItemNotFound is the exit status of `security find-generic-password`
// when no matching Keychain item exists (errSecItemNotFound).
const securityItemNotFound = 44

// readHostCredentialsPlatform reads the host login from the macOS Keychain via
// /usr/bin/security, falling back to the credentials file. Shelling out (rather
// than linking Security.framework through cgo) keeps any "Always Allow" grant
// bound to Apple's signed `security` binary, which survives hardshell rebuilds.
func readHostCredentialsPlatform(spec HostCredentials, hostHome string) ([]byte, error) {
	if spec.KeychainService != "" {
		cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", spec.KeychainService, "-w")
		out, err := cmd.Output()
		if err == nil {
			return out, nil
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != securityItemNotFound {
			// stderr from `security` never contains the secret.
			return nil, fmt.Errorf("keychain item %q: %w", spec.KeychainService, err)
		}
	}
	return readHostCredentialsFile(spec, hostHome)
}

func readHostCredentialsFile(spec HostCredentials, hostHome string) ([]byte, error) {
	if spec.HostFile == "" {
		return nil, errHostCredentialsNotFound
	}
	data, err := os.ReadFile(expandHostPath(spec.HostFile, hostHome))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errHostCredentialsNotFound
	}
	return data, err
}
