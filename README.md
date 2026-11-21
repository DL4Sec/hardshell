# AgentBox

Hardware-isolated micro-VM sandbox for autonomous coding agents.

Autonomous coding agents run shell commands, install dependencies, and read untrusted content—exposing your machine to prompt injection and supply-chain attacks. **AgentBox** wraps your agent session in a lightweight Alpine Linux micro-VM (`<500ms` boot via macOS `Virtualization.framework`):

- **Scoped Workspace:** Only your project folder is mounted at `/workspace`. Your host `~/.ssh`, `~/.aws`, Keychain, and neighboring projects stay completely unreachable.
- **Same Agent Experience:** Interactive terminal UI, window resizing, and your host login, model, and theme preferences work out of the box.
- **Network & Git Guardrails:** The default `agent-only` profile filters proxied traffic to shared developer endpoints and the selected agent’s providers. Git metadata is read-only.

## Features

- [x] Micro-VM Lifecycle
- [x] Interactive Console
- [x] Declarative Agent Registry
- [x] Host Session Mirroring
- [x] Network Hardening
- [x] Git Hardening
- [x] Symlink Escape Protection
- [x] Global Configuration & Profiles
- [ ] Zero-Build Image Manager & Self-Updater
- [ ] Workspace Management
- [ ] Agent Credential Hardening
- [ ] Post-Session Security Audit
- [ ] Multi-Platform Drivers (Linux & Windows)
- [ ] Remote Worker Mode for external IDEs and coding agents

## Quickstart (macOS)

**Prerequisites:** macOS 13+ (Apple Silicon or Intel), the Go toolchain specified in `go.mod`, `curl`, `python3`, and Xcode Command Line Tools (`codesign`). Build the guest and CLI from the same checkout.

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
# Configure a profile once and allow local commits
./bin/agentbox config init --global
./bin/agentbox config profile add local-dev --from agent-only
./bin/agentbox config profile set local-dev git local-only
./bin/agentbox run --claude --profile local-dev

# Run completely offline (no network interface attached)
./bin/agentbox run --opencode --profile strict

# Sandbox a specific project directory
./bin/agentbox run --claude --dir ~/Projects/my-app

# Make local-dev the default and give it more memory
./bin/agentbox config profile set local-dev memory_mb 8192
./bin/agentbox config profile default local-dev

# Open an interactive shell inside the sandbox
./bin/agentbox shell

# Run a one-off command non-interactively
./bin/agentbox run -- /bin/sh -c "uname -a && ls -la /workspace"
```

## User Guide

### Config and profiles

The first launch creates `~/.config/agentbox/config.yaml` (schema version `1`, 2 vCPUs, 2048 MiB). The included profiles are `agent-only`, `strict` (offline), and `permissive` (unrestricted networking, local-only Git). Run `agentbox config --help` for the editing commands. You cannot remove the active default: select another profile first.

`--profile NAME` selects a global profile instead of the default. `--dir` selects the directory to mount; changing directories does not change the configuration.

```bash
agentbox config show --profile local-dev --agent claude
agentbox config validate
agentbox config list add --global hardening.allowed_domains packages.example.org
```

Settings take effect on the next launch. Removing an allow withdraws that grant; a block wins even if another source grants it. A shell or raw command receives no agent-specific grants. For the full editable schema see the [generated defaults](internal/config/defaults.yaml).

### Network policies (profile `network`)

| Mode | Behavior |
| :--- | :--- |
| `agent-only` *(default)* | Outbound traffic is restricted to LLM APIs and package registries (`npm`, `PyPI`, `Go`, `GitHub`, `Alpine`). All other domains—and `claude.ai` remote connectors—are blocked. |
| `offline` | Detaches the VM network card completely for zero-egress runs. |
| `unrestricted` | Full outbound internet access (including `claude.ai` remote connectors). |

### Git policies (profile `git`)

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
- **`claude.ai` Connectors:** Restricted sessions disable these connectors. Unrestricted networking leaves the choice to the agent's settings.

## CLI Reference

```text
Usage:
  agentbox --claude [agent-args...]
  agentbox --opencode [agent-args...]
  agentbox run [-q] [--claude | --opencode | --agent=<id>] [--profile NAME] [--dir PATH] [-- <args...>]
  agentbox run [-q] [-i] [--profile NAME] [--dir PATH] -- <command> [args...]
  agentbox shell [-q] [--profile NAME] [--dir PATH]
  agentbox config --help
  agentbox version
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--claude` | — | Launch Claude Code inside the sandbox. |
| `--opencode` | — | Launch OpenCode inside the sandbox. |
| `--agent <id>` | — | Launch a registered coding agent (`claude`, `opencode`). |
| `--profile NAME` | Global `default_profile` | Select the sandbox baseline. Replaces the former `--network`, `--git`, `--cpus`, and `--memory` launch flags. Edit profile `network`, `git`, `cpus`, or `memory_mb` instead. |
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
