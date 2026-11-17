//go:build !darwin

package agent

import (
	"errors"
	"os"
)

// readHostCredentialsPlatform reads the host login from the agent's plaintext
// credentials file (Linux and Windows have no Keychain item to consult).
func readHostCredentialsPlatform(spec HostCredentials, hostHome string) ([]byte, error) {
	if spec.HostFile == "" {
		return nil, errHostCredentialsNotFound
	}
	data, err := os.ReadFile(expandHostPath(spec.HostFile, hostHome))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errHostCredentialsNotFound
	}
	return data, err
}
