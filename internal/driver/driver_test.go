package driver

import (
	"fmt"
	"reflect"
	"testing"
)

func TestGuestBootSpecEncodeDecode(t *testing.T) {
	orig := GuestBootSpec{
		AgentBinary: "/bin/sh",
		AgentArgs:   []string{"-c", "echo 'hello world' && exit 42"},
		WorkDir:     "/workspace",
		Env: map[string]string{
			"FOO": "bar",
		},
		GitMode:     "read-only",
		HTTPProxy:   "http://192.168.64.1:8080",
		Interactive: false,
	}

	encoded, err := orig.EncodeKernelParam()
	if err != nil {
		t.Fatalf("EncodeKernelParam failed: %v", err)
	}

	cmdline := fmt.Sprintf("console=hvc0 quiet loglevel=0 %s=%s", KernelSpecParam, encoded)
	decoded, err := DecodeKernelCmdline(cmdline)
	if err != nil {
		t.Fatalf("DecodeKernelCmdline failed: %v", err)
	}

	if !reflect.DeepEqual(orig, decoded) {
		t.Fatalf("decoded spec mismatch:\ngot:  %+v\nwant: %+v", decoded, orig)
	}
}

func TestParseControlLine(t *testing.T) {
	cases := []struct {
		line   string
		code   int
		isExit bool
		status string
	}{
		{"0", 0, true, ""},
		{"127\n", 127, true, ""},
		{"STATUS ready", 0, false, GuestStatusReady},
		{"STATUS exec\r\n", 0, false, GuestStatusExec},
		{"WINCH 80 24", 0, false, ""},
		{"garbage", 0, false, ""},
	}
	for _, c := range cases {
		code, isExit, status := ParseControlLine(c.line)
		if code != c.code || isExit != c.isExit || status != c.status {
			t.Errorf("ParseControlLine(%q) = (%d, %v, %q), want (%d, %v, %q)",
				c.line, code, isExit, status, c.code, c.isExit, c.status)
		}
	}
}

func TestResolveResources(t *testing.T) {
	const (
		minCPU, maxCPU = uint(1), uint(10)
		minMem         = uint64(4 * mib)
		maxMem         = uint64(64 * 1024 * mib)
	)
	cases := []struct {
		name    string
		res     VMResources
		defCPUs uint
		defMiB  uint64
		cpus    uint
		memMiB  uint64
		wantErr bool
	}{
		{"defaults", VMResources{}, 4, 2048, 4, 2048, false},
		{"default cpus clamped to host max", VMResources{}, 16, 2048, 10, 2048, false},
		{"default memory raised to floor", VMResources{}, 4, 128, 4, MinMemoryMiB, false},
		{"explicit values", VMResources{CPUs: 8, MemoryMiB: 8192}, 4, 2048, 8, 8192, false},
		{"explicit max", VMResources{CPUs: 10, MemoryMiB: 64 * 1024}, 4, 2048, 10, 64 * 1024, false},
		{"explicit floor", VMResources{MemoryMiB: MinMemoryMiB}, 4, 2048, 4, MinMemoryMiB, false},
		{"cpus above host max", VMResources{CPUs: 11}, 4, 2048, 0, 0, true},
		{"memory below floor", VMResources{MemoryMiB: 256}, 4, 2048, 0, 0, true},
		{"memory above host max", VMResources{MemoryMiB: 64*1024 + 1}, 4, 2048, 0, 0, true},
		{"memory overflow", VMResources{MemoryMiB: 1 << 60}, 4, 2048, 0, 0, true},
	}
	for _, c := range cases {
		cpus, memBytes, err := resolveResources(c.res, c.defCPUs, c.defMiB, minCPU, maxCPU, minMem, maxMem)
		if c.wantErr {
			if err == nil {
				t.Errorf("%s: expected error, got (%d, %d)", c.name, cpus, memBytes)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error: %v", c.name, err)
			continue
		}
		if cpus != c.cpus || memBytes != c.memMiB*mib {
			t.Errorf("%s: got (%d CPUs, %d MiB), want (%d CPUs, %d MiB)", c.name, cpus, memBytes/mib, c.cpus, c.memMiB)
		}
	}
}

func TestGuestBootSpecValidation(t *testing.T) {
	empty := GuestBootSpec{}
	if _, err := empty.EncodeKernelParam(); err == nil {
		t.Fatal("expected error for empty AgentBinary, got nil")
	}

	if _, err := DecodeKernelCmdline("console=hvc0 quiet"); err == nil {
		t.Fatal("expected error for missing kernel param, got nil")
	}
}
