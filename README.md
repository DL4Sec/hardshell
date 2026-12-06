# HardShell

**HardShell** runs your coding agent inside an isolated, lightweight Alpine Linux micro-VM on macOS to protect your host system from indirect prompt injections and credential theft.

- **Scoped workspace:** Only your selected project directory is mounted at `/workspace` where edits persist on the host. Your personal home directory, SSH keys and cloud credentials remain completely hidden while agent state stays isolated.
- **Transparent interactive experience:** Run your coding agent just as you would natively on your host with full terminal rendering, keyboard shortcuts and window resizing, completely unaware of the underlying micro-VM.
- **Network & Git guardrails:** Control which external domains the agent can reach over the network and restrict whether it can only read your Git history, make local commits or push changes upstream.

## Features

- [x] Micro-VM Lifecycle
- [x] Interactive Agent Sessions
- [x] Sandbox Controls and Feedback
- [x] Global Configuration and Profiles
- [x] Installation and Updates
- [ ] Workspace Management
- [ ] Agent Credential Hardening
- [ ] Post-Session Workspace Audit
- [ ] Additional Host Platforms (Linux & Windows)

## Quickstart (macOS)

### Apple Silicon release installation

On an Apple Silicon Mac running macOS 13 or later, install the latest stable release.

```sh
curl -fsSL https://github.com/DL4Sec/hardshell/releases/latest/download/install.sh | /bin/sh
hardshell --claude
```

The installer detects every supported coding agent on your Mac’s PATH and prepares its matching Linux version before installing the CLI in `~/.local/bin`. Add that directory to your PATH if prompted. With no supported agents installed, you can still use the base shell. The first launch downloads the pinned Alpine guest.

Every release session checks the host versions, including shell sessions. If Claude has changed while you’re launching Codex, HardShell offers to switch its installed Claude version. Enter or `n` keeps the installed version and asks again on a later interactive launch. Quiet and noninteractive launches keep existing versions automatically. Selecting a newly installed host agent prepares it on first use. Sessions mount only the selected agent. Use `refresh --agent <id>` to explicitly adopt its current host version.

```sh
hardshell update --check        # Compare with the latest stable release
hardshell update                # Update the installer-managed CLI
hardshell refresh --agent codex # Verify or repair the guest and prepare Codex
```

