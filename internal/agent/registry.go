package agent

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/dl4sec/hardshell/internal/config"
	"regexp"
	"sort"
)

var sqliteIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

//go:embed registry.json
var embeddedRegistryJSON []byte

type registryFile struct {
	Agents []AgentProfile `json:"agents"`
}

// Registry holds the set of supported coding agent specifications.
type Registry struct {
	byID map[string]AgentProfile
}

// LoadDefaultRegistry parses the embedded registry.json.
func LoadDefaultRegistry() (*Registry, error) {
	return ParseRegistry(embeddedRegistryJSON)
}

// ParseRegistry parses a JSON registry payload.
func ParseRegistry(data []byte) (*Registry, error) {
	var rf registryFile
	if err := json.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("parse agent registry: %w", err)
	}
	byID := make(map[string]AgentProfile, len(rf.Agents))
	for _, a := range rf.Agents {
		if a.ID == "" || a.Binary == "" {
			return nil, fmt.Errorf("invalid agent profile in registry: id and binary are required")
		}
		for _, ds := range [][]string{a.AllowedDomains, a.ConnectorDomains} {
			if err := config.ValidateDomains(ds); err != nil {
				return nil, fmt.Errorf("agent %s: %w", a.ID, err)
			}
		}
		if a.HostCredentials != nil {
			for _, tbl := range a.HostCredentials.SQLiteTables {
				if !sqliteIdentRe.MatchString(tbl) {
					return nil, fmt.Errorf("invalid agent profile %q: invalid sqlite table name %q", a.ID, tbl)
				}
			}
		}
		for _, rule := range a.HostSync {
			for _, ex := range rule.ExcludeKeys {
				if _, ok := rule.RestrictedNetworkOverrides[ex]; ok {
					return nil, fmt.Errorf("invalid agent profile %q: host_sync rule for %s lists %q in both exclude_keys and restricted_network_overrides", a.ID, rule.GuestFile, ex)
				}
			}
		}
		if err := a.Distribution.validate(a.Binary); err != nil {
			return nil, fmt.Errorf("agent %s distribution: %w", a.ID, err)
		}
		byID[a.ID] = a
	}
	return &Registry{byID: byID}, nil
}

// Get resolves an AgentProfile by ID (e.g. "claude", "opencode").
func (r *Registry) Get(id string) (AgentProfile, error) {
	prof, ok := r.byID[id]
	if !ok {
		return AgentProfile{}, fmt.Errorf("unsupported agent %q (supported: %v)", id, r.IDs())
	}
	return prof, nil
}

// IDs returns a sorted slice of registered agent IDs.
func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.byID))
	for id := range r.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
