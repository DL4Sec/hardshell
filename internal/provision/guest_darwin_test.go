//go:build darwin

package provision

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dl4sec/hardshell/internal/agent"
	"github.com/dl4sec/hardshell/internal/driver"
)

// Run explicitly on a Mac with the supported host agents and a built release base.
// The VM receives no credentials, writable project, or network device.
func TestProvisionedAgentVersionsInGuest(t *testing.T) {
	base := os.Getenv("HARDSHELL_TEST_RELEASE_BASE")
	if base == "" {
		t.Skip("set HARDSHELL_TEST_RELEASE_BASE to exercise installed agents in the release guest")
	}
	registry, err := agent.LoadDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range registry.IDs() {
		t.Run(id, func(t *testing.T) {
			profile, err := registry.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			dir, err := Agent(id, false)
			if err != nil {
				t.Fatal(err)
			}
			version := filepath.Base(filepath.Dir(dir))
			mounts := []driver.MountSpec{{Tag: "hardshell_toolchain", HostPath: dir, GuestPath: "/opt/hardshell", ReadOnly: true}}
			assets := driver.ImageAssets{KernelPath: filepath.Join(base, "vmlinuz"), InitrdPath: filepath.Join(base, "initramfs.cpio.gz")}
			spec := driver.GuestBootSpec{AgentBinary: "/opt/hardshell/bin/" + profile.Binary, AgentArgs: []string{"--version"}, WorkDir: "/tmp", Mounts: mounts}
			vm, err := driver.NewDriver()
			if err != nil {
				t.Fatal(err)
			}
			var console bytes.Buffer
			if err = vm.AttachConsole(strings.NewReader(""), &console, &console); err != nil {
				t.Fatal(err)
			}
			if err = vm.Init(assets, mounts, spec, driver.VMResources{MemoryMiB: 2048}); err != nil {
				t.Fatal(err)
			}
			if err = vm.Start(); err != nil {
				t.Fatal(err)
			}
			code, err := vm.Wait()
			if err != nil || code != 0 || !strings.Contains(console.String(), version) {
				t.Fatalf("expected %s, exit %d: %v\n%s", version, code, err, console.String())
			}
			t.Logf("guest reports %s", strings.TrimSpace(console.String()))
		})
	}
}
