package config

import (
	"os"
	"testing"
)

func testPath(t *testing.T) string {
	t.Helper()
	path := FilePath(t.TempDir())
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProfileResolution(t *testing.T) {
	path := testPath(t)
	for _, edit := range []Edit{{Op: "set", Key: "defaults.quiet", Value: "true"}, {Op: "set", Key: "profiles.strict.quiet", Value: "false"}} {
		if err := Apply(path, edit); err != nil {
			t.Fatal(err)
		}
	}
	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	base, err := Resolve(g, "")
	if err != nil || !base.Quiet || base.CPUs != 2 || base.Memory != 2048 {
		t.Fatalf("default: %+v %v", base, err)
	}
	strict, err := Resolve(g, "strict")
	if err != nil || strict.Quiet || strict.Network != "offline" {
		t.Fatalf("explicit profile: %+v %v", strict, err)
	}
}

func TestInvalidGlobalRemainsUntouched(t *testing.T) {
	path := testPath(t)
	for _, data := range []string{"version: 2\n", "version: 1\n---\nversion: 1\n", "version: 1\nunknown: foo\n"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := Init(path); err == nil {
			t.Fatal("accepted invalid config")
		}
		if err := Apply(path, Edit{Op: "set", Key: "defaults.quiet", Value: "false"}); err == nil {
			t.Fatal("edited invalid config")
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != data {
			t.Fatal("changed invalid document")
		}
	}
}
