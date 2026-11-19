//go:build !darwin

package driver

import (
	"fmt"
	"io"
	"runtime"
)

type stubDriver struct{}

func NewDriver() (HypervisorDriver, error) {
	return &stubDriver{}, nil
}

func (d *stubDriver) Init(imagePaths ImageAssets, mounts []MountSpec, spec GuestBootSpec, res VMResources) error {
	return fmt.Errorf("hypervisor driver not yet implemented for platform %s/%s", runtime.GOOS, runtime.GOARCH)
}

func (d *stubDriver) Start() error {
	return fmt.Errorf("hypervisor driver not started")
}

func (d *stubDriver) Wait() (int, error) {
	return 1, fmt.Errorf("hypervisor driver not started")
}

func (d *stubDriver) Stop() error {
	return nil
}

func (d *stubDriver) AttachConsole(stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
	return nil
}

func (d *stubDriver) ResizeConsole(cols, rows uint16) error {
	return nil
}

func (d *stubDriver) OnGuestStatus(fn func(status string)) {}
