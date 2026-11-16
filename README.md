# AgentBox

Hardware-isolated micro-VM sandbox for autonomous coding agents (`claude`, `opencode`). Run coding agents in auto-execution mode with sub-500ms boot times, strict VirtioFS workspace scoping, SNI egress filtering, and Git repository hardening.

## Why AgentBox?

Autonomous coding agents execute arbitrary shell commands, install third-party dependencies, and parse untrusted content—exposing the host machine to **Indirect Prompt Injection** and **supply-chain RCE**.

`AgentBox` wraps agent sessions inside lightweight Alpine Linux micro-VMs (powered by Apple's `Virtualization.framework` on macOS) so agents only see your active project directory (`/workspace`) while your host credentials (`~/.ssh`, `~/.aws`, Keychain) and neighboring files remain completely unreachable.

## High-Level Architecture

- **Host Orchestrator (`cmd/agentbox`)**: Compiles a single `GuestBootSpec` payload and configures the platform hypervisor driver.
- **Pluggable Hypervisor Driver (`internal/driver`)**: Boots an ephemeral Alpine Linux 6.12 kernel + minimal initramfs (`<500ms`) with VirtioFS directory sharing and dual VirtioConsole channels (`hvc0` stdio + `hvc1` exit-code control pipe).
- **Custom Static `/init` (`guest/init`)**: Minimal Go PID 1 binary inside the guest that mounts `/workspace` via VirtioFS, executes the target command from `GuestBootSpec`, flushes filesystem state, and powers off cleanly.

## Quickstart (macOS)

### Prerequisites
- macOS 13+ (Apple Silicon `arm64` or Intel `x86_64`)
- Go 1.22+
- `curl`, `python3`, and Xcode Command Line Tools (`codesign`)

### 1. Build the Guest Alpine Kernel & Initramfs
Downloads and verifies official Alpine Linux 3.21 minirootfs + `linux-virt` kernel, compiles the static Linux `/init`, and caches the assets in `~/.cache/agentbox/images/`:
```bash
make guest
```

### 2. Build & Sign the `agentbox` CLI
Compiles `./cmd/agentbox` and signs `bin/agentbox` with the macOS `com.apple.security.virtualization` entitlement:
```bash
make build
```

### 3. Run a Command Inside the Sandbox
```bash
./bin/agentbox run -- /bin/sh -c "uname -a && ls -la /workspace"
```

## CLI Reference (Current)

```text
Usage:
  agentbox run [--dir <path>] [--kernel <path>] [--initrd <path>] -- <command> [args...]
  agentbox version
  agentbox help
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--dir <path>` | `.` | Host directory mounted read-write at `/workspace` inside the guest VM. |
| `--kernel <path>` | `~/.cache/agentbox/images/vmlinuz` | Override path to the guest Linux kernel image. |
| `--initrd <path>` | `~/.cache/agentbox/images/initramfs.cpio.gz` | Override path to the guest initramfs image. |

## Feature Status & Roadmap

### Implemented
- [x] **Micro-VM Lifecycle Engine (`internal/driver`)**: `HypervisorDriver` interface and macOS `Virtualization.framework` backend (`vz_darwin.go`).
- [x] **Custom Static Go `/init` & Alpine Pipeline (`guest/`)**: Sub-500ms boot (`~415ms` end-to-end), VirtioFS `/workspace` mounting, clean unmount/sync, and exact exit-code propagation.

### Planned Roadmap
- [ ] **Phase 2 — Interactive PTY & Agent Registry (`internal/session`, `internal/agent`)**: Raw `termios` TTY passthrough, `SIGWINCH` resize forwarding, declarative `registry.json` (`claude`, `opencode`), and isolated `~/.config/agentbox/agents/<id>` state persistence.
- [ ] **Phase 3 — Security Hardening Engine (`internal/hardening`)**:
  - Host-side SNI / HTTP `CONNECT` egress proxy (`--network=agent-only|offline|unrestricted`) returning `HTTP 403 (X-AgentBox-Block-Reason)`.
  - Multi-mount `.git` protection (`--git=read-only|local-only|unrestricted`) and post-session workspace symlink escape scanner.
  - Global boundary rule injection into the guest's isolated agent config (`~/.claude/CLAUDE.md`) without dirtying `/workspace`.
- [ ] **Phase 4 — Global Config Presets, VM Resource Sizing & Post-Session Audit (`internal/config`, `internal/audit`)**:
  - `~/.config/agentbox/config.yaml` profile presets (`agent-only`, `strict`, `permissive`).
  - Customizable micro-VM compute resources (`--cpus`, `--memory` / `cpus`, `memory_mb`) for large repositories and heavy test suites.
  - Optional `.gitignore`-aware SHA-256 diffing and tool-disabled LLM security audit (`--audit` / `--no-audit`).
- [ ] **Phase 5 — Image Manager, Self-Updater & Multi-Platform Drivers (`internal/image`, `internal/updater`)**: Automatic first-run image pull, `agentbox update`, Homebrew tap, and Linux (`KVM/Firecracker`) / Windows (`Hyper-V/WSL2`) drivers.

## Development & Testing

```bash
# Run unit + Virtualization.framework integration tests (auto-signs test binaries)
make test
```

For the full threat model and subsystem architecture, see [`docs/design.md`](docs/design.md) and [`docs/roadmap.md`](docs/roadmap.md).
