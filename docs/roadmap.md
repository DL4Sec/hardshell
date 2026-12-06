# HardShell product roadmap

## Phase 1: Micro-VM boot and command execution

**Goal:** Run a project command inside a lightweight Alpine VM on macOS.

- [x] Define a common VM driver interface and support macOS Virtualization.framework.
- [x] Boot Alpine with a minimal `/init`.
- [x] Share the selected project, run a command, and return its exit code to the host.
- [x] Verify fast startup locally on macOS, with sub-500 ms observed in testing.

## Phase 2: Interactive agent sessions

**Goal:** Use a coding agent or shell in the VM from the host terminal.

- [x] Launch Claude Code, OpenCode, Codex CLI, or an interactive shell.
- [x] Support terminal input, output, and window resizing.
- [x] Provision supported agents based on the host installation and include essential command-line tools.
- [x] Persist each agent's settings and history independently.
- [x] Mirror the host Claude login and selected preferences.
- [x] Mirror host login and preferences for OpenCode.
- [x] Mirror host login and preferences for Codex CLI.

## Phase 3: Sandbox controls and feedback

**Goal:** Control what a session can access and explain the active restrictions.

- [x] Offer offline, proxy-filtered, and unrestricted network modes.
- [x] Report blocked proxy requests and restrict Claude.ai connectors in restricted sessions.
- [x] Support read-only Git metadata or local commits without forwarding host Git/SSH credentials.
- [x] Detect and report workspace symlinks pointing outside the project after a session.
- [x] Give the agent sandbox guidance without adding instructions to the project.

## Phase 4: Global configuration and profiles

**Goal:** Configure sandbox behavior once on the host and select a profile at launch.

- [x] Create and validate a global config with usable defaults.
- [x] Manage profiles from the CLI, protect the active default from deletion, and preview effective settings.
- [x] Configure VM sizing, Git policy, and network policy by profile.
- [x] Combine editable shared domain rules with the selected agent's provider domains.
- [x] Show startup progress and timings, with a quiet option.

## Phase 5: Installation and updates without local builds

**Goal:** Install, launch, and update HardShell without building the guest locally.

- [x] Distribute verified guest images and obtain them automatically on first use.
- [x] Install every detected supported agent and offer to match changed host versions at launch.
- [x] Detect stale images and agent versions, and let users refresh them.
- [x] Offer a one-line Apple Silicon installer, release checks, and CLI updates.

## Phase 6: Workspace management

**Goal:** Define how HardShell manages and secures workspaces.

- [ ] Support workspace-specific configuration.
- [ ] Keep agent history scoped to the relevant workspace.
- [ ] Support `--continue` for the current workspace.

## Phase 7: Agent credential hardening

**Goal:** Let agents authenticate without exposing long-lived credentials to the guest.

- [ ] Keep provider API keys and OAuth refresh tokens on the host.
- [ ] Support authenticated sessions and token renewal without persisting long-lived secrets in guest state.
- [ ] Enforce access to individual connectors that share a provider endpoint.

## Phase 8: Post-session workspace audit

**Goal:** Help developers review changes before running modified project code on the host.

- [ ] Identify workspace changes made during a session.
- [ ] Provide an agent-assisted review that flags potentially unsafe changes and explains them to the developer.
- [ ] Offer optional post-session and on-demand reviews that the user can cancel.

## Phase 9: Additional host platforms

**Goal:** Run HardShell on Linux and Windows as well as macOS.

- [ ] Support Linux hosts.
- [ ] Support Windows hosts.
- [ ] Verify session behavior and release packages across supported platforms.

## Backlog (Unscheduled)

- [ ] Offer Homebrew installation.
- [ ] Distribute prebuilt releases for Intel Macs.

- [ ] Let users opt in to selected connectors, custom model provider harnesses, MCP servers, skills, custom subagents, commands, or plugins while keeping sandbox isolation and filtered networking.
- [ ] Detect host or guest OAuth token refreshes and keep mirrored credentials synchronized across active sessions.
- [ ] Evaluate stronger outbound restrictions for traffic beyond proxy-aware clients.
- [ ] Address possible boot failures with oversized launch specifications. *Possible approach:* deliver the specification over a one-shot VM socket.
- [ ] Let external IDEs and coding agents use the isolated VM as a remote workspace. *Possible approach:* SSH.
- [ ] Provide guest development tools for installing dependencies, building projects, and running tests.
- [ ] Support additional coding agents, such as Gemini CLI and Aider.
