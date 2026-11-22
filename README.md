# AgentBox

**AgentBox** runs your coding agent inside an isolated, lightweight Alpine Linux micro-VM on macOS to protect your host system from indirect prompt injections and credential theft.

- **Scoped workspace:** Only your selected project directory is mounted at `/workspace` where edits persist on the host. Your personal home directory, SSH keys and cloud credentials remain completely hidden while agent state stays isolated.
- **Transparent interactive experience:** Run your coding agent just as you would natively on your host with full terminal rendering, keyboard shortcuts and window resizing, completely unaware of the underlying micro-VM.
- **Network & Git guardrails:** Control which external domains the agent can reach over the network and restrict whether it can only read your Git history, make local commits or push changes upstream.

## Features

- [x] Micro-VM Lifecycle
- [x] Interactive Agent Sessions
- [x] Sandbox Controls and Feedback
- [x] Global Configuration and Profiles
- [ ] Installation and Updates
- [ ] Workspace Management
- [ ] Agent Credential Hardening
- [ ] Post-Session Workspace Audit
- [ ] Additional Host Platforms (Linux & Windows)

## Quickstart (macOS)

**Prerequisites:** macOS 13+ (Apple Silicon or Intel), the Go toolchain specified in `go.mod`, `curl`, `python3`, and Xcode Command Line Tools (`codesign`). Build the guest and CLI from the same checkout.

```bash
# 1. Build the guest Alpine kernel, initramfs & host-matched agent binaries
make guest

# 2. Build and sign the agentbox CLI
make build

# 3. Launch Claude Code, OpenCode, or Codex CLI in the current directory
./bin/agentbox --claude
./bin/agentbox --opencode
./bin/agentbox --codex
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
agentbox config show --profile permissive
agentbox config validate
agentbox config list add --global hardening.allowed_domains packages.example.org
```

Settings take effect on the next launch. Removing an allow withdraws that grant; a block wins even if another source grants it. A shell or raw command receives no agent-specific grants. For the full editable schema see the [generated defaults](internal/config/defaults.yaml).

### Network policies (profile `network`)

| Mode | Behavior |
| :--- | :--- |
| `agent-only` *(default)* | Filters proxy-aware HTTP(S) clients using shared and agent-specific domain rules. Claude.ai connectors are disabled in restricted Claude sessions. |
| `offline` | Detaches the VM network card completely for zero-egress runs. |
| `unrestricted` | No AgentBox filtering proxy. Claude.ai connector availability follows the agent's settings. |

### Git policies (profile `git`)

| Mode | Behavior |
| :--- | :--- |
| `read-only` *(default)* | Mounts an existing `.git` directory read-only. Project files remain editable. |
| `local-only` | Leaves Git metadata writable so the agent can create commits and branches. |

Neither Git mode forwards host Git tokens or shares your SSH directory or agent socket. Git policy controls metadata writes, not network access; it does not guarantee that a remote operation will fail.

### Host Login & Preferences

AgentBox persists selected guest settings and history per agent under `~/.config/agentbox/agents/<id>` and mirrors your active host login and preferences on launch:

- **Claude Code:** Copies the active login from the macOS Keychain (`Claude Code-credentials`) or `~/.claude/.credentials.json`, plus selected preferences such as model, theme, and permissions. The forwarded credentials are readable inside the guest.
- **OpenCode:** Copies saved provider credentials and accounts from `~/.local/share/opencode/opencode.db` into the guest's isolated database (without copying host session history), plus selected preferences and model choices from `~/.config/opencode/opencode.json(c)`, `~/.config/opencode/cli.json`, and `~/.local/state/opencode/model.json`. The forwarded credentials are readable inside the guest.
- **Codex CLI:** Copies the active login from the macOS Keychain (`Codex Auth`) or `~/.codex/auth.json`, plus selected preferences from `~/.codex/config.toml` while excluding host-specific model provider commands, MCP servers, hooks, plugins, and paths. Restricted sessions disable Codex apps/connectors by default. The forwarded credentials are readable inside the guest.
- **One-Time macOS Keychain Prompt (Claude & Codex):** On first launch, macOS may ask whether `/usr/bin/security` can read `Claude Code-credentials` or `Codex Auth`. Click **Always Allow** so future launches start without prompting.
- **Host Isolation:** Host MCP servers, hooks, skills, custom provider harnesses, and plugins are not mirrored because they reference host paths and binaries outside the VM.
- **Connectors & Apps:** Restricted sessions disable Claude.ai connectors and Codex apps. Unrestricted networking leaves the choice to the agent's settings.

## CLI Reference

```text
Usage:
  agentbox --claude [agent-args...]
  agentbox --opencode [agent-args...]
  agentbox --codex [agent-args...]
  agentbox run [-q] [--claude | --opencode | --codex | --agent=<id>] [--profile NAME] [--dir PATH] [-- <args...>]
  agentbox run [-q] [-i] [--profile NAME] [--dir PATH] -- <command> [args...]
  agentbox shell [-q] [--profile NAME] [--dir PATH]
  agentbox config --help
  agentbox version
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--claude` | — | Launch Claude Code inside the sandbox. |
| `--opencode` | — | Launch OpenCode inside the sandbox. |
| `--codex` | — | Launch Codex CLI inside the sandbox. |
| `--agent <id>` | — | Launch a registered coding agent (`claude`, `opencode`, `codex`). |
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
