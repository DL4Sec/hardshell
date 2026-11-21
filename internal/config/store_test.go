package config

import (
	"bytes"
	"fmt"
	"os"
	"testing"
)

func TestCannotDeleteActiveDefault(t *testing.T) {
	p := testPath(t)
	apply := func(op, key, val string) {
		t.Helper()
		if err := Apply(p, Edit{Op: op, Key: key, Value: val}); err != nil {
			t.Fatal(err)
		}
	}
	apply("copy-profile", "profiles.work", "")
	apply("set", "default_profile", "work")
	before, _ := os.ReadFile(p)
	for _, key := range []string{"profiles.work", "profiles", "default_profile"} {
		if err := Apply(p, Edit{Op: "unset", Key: key}); err == nil {
			t.Fatalf("removed %s", key)
		}
		after, _ := os.ReadFile(p)
		if !bytes.Equal(before, after) {
			t.Fatal("failed removal changed global config")
		}
	}
	apply("set", "default_profile", "strict")
	apply("unset", "profiles.work", "")
	g, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g.Profiles["work"]; ok {
		t.Fatal("old default still present")
	}
}

func TestConcurrentListEditsPreserveComments(t *testing.T) {
	p := testPath(t)
	errs := make(chan error, 10)
	for i := range 10 {
		go func() {
			errs <- Apply(p, Edit{Op: "add", Key: "hardening.blocked_domains", Value: fmt.Sprintf("dep%d.example.org", i)})
		}()
	}
	for range 10 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	g, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Hardening.Blocked) != 10 {
		t.Fatalf("lost concurrent edit: %v", g.Hardening.Blocked)
	}
	b, _ := os.ReadFile(p)
	if !bytes.Contains(b, []byte("# Shared grants")) {
		t.Fatal("lost unrelated comment")
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0600 {
		t.Fatalf("unexpected permissions: %s", st.Mode())
	}
}
