//go:build darwin

package driver

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Code-Hex/vz/v3"
)

const (
	defaultVCPUs     uint   = 2
	defaultMemoryMiB uint64 = 2048
)

// VZDriver implements HypervisorDriver on macOS using Apple's Virtualization.framework.
type VZDriver struct {
	mu     sync.Mutex
	vm     *vz.VirtualMachine
	config *vz.VirtualMachineConfiguration

	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	framedStdin bool

	inR      *os.File
	inW      *os.File
	outR     *os.File
	outW     *os.File
	ctrlInR  *os.File
	ctrlInW  *os.File
	ctrlOutR *os.File
	ctrlOutW *os.File

	ioWG       sync.WaitGroup
	exitCodeCh chan int
	onStatus   func(status string)
}

// OnGuestStatus registers a callback for guest boot milestones read from hvc1.
func (d *VZDriver) OnGuestStatus(fn func(status string)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onStatus = fn
}

// NewDriver constructs a new platform HypervisorDriver for macOS.
func NewDriver() (HypervisorDriver, error) {
	return &VZDriver{
		stdin:      os.Stdin,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		exitCodeCh: make(chan int, 1),
	}, nil
}

// AttachConsole binds host IO streams to the guest console device.
func (d *VZDriver) AttachConsole(stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if stdin != nil {
		d.stdin = stdin
	}
	if stdout != nil {
		d.stdout = stdout
	}
	if stderr != nil {
		d.stderr = stderr
	}
	return nil
}

