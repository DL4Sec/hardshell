package driver

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const KernelSpecParam = "agentbox.spec"

// GuestBootSpec is the single source of truth passed to the guest VM at boot.
type GuestBootSpec struct {
	AgentBinary    string            `json:"agent_binary"`
	AgentArgs      []string          `json:"agent_args"`
	WorkDir        string            `json:"work_dir"`
	Env            map[string]string `json:"env"`
	GitMode        string            `json:"git_mode"` // "read-only", "local-only", "unrestricted"
	HTTPProxy      string            `json:"http_proxy"`
	NetworkEnabled bool              `json:"network_enabled"`
	Interactive    bool              `json:"interactive"`
	Mounts         []MountSpec       `json:"mounts,omitempty"`
	Symlinks       map[string]string `json:"symlinks,omitempty"` // LinkPath -> TargetPath inside guest
	Rows           uint16            `json:"rows,omitempty"`
	Cols           uint16            `json:"cols,omitempty"`
}

// EncodeKernelParam serializes GuestBootSpec into a base64-encoded JSON string
// suitable for passing on the Linux kernel command line.
func (s GuestBootSpec) EncodeKernelParam() (string, error) {
	if s.AgentBinary == "" {
		return "", fmt.Errorf("agent_binary must not be empty")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("marshal GuestBootSpec: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// DecodeKernelCmdline extracts and decodes GuestBootSpec from a Linux /proc/cmdline string.
func DecodeKernelCmdline(cmdline string) (GuestBootSpec, error) {
	prefix := KernelSpecParam + "="
	for _, token := range strings.Fields(cmdline) {
		if strings.HasPrefix(token, prefix) {
			encoded := strings.TrimPrefix(token, prefix)
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return GuestBootSpec{}, fmt.Errorf("base64 decode %s: %w", KernelSpecParam, err)
			}
			var spec GuestBootSpec
			if err := json.Unmarshal(raw, &spec); err != nil {
				return GuestBootSpec{}, fmt.Errorf("unmarshal %s: %w", KernelSpecParam, err)
			}
			if spec.AgentBinary == "" {
				return GuestBootSpec{}, fmt.Errorf("decoded GuestBootSpec has empty agent_binary")
			}
			return spec, nil
		}
	}
	return GuestBootSpec{}, fmt.Errorf("missing %s parameter in kernel cmdline", KernelSpecParam)
}

// ImageAssets holds the paths to the guest kernel and rootfs/initrd images on the host.
type ImageAssets struct {
	KernelPath string
	InitrdPath string
	RootfsPath string
}

// MountSpec defines a host directory shared into the guest VM via VirtioFS.
type MountSpec struct {
	Tag       string `json:"tag"`
	HostPath  string `json:"host_path"`
	GuestPath string `json:"guest_path"`
	ReadOnly  bool   `json:"read_only"`
}

// HypervisorDriver defines the lifecycle contract for hypervisor backends consuming GuestBootSpec.
type HypervisorDriver interface {
	Init(imagePaths ImageAssets, mounts []MountSpec, spec GuestBootSpec) error
	Start() error
	Wait() (exitCode int, err error)
	Stop() error
	AttachConsole(stdin io.Reader, stdout io.Writer, stderr io.Writer) error
	ResizeConsole(cols, rows uint16) error
}
