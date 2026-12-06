package hardening

import (
	"github.com/dl4sec/hardshell/internal/agent"
	"github.com/dl4sec/hardshell/internal/driver"
)

// NetworkPolicy defines outbound network access rules for the micro-VM.
type NetworkPolicy string

const (
	NetworkAgentOnly    NetworkPolicy = "agent-only"
	NetworkOffline      NetworkPolicy = "offline"
	NetworkUnrestricted NetworkPolicy = "unrestricted"
)

// GitPolicy controls repository metadata writes. Neither mode forwards host Git credentials.
type GitPolicy string

const (
	GitReadOnly  GitPolicy = "read-only"
	GitLocalOnly GitPolicy = "local-only"
)

// HardeningEngine centralizes network, Git, and filesystem security enforcement.
type HardeningEngine interface {
	StartEgressProxy(policy NetworkPolicy, rules EgressPolicy) (proxyAddr string, cleanup func(), err error)
	BuildMounts(gitPolicy GitPolicy, workspacePath string, extraMounts []driver.MountSpec) ([]driver.MountSpec, error)
	BuildGuestBootSpec(prepared agent.PreparedAgent, gitPolicy GitPolicy, networkPolicy NetworkPolicy, proxyAddr string, mounts []driver.MountSpec) (driver.GuestBootSpec, error)
	VerifyWorkspaceSymlinks(workspacePath string) ([]string, error)
}

// Engine is the standard implementation of HardeningEngine.
type Engine struct{}

// NewEngine creates a new HardeningEngine instance.
func NewEngine() *Engine {
	return &Engine{}
}

// BuildGuestBootSpec compiles a unified GuestBootSpec from agent, Git, and network policies.
func (e *Engine) BuildGuestBootSpec(
	prepared agent.PreparedAgent,
	gitPolicy GitPolicy,
	networkPolicy NetworkPolicy,
	proxyAddr string,
	mounts []driver.MountSpec,
) (driver.GuestBootSpec, error) {
	if err := gitPolicy.validate(); err != nil {
		return driver.GuestBootSpec{}, err
	}

	return driver.GuestBootSpec{
		AgentBinary:    prepared.Binary,
		AgentArgs:      prepared.Args,
		WorkDir:        "/workspace",
		Env:            FilterGitEnv(prepared.Env),
		GitMode:        string(gitPolicy),
		HTTPProxy:      proxyAddr,
		NetworkEnabled: networkPolicy != NetworkOffline,
		Interactive:    true,
		Mounts:         mounts,
		Symlinks:       prepared.Symlinks,
	}, nil
}
