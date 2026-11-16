# AgentBox

Hardware-isolated micro-VM sandbox for autonomous coding agents (`claude`, `opencode`). Run coding agents in auto-execution mode with sub-500ms boot times, interactive PTY passthrough, strict VirtioFS workspace scoping, SNI egress filtering, and Git repository hardening.

## Why AgentBox?

Autonomous coding agents execute arbitrary shell commands, install third-party dependencies, and parse untrusted content—exposing the host machine to **Indirect Prompt Injection** and **supply-chain RCE**.

`AgentBox` wraps agent sessions inside lightweight Alpine Linux micro-VMs (powered by Apple's `Virtualization.framework` on macOS) so agents only see your active project directory (`/workspace`) and an isolated per-agent config profile (`~/.config/agentbox/agents/<id>`), while your host credentials (`~/.ssh`, `~/.aws`, Keychain) and neighboring files remain completely unreachable.

## High-Level Architecture

- **Host Orchestrator (`cmd/agentbox`)**: Compiles a single `GuestBootSpec` payload, resolves declarative agent profiles (`internal/agent`), and manages raw terminal (`termios`) + `SIGWINCH` resize sessions (`internal/session`).
- **Pluggable Hypervisor Driver (`internal/driver`)**: Boots an ephemeral Alpine Linux 6.12 kernel + minimal initramfs (`<500ms`) with VirtioFS directory sharing and dual VirtioConsole channels (`hvc0` raw PTY stream + `hvc1` bidirectional control & exit-code pipe).
- **Host-Matched Agent Toolchain (`guest/build_alpine.sh`)**: Automatically detects which supported coding agents (`claude`, `opencode`) are installed on the developer's host and provisions matching standalone Linux `musl` binaries into a read-only `/opt/agentbox` VirtioFS share—keeping the core initramfs lightweight (`~12 MB`) and boot time under `450ms`.
- **Custom Static `/init` (`guest/init`)**: Minimal Go PID 1 binary inside the guest that mounts dynamic VirtioFS shares (`/workspace`, `/opt/agentbox`, `/root/.claude`, `/root/.config/opencode`), wires persistent history symlinks, allocates a real Linux pseudo-terminal (`/dev/ptmx` -> `/dev/pts/0`), and powers off cleanly.

## Quickstart (macOS)

### Prerequisites
- macOS 13+ (Apple Silicon `arm64` or Intel `x86_64`)
- Go 1.22+
- `curl`, `python3`, and Xcode Command Line Tools (`codesign`)

### 1. Build the Guest Alpine Kernel, Initramfs & Agent Toolchain
Downloads and verifies official Alpine Linux 3.21 packages, provisions Linux `musl` binaries for agents installed on your host (`claude`, `opencode`), compiles the static Linux `/init`, and caches the assets in `~/.cache/agentbox/images/`:
```bash
make guest
```

### 2. Build & Sign the `agentbox` CLI
Compiles `./cmd/agentbox` and signs `bin/agentbox` with the macOS `com.apple.security.virtualization` entitlement:
```bash
make build
```

### 3. Run Claude Code, OpenCode, or an Interactive Shell
```bash
# Launch Claude Code interactively inside the micro-VM
./bin/agentbox --claude

# Launch OpenCode interactively inside the micro-VM
./bin/agentbox --opencode

# Open an interactive shell inside /workspace
./bin/agentbox shell

# Run an arbitrary command non-interactively
./bin/agentbox run -- /bin/sh -c "uname -a && ls -la /workspace"
```

## CLI Reference (Current)

```text
Usage:
  agentbox --claude [agent-args...]
  agentbox --opencode [agent-args...]
  agentbox run [--claude | --opencode | --agent=<id>] [--dir <path>] [-- <args...>]
  agentbox run [-i] [--dir <path>] -- <command> [args...]
  agentbox shell [--dir <path>]
  agentbox version
```

| Flag / Command | Default | Description |
| :--- | :--- | :--- |
| `--claude` | — | Launch Claude Code with isolated `~/.config/agentbox/agents/claude` persistence. |
| `--opencode` | — | Launch OpenCode with isolated `~/.config/agentbox/agents/opencode` persistence. |
| `--agent <id>` | — | Launch a registered coding agent (`claude`, `opencode`). |
| `-i`, `--interactive` | `false` (`true` for agents/`shell`) | Allocate a guest PTY (`/dev/pts/0`), enable host raw TTY mode, and forward `SIGWINCH`. |
| `--dir <path>` | `.` | Host directory mounted read-write at `/workspace` inside the guest VM. |
| `--kernel <path>` | `~/.cache/agentbox/images/vmlinuz` | Override path to the guest Linux kernel image. |
| `--initrd <path>` | `~/.cache/agentbox/images/initramfs.cpio.gz` | Override path to the guest initramfs image. |

## Feature Status & Roadmap

### Implemented (Phases 1 & 2)
- [x] **Micro-VM Lifecycle Engine (`internal/driver`)**: `HypervisorDriver` interface and macOS `Virtualization.framework` backend (`vz_darwin.go`).
- [x] **Unified `GuestBootSpec`**: Base64-encoded JSON boot specification passed via kernel command line and decoded by PID 1.
- [x] **Custom Static Go `/init` & Alpine Pipeline (`guest/`)**: Sub-500ms boot (`~430ms` end-to-end), dynamic VirtioFS mounting, clean unmount/sync, and exact exit-code propagation.
- [x] **Interactive PTY & `SIGWINCH` Forwarding (`internal/session`, `guest/init`)**: Host `termios` raw mode, guest `/dev/ptmx` pseudo-terminal allocation, and real-time window resize propagation over `/dev/hvc1`.
- [x] **Declarative Agent Registry (`internal/agent`)**: Embedded `registry.json` (`claude`, `opencode`), isolated `~/.config/agentbox/agents/<id>` VirtioFS mounts, persistent history file symlinking (`~/.claude.json`, `~/.opencode_history`), strict environment variable allowlisting, and host-matched agent binary provisioning.

### Planned Roadmap
- [ ] **Phase 3 — Security Hardening Engine (`internal/hardening`)**:
  - Host-side SNI / HTTP `CONNECT` egress proxy (`--network=agent-only|offline|unrestricted`) returning `HTTP 403 (X-AgentBox-Block-Reason)`.
  - Multi-mount `.git` protection (`--git=read-only|local-only|unrestricted`) and post-session workspace symlink escape scanner.
  - Global boundary rule injection into the guest's isolated agent config (`~/.claude/CLAUDE.md`, `~/.config/opencode/AGENTS.md`) without dirtying `/workspace`.
- [ ] **Phase 4 — Global Config Presets, VM Resource Sizing & Post-Session Audit (`internal/config`, `internal/audit`)**:
  - `~/.config/agentbox/config.yaml` profile presets (`agent-only`, `strict`, `permissive`).
  - Customizable micro-VM compute resources (`--cpus`, `--memory` / `cpus`, `memory_mb`) for large repositories and heavy test suites.
  - Workspace-scoped chat history filtering so unrelated project conversations are not exposed across workspaces.
  - Optional `.gitignore`-aware SHA-256 diffing and tool-disabled LLM security audit (`--audit` / `--no-audit`).
- [ ] **Phase 5 — Image Manager, Toolchain Sync, Self-Updater & Multi-Platform Drivers (`internal/image`, `internal/updater`)**:
  - Automatic first-run image pull, `agentbox image update-agents` version sync, and `agentbox update`.
  - Homebrew tap, `install.sh`, and Linux (`KVM/Firecracker`) / Windows (`Hyper-V/WSL2`) drivers.

## Development & Testing

```bash
# Run unit + Virtualization.framework integration tests (auto-signs test binaries)
make test
```

For the full threat model and subsystem architecture, see [`docs/design.md`](docs/design.md) and [`docs/roadmap.md`](docs/roadmap.md).
