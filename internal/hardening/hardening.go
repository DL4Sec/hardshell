package hardening

import (
	"os"

	"github.com/dl4sec/agentbox/internal/agent"
	"github.com/dl4sec/agentbox/internal/driver"
)

// NetworkPolicy defines outbound network access rules for the micro-VM.
type NetworkPolicy string

const (
	NetworkAgentOnly    NetworkPolicy = "agent-only"
	NetworkOffline      NetworkPolicy = "offline"
	NetworkUnrestricted NetworkPolicy = "unrestricted"
)

// GitPolicy defines repository write and remote credential rules for the micro-VM.
type GitPolicy string

const (
	GitReadOnly     GitPolicy = "read-only"
	GitLocalOnly    GitPolicy = "local-only"
	GitUnrestricted GitPolicy = "unrestricted"
)

// HardeningEngine centralizes network, Git, and filesystem security enforcement.
type HardeningEngine interface {
	StartEgressProxy(policy NetworkPolicy, rules EgressPolicy) (proxyAddr string, cleanup func(), err error)
	BuildMounts(gitPolicy GitPolicy, workspacePath string, extraMounts []driver.MountSpec) ([]driver.MountSpec, error)
	BuildGuestBootSpec(prepared agent.PreparedAgent, gitPolicy GitPolicy, networkPolicy NetworkPolicy, proxyAddr string, mounts []driver.MountSpec) (driver.GuestBootSpec, error)
	VerifyWorkspaceSymlinks(workspacePath string) ([]string, error)
}

// Engine is the standard implementation of HardeningEngine.
type Engine struct {
	LookupEnv func(string) (string, bool)
}

// NewEngine creates a new HardeningEngine instance.
func NewEngine() *Engine {
	return &Engine{
		LookupEnv: os.LookupEnv,
	}
}

// BuildGuestBootSpec compiles a unified GuestBootSpec from agent, Git, and network policies.
func (e *Engine) BuildGuestBootSpec(
	prepared agent.PreparedAgent,
	gitPolicy GitPolicy,
	networkPolicy NetworkPolicy,
	proxyAddr string,
	mounts []driver.MountSpec,
) (driver.GuestBootSpec, error) {
	lookup := e.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}

	scopedEnv := FilterGitEnv(gitPolicy, prepared.Env, lookup)

	return driver.GuestBootSpec{
		AgentBinary:    prepared.Binary,
		AgentArgs:      prepared.Args,
		WorkDir:        "/workspace",
		Env:            scopedEnv,
		GitMode:        string(gitPolicy),
		HTTPProxy:      proxyAddr,
		NetworkEnabled: networkPolicy != NetworkOffline,
		Interactive:    true,
		Mounts:         mounts,
		Symlinks:       prepared.Symlinks,
	}, nil
}
