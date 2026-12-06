package driver

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const KernelSpecParam = "hardshell.spec"

// Control channel (hvc1) protocol, guest -> host:
//   - "STATUS <token>\n": boot milestone reported by guest /init
//   - "<int>\n": final exit code of the guest command (always the last line)
//
// Host -> guest: "WINCH <cols> <rows>\n" terminal resize events.
const (
	ControlStatusPrefix = "STATUS "
	// GuestStatusNetwork is emitted before guest DHCP starts (only when networking is enabled).
	GuestStatusNetwork = "net"
	// GuestStatusFramedStdin advertises framed input before the ready milestone.
	GuestStatusFramedStdin = "stdin-framed"
	// GuestStatusReady is emitted once mounts, env and workdir are set up, before resolving the command.
	GuestStatusReady = "ready"
	// GuestStatusExec is emitted after the guest command process has started successfully.
	GuestStatusExec = "exec"
)

// ParseControlLine classifies one guest -> host control channel line.
func ParseControlLine(line string) (exitCode int, isExit bool, status string) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, ControlStatusPrefix) {
		return 0, false, strings.TrimSpace(strings.TrimPrefix(line, ControlStatusPrefix))
	}
	if code, err := strconv.Atoi(line); err == nil {
		return code, true, ""
	}
	return 0, false, ""
}

// GuestBootSpec is the single source of truth passed to the guest VM at boot.
type GuestBootSpec struct {
	AgentBinary    string            `json:"agent_binary"`
	AgentArgs      []string          `json:"agent_args"`
	WorkDir        string            `json:"work_dir"`
	Env            map[string]string `json:"env"`
	GitMode        string            `json:"git_mode"` // "read-only" or "local-only"
	HTTPProxy      string            `json:"http_proxy"`
	NetworkEnabled bool              `json:"network_enabled"`
	Interactive    bool              `json:"interactive"`
	FramedStdin    bool              `json:"framed_stdin,omitempty"`
	Mounts         []MountSpec       `json:"mounts,omitempty"`
	FileBindings   map[string]string `json:"file_bindings,omitempty"` // guest destination -> staged read-only guest source
	Symlinks       map[string]string `json:"symlinks,omitempty"`      // LinkPath -> TargetPath inside guest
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
	HostPath  string `json:"-"` // Host-only export source.
	GuestPath string `json:"guest_path"`
	ReadOnly  bool   `json:"read_only"`
}

// VMResources sizes the micro-VM. Zero fields fall back to the driver default.
// Host-side only: never encoded into GuestBootSpec.
type VMResources struct {
	CPUs      uint
	MemoryMiB uint64
}

// MinMemoryMiB is the HardShell memory floor: the rootfs is an in-RAM initramfs
// and agents are Node-based.
const MinMemoryMiB uint64 = 512

const mib = 1024 * 1024

// resolveResources returns the effective vCPU count and memory size in bytes.
// Defaults are clamped to host limits; explicit out-of-range values are errors.
func resolveResources(res VMResources, defCPUs uint, defMiB uint64, minCPU, maxCPU uint, minBytes, maxBytes uint64) (uint, uint64, error) {
	cpus := clamp(defCPUs, minCPU, maxCPU)
	if res.CPUs != 0 {
		if res.CPUs < minCPU || res.CPUs > maxCPU {
			return 0, 0, fmt.Errorf("cpus %d out of range: host allows %d-%d", res.CPUs, minCPU, maxCPU)
		}
		cpus = res.CPUs
	}

	floor := max(MinMemoryMiB*mib, minBytes)
	memBytes := clamp(defMiB*mib, floor, maxBytes)
	if res.MemoryMiB != 0 {
		want := res.MemoryMiB * mib
		if res.MemoryMiB > maxBytes/mib || want < floor {
			return 0, 0, fmt.Errorf("memory_mb %d out of range: host allows %d-%d MiB", res.MemoryMiB, floor/mib, maxBytes/mib)
		}
		memBytes = want
	}
	return cpus, memBytes, nil
}

func clamp[T uint | uint64](v, lo, hi T) T {
	return min(max(v, lo), hi)
}

// HypervisorDriver defines the lifecycle contract for hypervisor backends consuming GuestBootSpec.
type HypervisorDriver interface {
	Init(imagePaths ImageAssets, mounts []MountSpec, spec GuestBootSpec, res VMResources) error
	Start() error
	Wait() (exitCode int, err error)
	Stop() error
	AttachConsole(stdin io.Reader, stdout io.Writer, stderr io.Writer) error
	ResizeConsole(cols, rows uint16) error
	OnGuestStatus(fn func(status string))
}