The installer and updater trust the official GitHub release channel. The release executable uses ad hoc signing with the macOS virtualization entitlement. See the [release trust model](docs/design.md#release-distribution).

### Build from source

**Prerequisites:** macOS 13+ (Apple Silicon or Intel), the Go toolchain specified in `go.mod`, `curl`, `python3`, and Xcode Command Line Tools (`codesign`). Build the guest and CLI from the same checkout.

```bash
# 1. Build the guest Alpine kernel, initramfs & host-matched agent binaries
make guest

# 2. Build and sign the hardshell CLI
make build

# 3. Launch Claude Code, OpenCode, or Codex CLI in the current directory
./bin/hardshell --claude
./bin/hardshell --opencode
./bin/hardshell --codex
```

The Python guest builder stores source-built files under `~/.cache/hardshell/images/builds`. A successful `make guest` switches all guest files together. Earlier builds remain available to running sessions until you run `make clean`.

### Common Commands

```bash
# Configure a profile once and allow local commits
./bin/hardshell config init --global
./bin/hardshell config profile add local-dev --from agent-only
./bin/hardshell config profile set local-dev git local-only
./bin/hardshell run --claude --profile local-dev

# Run completely offline (no network interface attached)
./bin/hardshell run --opencode --profile strict

# Sandbox a specific project directory
./bin/hardshell run --claude --dir ~/Projects/my-app

# Make local-dev the default and give it more memory
./bin/hardshell config profile set local-dev memory_mb 8192
./bin/hardshell config profile default local-dev

# Open an interactive shell inside the sandbox
./bin/hardshell shell

# Run a one-off command non-interactively
./bin/hardshell run -- /bin/sh -c "uname -a && ls -la /workspace"
```

## User Guide

### Config and profiles

The first launch creates `~/.config/hardshell/config.yaml` (schema version `1`, 2 vCPUs, 2048 MiB). The included profiles are `agent-only`, `strict` (offline), and `permissive` (unrestricted networking, local-only Git). Run `hardshell config --help` for the editing commands. You cannot remove the active default: select another profile first.

`--profile NAME` selects a global profile instead of the default. `--dir` selects the directory to mount; changing directories does not change the configuration.

```bash
hardshell config show --profile permissive
hardshell config validate
hardshell config list add --global hardening.allowed_domains packages.example.org
```

Settings take effect on the next launch. Removing an allow withdraws that grant; a block wins even if another source grants it. A shell or raw command receives no agent-specific grants. For the full editable schema see the [generated defaults](internal/config/defaults.yaml).

### Network policies (profile `network`)

| Mode | Behavior |
| :--- | :--- |
| `agent-only` *(default)* | Filters proxy-aware HTTP(S) clients using shared and agent-specific domain rules. Claude.ai connectors are disabled in restricted Claude sessions. |
| `offline` | Detaches the VM network card completely for zero-egress runs. |
| `unrestricted` | No HardShell filtering proxy. Claude.ai connector availability follows the agent's settings. |

### Git policies (profile `git`)

| Mode | Behavior |
| :--- | :--- |
| `read-only` *(default)* | Mounts an existing `.git` directory read-only (linked worktrees or `.git` files require `local-only`). Project files remain editable. |
| `local-only` | Leaves Git metadata writable so the agent can create commits and branches. |

Neither Git mode forwards host Git tokens or shares your SSH directory or agent socket. Git policy controls metadata writes, not network access; it does not guarantee that a remote operation will fail.

### Host Login & Preferences

HardShell persists selected guest settings and history per agent under `~/.config/hardshell/agents/<id>` and mirrors your active host login and preferences on launch:

- **Claude Code:** Copies the active login from the macOS Keychain (`Claude Code-credentials`) or `~/.claude/.credentials.json`, plus selected preferences such as model, theme, and permissions. The forwarded credentials are readable inside the guest.
- **OpenCode:** Copies saved provider credentials and accounts from `~/.local/share/opencode/opencode.db` into the guest's isolated database (without copying host session history), plus selected preferences and model choices from `~/.config/opencode/opencode.json(c)`, `~/.config/opencode/cli.json`, and `~/.local/state/opencode/model.json`. The forwarded credentials are readable inside the guest.
- **Codex CLI:** Copies the active login from the macOS Keychain (`Codex Auth`) or `~/.codex/auth.json`, plus selected preferences from `~/.codex/config.toml` while excluding host-specific model provider commands, MCP servers, hooks, plugins, and paths. Restricted sessions disable Codex apps/connectors by default. The forwarded credentials are readable inside the guest.
- **One-Time macOS Keychain Prompt (Claude & Codex):** On first launch, macOS may ask whether `/usr/bin/security` can read `Claude Code-credentials` or `Codex Auth`. Click **Always Allow** so future launches start without prompting.
- **Host Isolation:** Host MCP servers, hooks, skills, custom provider harnesses, and plugins are not mirrored because they reference host paths and binaries outside the VM.
- **Connectors & Apps:** Restricted sessions disable Claude.ai connectors and Codex apps. Unrestricted networking leaves the choice to the agent's settings.

## CLI Reference

```text
Usage:
  hardshell --claude [agent-args...]
  hardshell --opencode [agent-args...]
  hardshell --codex [agent-args...]
  hardshell run [-q] [--claude | --opencode | --codex | --agent=<id>] [--profile NAME] [--dir PATH] [-- <args...>]
  hardshell run [-q] [-i] [--profile NAME] [--dir PATH] -- <command> [args...]
  hardshell shell [-q] [--profile NAME] [--dir PATH]
  hardshell config --help
  hardshell init
  hardshell version
  hardshell update [--check]
  hardshell refresh [--agent <id>]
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
| `--kernel <path>` | Pinned release kernel or local build | Override guest Linux kernel image path. |
| `--initrd <path>` | Pinned release initramfs or local build | Override guest initramfs image path. |

## Documentation & Development

To publish from an Apple Silicon Mac, install the supported host agents and sign in with `gh auth login` using an account with release access.
From a clean checkout matching GitHub’s current `main`, run `./scripts/release.sh vX.Y.Z` to build, test in a VM, verify the uploaded assets, and publish.
The release includes the HardShell license, the exact Alpine package inventory in `alpine-packages.tsv`, and the corresponding Alpine recipes and source files in `alpine-sources.tar.gz`.

- **System Architecture & Threat Model:** [`docs/design.md`](docs/design.md)
- **Development Roadmap:** [`docs/roadmap.md`](docs/roadmap.md)

```bash
# Run unit and Virtualization.framework integration tests
make test

# Remove build outputs and cached guest images
make clean
```
