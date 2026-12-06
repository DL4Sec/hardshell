package hardening

import (
	"slices"
	"strings"

	"github.com/dl4sec/hardshell/internal/agent"
	"github.com/dl4sec/hardshell/internal/config"
)

// EgressPolicy records the inputs separately so preview and in-session advice
// can distinguish an unlisted host from a global or connector deny.
type EgressPolicy struct {
	Allowed         []string `yaml:"allowed_domains"`
	GlobalBlocks    []string `yaml:"global_blocks,omitempty"`
	ConnectorBlocks []string `yaml:"disabled_connector_domains,omitempty"`
}

func ResolveEgress(reg *agent.Registry, id string, d config.Domains) (EgressPolicy, error) {
	p := EgressPolicy{Allowed: slices.Clone(d.Allowed), GlobalBlocks: d.Blocked}
	if id != "" {
		a, err := reg.Get(id)
		if err != nil {
			return p, err
		}
		p.Allowed = append(p.Allowed, a.AllowedDomains...)
	}
	for _, id := range reg.IDs() {
		a, _ := reg.Get(id)
		p.ConnectorBlocks = append(p.ConnectorBlocks, a.ConnectorDomains...)
	}
	return p, nil
}

func (p EgressPolicy) check(host string) string {
	for _, ds := range [][]string{p.GlobalBlocks, p.ConnectorBlocks} {
		if IsDomainAllowed(host, ds) {
			return BlockReasonPolicyValue
		}
	}
	if !IsDomainAllowed(host, p.Allowed) {
		return BlockReasonValue
	}
	return ""
}

func IsDomainAllowed(host string, domains []string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, domain := range domains {
		d := strings.ToLower(domain)
		if d != "" && (host == d || strings.HasSuffix(host, "."+d)) {
			return true
		}
	}
	return false
}
