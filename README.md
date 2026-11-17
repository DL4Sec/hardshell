# AgentBox

Hardware-isolated micro-VM sandbox for autonomous coding agents (`claude`, `opencode`). Run coding agents in auto-execution mode with sub-500ms boot times, interactive PTY passthrough, strict VirtioFS workspace scoping, SNI egress filtering, and Git repository hardening.

## Why AgentBox?

Autonomous coding agents execute arbitrary shell commands, install third-party dependencies, and parse untrusted content—exposing the host machine to **Indirect Prompt Injection** and **supply-chain RCE**.

`AgentBox` wraps agent sessions inside lightweight Alpine Linux micro-VMs (powered by Apple's `Virtualization.framework` on macOS) so agents only see your active project directory (`/workspace`) and an isolated per-agent config profile (`~/.config/agentbox/agents/<id>`), while your host credentials (`~/.ssh`, `~/.aws`, Keychain) and neighboring files remain completely unreachable.

## High-Level Architecture

- **Host Orchestrator (`cmd/agentbox`)**: Compiles a single `GuestBootSpec` payload, resolves declarative agent profiles (`internal/agent`), and manages raw terminal (`termios`) + `SIGWINCH` resize sessions (`internal/session`).
- **Unified Hardening Engine (`internal/hardening`)**:
  - **Host SNI / HTTP `CONNECT` Egress Proxy (`network.go`)**: Enforces domain allowlists (`--network=agent-only`), inspects HTTP `CONNECT` and TLS `ClientHello` SNI, and immediately rejects untrusted domains with `HTTP/1.1 403 Forbidden (X-AgentBox-Block-Reason: Egress domain untrusted)`.
  - **Git Multi-Mount & Credential Isolation (`git.go`)**: Overlays a separate read-only VirtioFS mount onto `/workspace/.git` (`--git=read-only`) and withholds host SSH/Git credentials.
  - **Filesystem Symlink Scanner (`filesystem.go`)**: Scans `/workspace` on session teardown to detect and warn on any symlinks resolving outside the workspace boundary.
- **Global Agent Boundary Rules (`internal/session/agent_rules.go`)**: Injects sandbox awareness and anti-prompt-injection rules into the guest's isolated agent config (`~/.claude/CLAUDE.md`, `~/.config/opencode/AGENTS.md`) without ever dirtying `/workspace`.
- **Pluggable Hypervisor Driver (`internal/driver`)**: Boots an ephemeral Alpine Linux 6.12 kernel + minimal initramfs (`<500ms`) with VirtioFS directory sharing, conditional `VirtioNet` NAT attachment, and dual VirtioConsole channels (`hvc0` raw PTY stream + `hvc1` bidirectional control & exit-code pipe).
- **Host-Matched Agent Toolchain (`guest/build_alpine.sh`)**: Automatically detects which supported coding agents (`claude`, `opencode`) are installed on the developer's host and provisions matching standalone Linux `musl` binaries into a read-only `/opt/agentbox` VirtioFS share.

## Quickstart (macOS)

### Prerequisites

- macOS 13+ (Apple Silicon `arm64` or Intel `x86_64`)
- Go 1.22+
- `curl`, `python3`, and Xcode Command Line Tools (`codesign`)

### 1. Build the Guest Alpine Kernel, Initramfs & Agent Toolchain

Downloads and verifies official Alpine Linux 3.21 packages, provisions Linux `musl` binaries matching the agents installed on your host (`claude`, `opencode`), compiles the static Linux `/init`, and caches the assets in `~/.cache/agentbox/images/`:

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
# Launch Claude Code (defaults: --network=agent-only --git=read-only)
./bin/agentbox --claude

# Launch OpenCode
./bin/agentbox --opencode

# Override network and git policies explicitly
./bin/agentbox run --opencode --network=agent-only --git=local-only

# Open an interactive shell inside /workspace
./bin/agentbox shell

# Run an arbitrary command non-interactively
./bin/agentbox run -- /bin/sh -c "uname -a && ls -la /workspace"
```

## Host-Mirrored Agent Sessions

Every coding agent launched through AgentBox should behave like the same agent on your host: already logged in, no first-run onboarding, and the same model, theme and preferences. The only difference is that it runs inside the micro-VM. Each agent declares what to mirror in its entry in [`internal/agent/registry.json`](internal/agent/registry.json), and AgentBox refreshes it from the host on every launch, before the VM boots:

| Registry field | Effect |
| :--- | :--- |
| `host_credentials` | Copies the host agent login into the agent's isolated guest config (mode `0600`). |
| `host_sync` | Copies host config keys into the guest. `exclude_keys` drops host-specific keys (host paths, host binaries, machine identity). |
| `env_vars` | Passes the listed API keys and tokens through when they are set on the host. |

| Agent | Login | Preferences | Env passthrough |
| :--- | :--- | :--- | :--- |
| Claude Code | macOS Keychain `Claude Code-credentials`, or `~/.claude/.credentials.json` on Linux | `~/.claude.json` (all keys except `projects`, `mcpServers`, `githubRepoPaths`, `machineID`), plus an allowlist from `~/.claude/settings.json` (model, effort, theme, output style, permissions, status line) | `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN` |
| OpenCode | not mirrored yet | not mirrored yet | `OPENCODE_API_KEY`, `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY` |

> **Why macOS may show a Keychain dialog.** On macOS, Claude Code stores its login in the encrypted Keychain, not in a file, and the Linux guest can't read the Keychain. Before boot, AgentBox reads the item on the host with Apple's `/usr/bin/security` tool. macOS may ask whether `security` can access `Claude Code-credentials`. Choose **Always Allow** to avoid the prompt on later launches: the grant is bound to Apple's signed `security` binary, so it survives `make build`. If you deny it, the session starts logged out.

MCP servers, hooks, plugins and per-project host settings are **not** mirrored, because they point to host binaries and paths that don't exist in the guest. A status line command that runs a host script renders empty in the guest. `/workspace` is pre-trusted, because the VM is the trust boundary. If the host agent isn't logged in, AgentBox prints a warning and you can log in from inside the guest (`/login` in Claude Code).

**claude.ai connectors follow `--network`.** The forwarded Claude login carries the connectors set up on your claude.ai account (Atlassian, Slack, ...). Their traffic goes through `mcp-proxy.anthropic.com`, which would bypass the egress allowlist. Under `agent-only` (the default) and `offline`, AgentBox forces `disableClaudeAiConnectors: true` in the guest settings, and the host egress proxy refuses `mcp-proxy.anthropic.com`, so a root agent can't re-enable them by editing settings. Run with `--network=unrestricted` to get the same connectors as on the host.

> **Accepted risk: the agent's login is readable inside the VM.** Mirroring copies the agent's OAuth session (access and refresh token) and any passed-through API keys into the guest. The agent, and any prompt-injected command it runs, can read them and send them to the allowlisted agent domains. This trade-off is deliberate. AgentBox protects the **host machine** (SSH keys, cloud credentials, Git credentials, files outside `/workspace`), not the agent's own account, and logging in from inside the guest would leave an equivalent token there anyway. Hardening credential storage and delivery for all agents is planned for Phase 5.

## CLI Reference (Current)

```text
Usage:
  agentbox --claude [agent-args...]
  agentbox --opencode [agent-args...]
  agentbox run [--claude | --opencode | --agent=<id>] [--network=<agent-only|offline|unrestricted>] [--git=<read-only|local-only|unrestricted>] [--dir <path>] [-- <args...>]
  agentbox run [-i] [--network=...] [--git=...] [--dir <path>] -- <command> [args...]
  agentbox shell [--network=...] [--git=...] [--dir <path>]
  agentbox version
```

| Flag / Command | Default | Description |
| :--- | :--- | :--- |
| `--claude` | — | Launch Claude Code with isolated `~/.config/agentbox/agents/claude` persistence. |
| `--opencode` | — | Launch OpenCode with isolated `~/.config/agentbox/agents/opencode` persistence. |
| `--agent <id>` | — | Launch a registered coding agent (`claude`, `opencode`). |
| `--network <mode>` | `agent-only` | Outbound network policy: `agent-only` (SNI allowlist proxy, claude.ai connectors blocked), `offline` (no NIC), or `unrestricted` (claude.ai connectors as on host). |
| `--git <mode>` | `read-only` | Git policy: `read-only` (`.git` RO mount), `local-only` (`.git` RW, no remote creds), or `unrestricted`. |
| `-i`, `--interactive` | `false` (`true` for agents/`shell`) | Allocate a guest PTY (`/dev/pts/0`), enable host raw TTY mode, and forward `SIGWINCH`. |
| `--dir <path>` | `.` | Host directory mounted read-write at `/workspace` inside the guest VM. |
| `--kernel <path>` | `~/.cache/agentbox/images/vmlinuz` | Override path to the guest Linux kernel image. |
| `--initrd <path>` | `~/.cache/agentbox/images/initramfs.cpio.gz` | Override path to the guest initramfs image. |

## Feature Status & Roadmap

### Implemented (Phases 1, 2 & 3)

- [x] **Micro-VM Lifecycle Engine (`internal/driver`)**: `HypervisorDriver` interface and macOS `Virtualization.framework` backend (`vz_darwin.go`).
- [x] **Unified `GuestBootSpec`**: Base64-encoded JSON boot specification passed via kernel command line and decoded by PID 1.
- [x] **Custom Static Go `/init` & Alpine Pipeline (`guest/`)**: Sub-500ms boot, dynamic VirtioFS mounting, DHCP + gateway routing, clean unmount/sync, and exact exit-code propagation.
- [x] **Interactive PTY & `SIGWINCH` Forwarding (`internal/session`, `guest/init`)**: Host `termios` raw mode, guest `/dev/ptmx` pseudo-terminal allocation, and real-time window resize propagation over `/dev/hvc1`.
- [x] **Declarative Agent Registry (`internal/agent`)**: Embedded `registry.json` (`claude`, `opencode`), isolated `~/.config/agentbox/agents/<id>` VirtioFS mounts, persistent history symlinking, host-matched agent binary provisioning, and [host-mirrored agent sessions](#host-mirrored-agent-sessions) (`host_credentials`, `host_sync`; Claude Code implemented, OpenCode pending).
- [x] **Security Hardening Engine (`internal/hardening`, `internal/session/agent_rules.go`)**:
  - Host-side SNI / HTTP `CONNECT` egress proxy (`--network=agent-only|offline|unrestricted`) returning `HTTP/1.1 403 Forbidden (X-AgentBox-Block-Reason: Egress domain untrusted)`.
  - Multi-mount `.git` protection (`--git=read-only|local-only|unrestricted`) and post-session workspace symlink escape scanner.
  - Global boundary rule injection into the guest's isolated agent config (`~/.claude/CLAUDE.md`, `~/.config/opencode/AGENTS.md`) without dirtying `/workspace`.

### Planned Roadmap

- [ ] **Phase 4 — Global Config Presets, VM Resource Sizing & Post-Session Audit (`internal/config`, `internal/audit`)**:
  - `~/.config/agentbox/config.yaml` profile presets (`agent-only`, `strict`, `permissive`).
  - Customizable micro-VM compute resources (`--cpus`, `--memory` / `cpus`, `memory_mb`) for large repositories and heavy test suites.
  - Workspace-scoped chat history filtering so unrelated project conversations are not exposed across workspaces.
  - Optional `.gitignore`-aware SHA-256 diffing and tool-disabled LLM security audit (`--audit` / `--no-audit`).
- [ ] **Phase 5 — Image Manager, Toolchain Sync, Self-Updater & Multi-Platform Drivers (`internal/image`, `internal/updater`)**:
  - Automatic first-run image pull, `agentbox image update-agents` version sync, and `agentbox update`.
  - Homebrew tap, `install.sh`, and Linux (`KVM/Firecracker`) / Windows (`Hyper-V/WSL2`) drivers.
  - Agent credential hardening: how credentials and API keys for all agents are stored and delivered to the guest (design still open).

## Development & Testing

```bash
# Run unit + Virtualization.framework integration tests (auto-signs test binaries)
make test

# Remove build outputs and cached guest images
make clean
```

For the full threat model and subsystem architecture, see [`docs/design.md`](docs/design.md) and [`docs/roadmap.md`](docs/roadmap.md).
