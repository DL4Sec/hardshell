package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/dl4sec/hardshell/internal/agent"
	"github.com/dl4sec/hardshell/internal/config"
	"github.com/dl4sec/hardshell/internal/hardening"
	"go.yaml.in/yaml/v3"
)

type resolved struct {
	config.Effective `yaml:",inline"`
	Egress           *hardening.EgressPolicy `yaml:"filtered_egress,omitempty"`
}

func resolveConfig(path, profile, id string) (resolved, error) {
	g, err := config.Load(path)
	if err != nil {
		return resolved{}, err
	}
	e, err := config.Resolve(g, profile)
	if err != nil {
		return resolved{}, err
	}
	r := resolved{Effective: e}
	reg, err := agent.LoadDefaultRegistry()
	if err != nil {
		return r, err
	}
	policy, err := hardening.ResolveEgress(reg, id, g.Hardening)
	if err != nil {
		return r, err
	}
	if e.Network == "agent-only" {
		r.Egress = &policy
	}
	return r, nil
}

const configUsage = `hardshell config init [--global]
hardshell config show|validate [--profile NAME] [--agent ID]
hardshell config set|unset [--global] KEY [VALUE]
hardshell config list add|remove [--global] KEY DOMAIN
hardshell config profile list|default NAME|remove NAME
hardshell config profile add NAME [--from NAME]
hardshell config profile set NAME FIELD VALUE`

func configCommand(args []string) error {
	if len(args) == 0 || slices.Contains(args, "--help") {
		fmt.Println(configUsage)
		return nil
	}
	// Accept options on either side of the key/profile name.
	opts := map[string]string{}
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			words = append(words, a)
			continue
		}
		key, val, eq := strings.Cut(a, "=")
		switch key {
		case "--global":
			if eq {
				return fmt.Errorf("%s takes no value", key)
			}
			val = "true"
		case "--profile", "--agent", "--from":
			if !eq {
				i++
				if i >= len(args) {
					return fmt.Errorf("%s requires a value", key)
				}
				val = args[i]
			}
			if val == "" {
				return fmt.Errorf("%s requires a value", key)
			}
		default:
			return fmt.Errorf("unknown config option %q", key)
		}
		if _, dup := opts[key]; dup {
			return fmt.Errorf("duplicate %s", key)
		}
		opts[key] = val
	}
	if len(words) == 0 {
		return fmt.Errorf("%s", configUsage)
	}
	op := words[0]
	w := words[1:]
	var allowed []string
	switch op {
	case "init", "set", "unset", "list":
		allowed = append(allowed, "--global")
	case "show", "validate":
		allowed = append(allowed, "--profile", "--agent")
	case "profile":
		if len(w) > 0 && w[0] == "add" {
			allowed = append(allowed, "--from")
		}
	}
	for k := range opts {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("%s is not valid for config %s", k, op)
		}
	}
	root, err := agent.DefaultHostConfigRoot()
	if err != nil {
		return err
	}
	p := config.FilePath(root)
	var edit config.Edit
	switch op {
	case "init":
		if len(w) != 0 {
			break
		}
		return config.Init(p)
	case "show", "validate":
		if len(w) != 0 {
			break
		}
		r, err := resolveConfig(p, opts["--profile"], opts["--agent"])
		if err != nil {
			return err
		}
		if op == "validate" {
			fmt.Printf("Valid (profile: %s)\n", r.Profile)
			return nil
		}
		fmt.Printf("# Global: %s\n", p)
		b, err := yaml.Marshal(r)
		if err == nil {
			_, err = os.Stdout.Write(b)
		}
		return err
	case "set", "unset":
		if op == "set" && len(w) != 2 || op == "unset" && len(w) != 1 {
			break
		}
		edit.Op = op
		edit.Key = w[0]
		if len(w) > 1 {
			edit.Value = w[1]
		}
		return config.Apply(p, edit)
	case "list":
		if len(w) != 3 || (w[0] != "add" && w[0] != "remove") {
			break
		}
		edit.Op = w[0]
		edit.Key = w[1]
		edit.Value = w[2]
		return config.Apply(p, edit)
	case "profile":
		if len(w) == 0 {
			break
		}
		switch w[0] {
		case "list":
			if len(w) != 1 {
				break
			}
			g, err := config.Load(p)
			if err != nil {
				return err
			}
			var names []string
			for n := range g.Profiles {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				suffix := ""
				if n == g.DefaultProfile {
					suffix = " (default)"
				}
				fmt.Println(n + suffix)
			}
			return nil
		case "add", "remove", "set", "default":
			if (w[0] == "set" && len(w) != 4) || (w[0] != "set" && len(w) != 2) {
				break
			}
			if strings.Contains(w[1], ".") || w[1] == "" {
				return fmt.Errorf("invalid profile name %q", w[1])
			}
			edit.Key = "profiles." + w[1]
			switch w[0] {
			case "add":
				edit.Op = "copy-profile"
				edit.Value = opts["--from"]
			case "set":
				edit.Op = "set"
				edit.Key += "." + w[2]
				edit.Value = w[3]
			case "default":
				edit.Op = "set"
				edit.Key = "default_profile"
				edit.Value = w[1]
			case "remove":
				edit.Op = "unset"
			}
			return config.Apply(p, edit)
		}
	}
	return fmt.Errorf("invalid config command\n%s", configUsage)
}

// Writable guest state or a workspace encompassing the global config would
// defeat the assumption that the global document is host-only.
func checkWorkspace(dir, root string) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	for _, pair := range [][2]string{{dir, root}, {root, dir}} {
		base, err := os.Stat(pair[0])
		if err != nil {
			return err
		}
		for d := pair[1]; ; d = filepath.Dir(d) {
			info, err := os.Stat(d)
			if err != nil {
				return err
			}
			if os.SameFile(base, info) {
				return fmt.Errorf("workspace %s overlaps host HardShell configuration %s", dir, root)
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	return nil
}
