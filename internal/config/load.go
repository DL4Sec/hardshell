package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"go.yaml.in/yaml/v3"
)

func FilePath(root string) string { return filepath.Join(root, "config.yaml") }

// Read a bounded, regular file without following the final symlink.
func read(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: expected regular config file", path)
	}
	if st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, fmt.Errorf("%s: config must not have hard links", path)
	}
	const max = 1 << 20
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if len(b) > max {
		return nil, fmt.Errorf("%s: config exceeds 1 MiB", path)
	}
	return b, err
}

func decode(data []byte, dst *Global) error {
	if len(data) > 1<<20 {
		return fmt.Errorf("config exceeds 1 MiB")
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(dst); err != nil {
		return err
	}
	if err := d.Decode(new(yaml.Node)); err != io.EOF {
		return fmt.Errorf("expected one YAML document")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if err := plain(&doc); err != nil {
		return err
	}
	return dst.validate()
}

// Keep config edits unambiguous: keys are literal, and inheritance is handled
// by Resolve rather than YAML merge keys, aliases or implicit nulls.
func plain(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!float" {
		return fmt.Errorf("line %d: expected a whole number, got %q", n.Line, n.Value)
	}
	if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Tag == "!!merge" || n.Tag == "!!null" {
		return fmt.Errorf("line %d: aliases, merge keys and null values are not supported", n.Line)
	}
	for _, c := range n.Content {
		if err := plain(c); err != nil {
			return err
		}
	}
	return nil
}

func Load(path string) (Global, error) {
	var g Global
	b, err := read(path)
	if err != nil {
		return g, err
	}
	if err := decode(b, &g); err != nil {
		return g, fmt.Errorf("%s: %w", path, err)
	}
	return g, nil
}

type Effective struct {
	Profile string `yaml:"profile"`
	CPUs    uint   `yaml:"cpus"`
	Memory  uint64 `yaml:"memory_mb"`
	Quiet   bool   `yaml:"quiet"`
	Network string `yaml:"network"`
	Git     string `yaml:"git"`
}

func Resolve(g Global, name string) (Effective, error) {
	if name == "" {
		name = g.DefaultProfile
	}
	p, ok := g.Profiles[name]
	if !ok {
		return Effective{}, fmt.Errorf("unknown profile %q", name)
	}
	// Fill missing optional fields from the same document used by init.
	var built Global
	if err := yaml.Unmarshal(template, &built); err != nil {
		return Effective{}, err
	}
	e := Effective{Profile: name, Network: p.Network, Git: p.Git}
	for _, c := range []Compute{built.Defaults, g.Defaults, p.Compute} {
		if c.CPUs != nil {
			e.CPUs = *c.CPUs
		}
		if c.Memory != nil {
			e.Memory = *c.Memory
		}
		if c.Quiet != nil {
			e.Quiet = *c.Quiet
		}
	}
	return e, nil
}