// Init configures the VirtualMachine instance from ImageAssets, VirtioFS MountSpecs, and GuestBootSpec.
func (d *VZDriver) Init(imagePaths ImageAssets, mounts []MountSpec, spec GuestBootSpec, res VMResources) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, err := os.Stat(imagePaths.KernelPath); err != nil {
		return fmt.Errorf("kernel image not found at %s: %w", imagePaths.KernelPath, err)
	}
	if _, err := os.Stat(imagePaths.InitrdPath); err != nil {
		return fmt.Errorf("initrd image not found at %s: %w", imagePaths.InitrdPath, err)
	}

	if len(spec.Mounts) == 0 && len(mounts) > 0 {
		spec.Mounts = mounts
	}

	spec.FramedStdin = !spec.Interactive
	encodedSpec, err := spec.EncodeKernelParam()
	if err != nil {
		return err
	}

	cmdLine := fmt.Sprintf("console=hvc0 quiet loglevel=0 init=/init %s=%s", KernelSpecParam, encodedSpec)

	bootLoader, err := vz.NewLinuxBootLoader(
		imagePaths.KernelPath,
		vz.WithInitrd(imagePaths.InitrdPath),
		vz.WithCommandLine(cmdLine),
	)
	if err != nil {
		return fmt.Errorf("create linux boot loader: %w", err)
	}

	cpuCount, memBytes, err := resolveResources(res, defaultVCPUs, defaultMemoryMiB,
		vz.VirtualMachineConfigurationMinimumAllowedCPUCount(),
		vz.VirtualMachineConfigurationMaximumAllowedCPUCount(),
		vz.VirtualMachineConfigurationMinimumAllowedMemorySize(),
		vz.VirtualMachineConfigurationMaximumAllowedMemorySize(),
	)
	if err != nil {
		return err
	}

	config, err := vz.NewVirtualMachineConfiguration(bootLoader, cpuCount, memBytes)
	if err != nil {
		return fmt.Errorf("create vm configuration: %w", err)
	}

	platform, err := vz.NewGenericPlatformConfiguration()
	if err != nil {
		return fmt.Errorf("create generic platform config: %w", err)
	}
	config.SetPlatformVirtualMachineConfiguration(platform)

	entropy, err := vz.NewVirtioEntropyDeviceConfiguration()
	if err != nil {
		return fmt.Errorf("create entropy device: %w", err)
	}
	config.SetEntropyDevicesVirtualMachineConfiguration([]*vz.VirtioEntropyDeviceConfiguration{entropy})

	// Attach VirtioNet (NAT) only when NetworkEnabled is true (--network=agent-only or unrestricted)
	if spec.NetworkEnabled {
		natAttachment, err := vz.NewNATNetworkDeviceAttachment()
		if err != nil {
			return fmt.Errorf("create NAT network attachment: %w", err)
		}
		netConfig, err := vz.NewVirtioNetworkDeviceConfiguration(natAttachment)
		if err != nil {
			return fmt.Errorf("create virtio network device config: %w", err)
		}
		macAddr, err := vz.NewRandomLocallyAdministeredMACAddress()
		if err != nil {
			return fmt.Errorf("generate MAC address: %w", err)
		}
		netConfig.SetMACAddress(macAddr)
		config.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{netConfig})
	}

	// Serial Port 0 (hvc0): standard user console IO
	inR, inW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create console stdin pipe: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return fmt.Errorf("create console stdout pipe: %w", err)
	}

	consoleAttachment, err := vz.NewFileHandleSerialPortAttachment(inR, outW)
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return fmt.Errorf("create console serial attachment: %w", err)
	}
	consolePort, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(consoleAttachment)
	if err != nil {
		return fmt.Errorf("create console serial port config: %w", err)
	}

	// Serial Port 1 (hvc1): dedicated exit-code control channel from /init
	ctrlInR, ctrlInW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create control stdin pipe: %w", err)
	}
	ctrlOutR, ctrlOutW, err := os.Pipe()
	if err != nil {
		_ = ctrlInR.Close()
		_ = ctrlInW.Close()
		return fmt.Errorf("create control stdout pipe: %w", err)
	}

	ctrlAttachment, err := vz.NewFileHandleSerialPortAttachment(ctrlInR, ctrlOutW)
	if err != nil {
		_ = ctrlInR.Close()
		_ = ctrlInW.Close()
		_ = ctrlOutR.Close()
		_ = ctrlOutW.Close()
		return fmt.Errorf("create control serial attachment: %w", err)
	}
	ctrlPort, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(ctrlAttachment)
	if err != nil {
		return fmt.Errorf("create control serial port config: %w", err)
	}

	config.SetSerialPortsVirtualMachineConfiguration([]*vz.VirtioConsoleDeviceSerialPortConfiguration{
		consolePort,
		ctrlPort,
	})

	// VirtioFS directory shares
	if len(mounts) > 0 {
		fsDevices := make([]vz.DirectorySharingDeviceConfiguration, 0, len(mounts))
		for _, m := range mounts {
			absHost, err := filepath.Abs(m.HostPath)
			if err != nil {
				return fmt.Errorf("resolve host path %s: %w", m.HostPath, err)
			}
			sharedDir, err := vz.NewSharedDirectory(absHost, m.ReadOnly)
			if err != nil {
				return fmt.Errorf("create shared directory for %s: %w", absHost, err)
			}
			singleShare, err := vz.NewSingleDirectoryShare(sharedDir)
			if err != nil {
				return fmt.Errorf("create directory share for %s: %w", absHost, err)
			}
			fsConfig, err := vz.NewVirtioFileSystemDeviceConfiguration(m.Tag)
			if err != nil {
				return fmt.Errorf("create virtiofs config for tag %s: %w", m.Tag, err)
			}
			fsConfig.SetDirectoryShare(singleShare)
			fsDevices = append(fsDevices, fsConfig)
		}
		config.SetDirectorySharingDevicesVirtualMachineConfiguration(fsDevices)
	}

	validated, err := config.Validate()
	if err != nil || !validated {
		return fmt.Errorf("validate vm configuration: %w", err)
	}

	vm, err := vz.NewVirtualMachine(config)
	if err != nil {
		return fmt.Errorf("create virtual machine: %w", err)
	}

	// Note: vz.NewFileHandleSerialPortAttachment duplicates inR, outW, ctrlInR, ctrlOutW
	// internally via dup(). Close our extra child-side descriptors now so only the VM holds them.
	_ = inR.Close()
	_ = outW.Close()
	_ = ctrlInR.Close()
	_ = ctrlOutW.Close()

	d.vm = vm
	d.config = config
	d.framedStdin = spec.FramedStdin
	d.inW = inW
	d.outR = outR
	d.ctrlInW = ctrlInW
	d.ctrlOutR = ctrlOutR
	return nil
}

