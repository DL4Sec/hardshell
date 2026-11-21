// Package config manages global host preferences and named profiles.
package config

import (
	_ "embed"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/go-playground/validator/v10"
)

//go:embed defaults.yaml
var template []byte

type Compute struct {
	CPUs   *uint   `yaml:"cpus,omitempty" validate:"omitnil,min=1"`
	Memory *uint64 `yaml:"memory_mb,omitempty" validate:"omitnil,min=512"`
	Quiet  *bool   `yaml:"quiet,omitempty"`
}

type Profile struct {
	Compute `yaml:",inline"`
	Network string `yaml:"network" validate:"oneof=offline agent-only unrestricted"`
	Git     string `yaml:"git"`
}

type Domains struct {
	Allowed []string `yaml:"allowed_domains"`
	Blocked []string `yaml:"blocked_domains"`
}

type Global struct {
	Version        int                `yaml:"version"`
	DefaultProfile string             `yaml:"default_profile"`
	Defaults       Compute            `yaml:"defaults"`
	Profiles       map[string]Profile `yaml:"profiles"`
	Hardening      Domains            `yaml:"hardening"`
}

var check = func() *validator.Validate {
	v := validator.New()
	v.RegisterTagNameFunc(func(f reflect.StructField) string { return strings.Split(f.Tag.Get("yaml"), ",")[0] })
	return v
}()
var profileName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var hostname = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func ValidateDomains(domains []string) error {
	for _, d := range domains {
		if len(d) > 253 || !hostname.MatchString(d) {
			return fmt.Errorf("invalid domain %q: use a hostname without a scheme, port or wildcard", d)
		}
	}
	return nil
}

func version(n int) error {
	if n != 1 {
		return fmt.Errorf("unsupported schema version %d (supported: 1)", n)
	}
	return nil
}

func (g Global) validate() error {
	if err := version(g.Version); err != nil {
		return err
	}
	if _, ok := g.Profiles[g.DefaultProfile]; !ok {
		return fmt.Errorf("default_profile %q must name an existing profile; select another default before removing it", g.DefaultProfile)
	}
	if err := check.Struct(g.Defaults); err != nil {
		return fmt.Errorf("defaults: %w", err)
	}
	for k, p := range g.Profiles {
		if !profileName.MatchString(k) {
			return fmt.Errorf("invalid profile name %q", k)
		}
		if p.Git != "read-only" && p.Git != "local-only" {
			return fmt.Errorf("profiles.%s.git: invalid value %q; choose read-only or local-only", k, p.Git)
		}
		if err := check.Struct(p); err != nil {
			return fmt.Errorf("profiles.%s: %w", k, err)
		}
	}
	if err := ValidateDomains(g.Hardening.Allowed); err != nil {
		return fmt.Errorf("hardening.allowed_domains: %w", err)
	}
	return ValidateDomains(g.Hardening.Blocked)
}
