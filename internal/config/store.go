package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v3"
)

// All config writers share a host-only lock for the entire read-modify-write.
func locked(path string, fn func() error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "config.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

func publish(path string, data []byte, create bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".hardshell-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if create {
		return os.Link(f.Name(), path)
	}
	return os.Rename(f.Name(), path)
}

func Init(path string) error {
	return locked(path, func() error {
		b, err := read(path)
		if errors.Is(err, os.ErrNotExist) {
			return publish(path, template, true)
		}
		if err == nil {
			err = decode(b, &Global{})
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	})
}

type Edit struct {
	Op, Key, Value string
}

func Apply(path string, e Edit) error {
	return locked(path, func() error {
		data, err := read(path)
		create := errors.Is(err, os.ErrNotExist)
		if create {
			data = template
		} else if err != nil {
			return err
		}
		var original Global
		err = decode(data, &original)
		if e.Op == "copy-profile" && e.Value == "" {
			e.Value = original.DefaultProfile
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		var doc yaml.Node
		if err = yaml.Unmarshal(data, &doc); err != nil {
			return err
		}
		if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
			return fmt.Errorf("%s: expected mapping", path)
		}
		if err = modify(doc.Content[0], e); err != nil {
			return err
		}
		var out bytes.Buffer
		enc := yaml.NewEncoder(&out)
		enc.SetIndent(2)
		if err = enc.Encode(&doc); err != nil {
			return err
		}
		if err = enc.Close(); err != nil {
			return err
		}
		if err := decode(out.Bytes(), &Global{}); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return publish(path, out.Bytes(), create)
	})
}

func keyIndex(n *yaml.Node, k string) int {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == k {
			return i
		}
	}
	return -1
}

func modify(root *yaml.Node, e Edit) error {
	keys := strings.Split(e.Key, ".")
	n := root
	for _, k := range keys[:len(keys)-1] {
		if k == "" || n.Kind != yaml.MappingNode {
			return fmt.Errorf("invalid key %q", e.Key)
		}
		i := keyIndex(n, k)
		if i < 0 {
			n.Content = append(n.Content, str(k), &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
			i = len(n.Content) - 2
		}
		n = n.Content[i+1]
		n.Style = 0
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: parent must be a mapping", e.Key)
	}
	k := keys[len(keys)-1]
	i := keyIndex(n, k)
	if e.Op == "unset" {
		if i < 0 {
			return fmt.Errorf("%s is not set", e.Key)
		}
		n.Content = slices.Delete(n.Content, i, i+2)
		return nil
	}
	var v yaml.Node
	switch e.Op {
	case "copy-profile":
		if i >= 0 {
			return fmt.Errorf("profile %q already exists", k)
		}
		src := keyIndex(n, e.Value)
		if src < 0 {
			return fmt.Errorf("unknown source profile %q", e.Value)
		}
		v = *n.Content[src+1]
	case "add", "remove":
		v = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if i >= 0 {
			v = *n.Content[i+1]
			if v.Kind != yaml.SequenceNode {
				return fmt.Errorf("%s is not a list", e.Key)
			}
		}
		at := slices.IndexFunc(v.Content, func(c *yaml.Node) bool { return strings.EqualFold(c.Value, e.Value) })
		if e.Op == "add" && at < 0 {
			v.Content = append(v.Content, str(e.Value))
		}
		if e.Op == "remove" {
			if at < 0 {
				return fmt.Errorf("%q not in %s", e.Value, e.Key)
			}
			v.Content = slices.Delete(v.Content, at, at+1)
		}
	case "set":
		var val yaml.Node
		if err := yaml.Unmarshal([]byte(e.Value), &val); err != nil {
			return err
		}
		if len(val.Content) != 1 {
			return fmt.Errorf("missing value for %s", e.Key)
		}
		v = *val.Content[0]
	default:
		return fmt.Errorf("unknown edit %q", e.Op)
	}
	v.Style = 0
	if i < 0 {
		n.Content = append(n.Content, str(k), &v)
	} else {
		old := n.Content[i+1]
		v.HeadComment = old.HeadComment
		v.LineComment = old.LineComment
		v.FootComment = old.FootComment
		n.Content[i+1] = &v
	}
	return nil
}
func str(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }
