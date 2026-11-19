# AgentBox

Hardware-isolated micro-VM sandbox for autonomous coding agents.

Autonomous coding agents run shell commands, install dependencies, and read untrusted content—exposing your machine to prompt injection and supply-chain attacks. **AgentBox** wraps your agent session in a lightweight Alpine Linux micro-VM (`<500ms` boot via macOS `Virtualization.framework`):

- **Scoped Workspace:** Only your project folder is mounted at `/workspace`. Your host `~/.ssh`, `~/.aws`, Keychain, and neighboring projects stay completely unreachable.
- **Same Agent Experience:** Interactive terminal UI, window resizing, and your host login, model, and theme preferences work out of the box.
- **Network & Git Guardrails:** Outbound traffic is filtered to LLM and package registry domains by default (`--network=agent-only`), and `.git` is mounted read-only (`--git=read-only`) so an injected prompt cannot push code or tamper with git hooks.

## Features

- [x] Micro-VM Lifecycle
- [x] Interactive Console
- [x] Declarative Agent Registry
- [x] Host Session Mirroring
- [x] Network Hardening
- [x] Git Hardening
- [x] Symlink Escape Protection
- [ ] Global Configuration & Profiles
- [ ] Zero-Build Image Manager & Self-Updater
- [ ] Agent Credential Hardening
- [ ] Post-Session Security Audit
- [ ] Multi-Platform Drivers (Linux & Windows)
- [ ] Remote Worker Mode for external IDEs and coding agents

## Quickstart (macOS)

**Prerequisites:** macOS 13+ (Apple Silicon or Intel), Go 1.22+, `curl`, `python3`, and Xcode Command Line Tools (`codesign`).

```bash
# 1. Build the guest Alpine kernel, initramfs & host-matched agent binaries
make guest

# 2. Build and sign the agentbox CLI
make build

# 3. Launch Claude Code or OpenCode in the current directory
./bin/agentbox --claude
./bin/agentbox --opencode
```

### Common Commands

```bash
# Allow local git commits inside the VM while keeping remote pushes blocked
./bin/agentbox run --claude --git=local-only

# Run with unrestricted outbound network access
./bin/agentbox run --claude --network=unrestricted

# Run completely offline (no network interface attached)
./bin/agentbox run --opencode --network=offline

# Sandbox a specific project directory
./bin/agentbox run --claude --dir ~/Projects/my-app

# Give the VM more compute for large repos or heavy test suites
./bin/agentbox run --claude --cpus 8 --memory 8G

# Open an interactive shell inside the sandbox
./bin/agentbox shell

# Run a one-off command non-interactively
./bin/agentbox run -- /bin/sh -c "uname -a && ls -la /workspace"
```

## User Guide

### Network Policies (`--network`)

| Mode | Behavior |
| :--- | :--- |
| `agent-only` *(default)* | Outbound traffic is restricted to LLM APIs and package registries (`npm`, `PyPI`, `Go`, `GitHub`, `Alpine`). All other domains—and `claude.ai` remote connectors—are blocked. |
| `offline` | Detaches the VM network card completely for zero-egress runs. |
| `unrestricted` | Full outbound internet access (including `claude.ai` remote connectors). |

### Git Policies (`--git`)

| Mode | Behavior |
| :--- | :--- |
| `read-only` *(default)* | Mounts `/workspace/.git` read-only and withholds host SSH/Git credentials. The agent can run `git status`, `git diff`, and `git log`, but cannot commit, push, or modify `.git/hooks`. |
| `local-only` | Mounts `/workspace/.git` read-write so the agent can create local commits and branches, while withholding host SSH/Git credentials so `git push` fails. |
| `unrestricted` | Full read-write `.git` access and host Git environment passthrough. |

### Host Login & Preferences

AgentBox keeps an isolated home directory for each agent under `~/.config/agentbox/agents/<id>` and mirrors your host login and preferences before every boot:

- **Claude Code:** Forwards your login from the macOS Keychain (`Claude Code-credentials`) or `~/.claude/.credentials.json`, plus your model, effort level, theme, output style, and permissions. (OpenCode session mirroring is planned).
- **One-Time macOS Keychain Prompt:** On first launch, macOS may ask whether `/usr/bin/security` can read `Claude Code-credentials`. Click **Always Allow** so future launches start without prompting.
- **Host Isolation:** Host MCP servers, hooks, and plugins are not mirrored because they reference host paths and binaries outside the VM.
- **`claude.ai` Connectors:** Forwarded Claude logins carry your account's `claude.ai` connectors (Slack, Atlassian, Linear, etc.). To prevent data exfiltration, connectors are disabled under `agent-only` and `offline`, and enabled only when you pass `--network=unrestricted`.

## CLI Reference

```text
Usage:
  agentbox --claude [agent-args...]
  agentbox --opencode [agent-args...]
  agentbox run [-q] [--claude | --opencode | --agent=<id>] [--network=<mode>] [--git=<mode>] [--cpus <n>] [--memory <size>] [--dir <path>] [-- <args...>]
  agentbox run [-q] [-i] [--network=<mode>] [--git=<mode>] [--cpus <n>] [--memory <size>] [--dir <path>] -- <command> [args...]
  agentbox shell [-q] [--network=<mode>] [--git=<mode>] [--cpus <n>] [--memory <size>] [--dir <path>]
  agentbox version
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--claude` | — | Launch Claude Code inside the sandbox. |
| `--opencode` | — | Launch OpenCode inside the sandbox. |
| `--agent <id>` | — | Launch a registered coding agent (`claude`, `opencode`). |
| `--network <mode>` | `agent-only` | Network policy: `agent-only`, `offline`, or `unrestricted`. |
| `--git <mode>` | `read-only` | Git policy: `read-only`, `local-only`, or `unrestricted`. |
| `--cpus <n>` | `4` | Guest vCPUs. |
| `--memory <size>` | `2048` | Guest memory in MiB, or with an `M`/`G` suffix (`512M`, `8G`). Minimum `512`. |
| `--dir <path>` | `.` | Host project directory mounted at `/workspace`. |
| `-i`, `--interactive` | `false` (`true` for agents/`shell`) | Allocate a guest PTY and forward terminal resize events. |
| `-q`, `--quiet` | `false` | Hide the startup progress checklist. |
| `--kernel <path>` | `~/.cache/agentbox/images/vmlinuz` | Override guest Linux kernel image path. |
| `--initrd <path>` | `~/.cache/agentbox/images/initramfs.cpio.gz` | Override guest initramfs image path. |

## Documentation & Development

- **System Architecture & Threat Model:** [`docs/design.md`](docs/design.md)
- **Development Roadmap:** [`docs/roadmap.md`](docs/roadmap.md)

```bash
# Run unit and Virtualization.framework integration tests
make test

# Remove build outputs and cached guest images
make clean
```