// Start boots the configured micro-VM and starts console IO streaming.
func (d *VZDriver) Start() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.vm == nil {
		return fmt.Errorf("virtual machine is not initialized")
	}

	// Stream console output (hvc0 -> host stdout)
	d.ioWG.Add(1)
	go func() {
		defer d.ioWG.Done()
		_, _ = io.Copy(d.stdout, d.outR)
	}()

	// Stream control channel (hvc1 -> status milestones and exit code parser)
	onStatus := d.onStatus
	stdinReady := make(chan bool, 1)
	d.ioWG.Add(1)
	go func() {
		defer d.ioWG.Done()
		defer close(stdinReady)
		var guestFramed, ready bool
		scanner := bufio.NewScanner(d.ctrlOutR)
		for scanner.Scan() {
			code, isExit, status := ParseControlLine(scanner.Text())
			if isExit {
				select {
				case d.exitCodeCh <- code:
				default:
				}
				return
			}
			switch status {
			case GuestStatusFramedStdin:
				guestFramed = true
			case GuestStatusReady:
				if !ready {
					stdinReady <- guestFramed
					ready = true
				}
			}
			if status != "" && onStatus != nil {
				onStatus(status)
			}
		}
	}()

	// Wait for the guest to advertise its stdin format before sending bytes.
	// Older guests still receive the legacy raw console stream.
	if d.stdin != nil {
		go func() {
			if d.framedStdin {
				framed, ok := <-stdinReady
				if !ok {
					return
				}
				if framed {
					_ = WriteStdinFrames(d.inW, d.stdin)
					return
				}
			}
			_, _ = io.Copy(d.inW, d.stdin)
		}()
	}

	if err := d.vm.Start(); err != nil {
		d.cleanupPipes()
		return fmt.Errorf("start virtual machine: %w", err)
	}
	return nil
}

// Wait blocks until the guest VM halts and returns the command exit code.
func (d *VZDriver) Wait() (int, error) {
	if d.vm == nil {
		return 1, fmt.Errorf("virtual machine is not initialized")
	}

	stateCh := d.vm.StateChangedNotify()
	for state := range stateCh {
		switch state {
		case vz.VirtualMachineStateStopped:
			goto stopped
		case vz.VirtualMachineStateError:
			goto vmError
		}
	}

vmError:
	d.cleanupPipes()
	return 1, fmt.Errorf("virtual machine entered error state")

stopped:
	// Allow any buffered bytes in the OS pipes to drain before interrupting blocked Read calls.
	if d.outR != nil {
		_ = d.outR.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	}
	if d.ctrlOutR != nil {
		_ = d.ctrlOutR.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	}
	d.ioWG.Wait()
	d.cleanupPipes()

	select {
	case code := <-d.exitCodeCh:
		return code, nil
	default:
		return 1, fmt.Errorf("guest terminated without reporting an exit code")
	}
}

// Stop forcefully stops the running VM if it has not already halted.
func (d *VZDriver) Stop() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.vm == nil {
		return nil
	}
	defer d.cleanupPipes()

	state := d.vm.State()
	if state == vz.VirtualMachineStateStopped {
		return nil
	}
	if d.vm.CanStop() {
		if err := d.vm.Stop(); err != nil && !errors.Is(err, os.ErrClosed) {
			return fmt.Errorf("stop virtual machine: %w", err)
		}
		return nil
	}
	if d.vm.CanRequestStop() {
		_, err := d.vm.RequestStop()
		return err
	}
	return nil
}

// ResizeConsole forwards terminal window dimension changes over the control serial port (hvc1).
func (d *VZDriver) ResizeConsole(cols, rows uint16) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.ctrlInW == nil {
		return nil
	}
	_, err := fmt.Fprintf(d.ctrlInW, "WINCH %d %d\n", cols, rows)
	return err
}

func (d *VZDriver) cleanupPipes() {
	if d.inW != nil {
		_ = d.inW.Close()
	}
	if d.outR != nil {
		_ = d.outR.Close()
	}
	if d.ctrlInW != nil {
		_ = d.ctrlInW.Close()
	}
	if d.ctrlOutR != nil {
		_ = d.ctrlOutR.Close()
	}
}
