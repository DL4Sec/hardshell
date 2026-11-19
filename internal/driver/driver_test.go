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

func TestGuestBootSpecValidation(t *testing.T) {
	empty := GuestBootSpec{}
	if _, err := empty.EncodeKernelParam(); err == nil {
		t.Fatal("expected error for empty AgentBinary, got nil")
	}

	if _, err := DecodeKernelCmdline("console=hvc0 quiet"); err == nil {
		t.Fatal("expected error for missing kernel param, got nil")
	}
}
