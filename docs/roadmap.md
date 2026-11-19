# AgentBox Execution Roadmap

Development is structured into **8 focused, dependency-ordered phases** so each milestone delivers and verifies one cohesive subsystem:

```text
Phase 1: Minimal Micro-VM Boot & Custom /init Pipeline
   │
   ▼
Phase 2: Interactive PTY & Declarative Agent Registry
   │
   ▼
Phase 3: Hardening Engine (SNI Egress Proxy, Git Multi-Mount & Global Rules)
   │
   ▼
Phase 4: Global Configuration, Resource Sizing & Connector Policies
   │
   ▼
Phase 5: Zero-Build Image Manager, Pure-Go Toolchain Sync & Self-Updater
   │
   ▼
Phase 6: Agent Credential Hardening & Host-Side Secret Broker
   │
   ▼
Phase 7: Post-Session Agentic Workspace Audit
   │
   ▼
Phase 8: Multi-Platform Hypervisor Drivers (Linux KVM & Windows Hyper-V)
```

---

## Phase 1: Minimal Micro-VM Boot & Custom `/init` Pipeline
- **Goal:** Build the `HypervisorDriver` interface, `vz_darwin.go` bindings, and the Alpine Linux kernel + rootfs boot pipeline driven by `GuestBootSpec`.
- **Artifact:** `agentbox run -- <cmd>` boots Alpine in `<500ms`, mounts `/workspace` via VirtioFS, executes a command, and returns its exact exit code to the host.

- [x] Scaffold Go project layout (`cmd/agentbox`, `internal/driver`, `guest/`) and macOS `entitlements.plist`
- [x] Implement `HypervisorDriver` interface (`internal/driver/driver.go`) and `GuestBootSpec` struct
- [x] Implement macOS `Virtualization.framework` driver (`internal/driver/vz_darwin.go` using `code-hex/vz`)
- [x] Create Alpine Linux kernel + minimal `/init` rootfs build script (`guest/build_alpine.sh`)
- [x] Wire `agentbox run -- <cmd>` to boot the VM, mount `./` at `/workspace` via VirtioFS, execute `<cmd>`, propagate exit code, and shut down cleanly
- [x] Verify sub-500ms boot and clean exit code propagation on macOS

---

## Phase 2: Interactive PTY & Declarative Agent Registry
- **Goal:** Implement `termios` raw TTY passthrough + `SIGWINCH` forwarding (`internal/session`) alongside `internal/agent` (`registry.json` and isolated `~/.config/agentbox/agents/<id>` mounts).
- **Artifact:** Running `agentbox --claude` or `agentbox --opencode` launches an interactive agent session with full terminal rendering, persistent auth/history, and zero host home directory exposure.

- [x] Implement declarative Agent Registry (`internal/agent/registry.json`, `agent.go`, `registry.go`) for `claude` and `opencode`
- [x] Map isolated host config storage (`~/.config/agentbox/agents/<id>`) and `history_files` symlinks into `GuestBootSpec`
- [x] Implement host raw terminal (`termios`) passthrough and `SIGWINCH` window resize forwarding (`internal/session/tty.go`)
- [x] Update `/init` (`guest/init/main.go`) to mount dynamic VirtioFS shares, allocate a Linux PTY (`/dev/ptmx`), and handle `WINCH <cols> <rows>` over `/dev/hvc1`
- [x] Update `guest/build_alpine.sh` to provision base tools (`git`, `curl`, `bash`, `ripgrep`) and host-detected coding agents (`claude`, `opencode`) matching the developer's host environment
- [x] Wire `agentbox run --claude`, `agentbox run --opencode`, `agentbox --claude`, `agentbox --opencode`, and `agentbox shell` in `cmd/agentbox/main.go`
- [x] Verify interactive PTY rendering, `SIGWINCH` resizing, and isolated config persistence with unit and integration tests
- [x] Forward the host Claude login (macOS Keychain `Claude Code-credentials` / `~/.claude/.credentials.json`) and mirror allowlisted host settings and onboarding state into the guest on every launch (`host_credentials`, `host_sync` in `internal/agent/registry.json`, `internal/agent/hostsync.go`)

---

## Phase 3: Hardening Engine (SNI Egress Proxy, Git Isolation & Global Agent Rules)
- **Goal:** Implement `internal/hardening` containing the host-side SNI/HTTP `CONNECT` egress proxy (`403 X-AgentBox-Block-Reason`), multi-mount `.git` read-only isolation (`--git=read-only` / `local-only`), and post-session symlink escape detection. Inject sandbox awareness rules into the guest's isolated global agent config (`~/.claude/CLAUDE.md`).
- **Artifact:** Complete runtime containment—the agent knows its boundaries, `/workspace` stays clean of injected rule files, and unauthorized pushes or network exfiltration fail cleanly.

- [x] Implement `internal/hardening` (`HardeningEngine`, `NetworkPolicy`, `GitPolicy`)
- [x] Implement host-side SNI/HTTP `CONNECT` egress proxy (`internal/hardening/network.go`) returning `HTTP/1.1 403 Forbidden` with `X-AgentBox-Block-Reason`
- [x] Isolate `claude.ai` connectors according to `--network`: `disableClaudeAiConnectors` guest override (`restricted_network_overrides`) plus egress denylist for `mcp-proxy.anthropic.com` (`DefaultBlockedDomains`)
- [x] Implement multi-mount `.git` read-only isolation (`--git=read-only|local-only|unrestricted`) and credential filtering (`internal/hardening/git.go`)
- [x] Implement post-session workspace symlink escape scanner (`internal/hardening/filesystem.go`)
- [x] Implement global sandbox boundary rule injection into isolated guest agent config (`internal/session/agent_rules.go`)
- [x] Wire `VirtioNet` NAT attachment (`internal/driver/vz_darwin.go`), guest DHCP + gateway proxy routing (`guest/init/main.go`), and `--network` / `--git` CLI flags (`cmd/agentbox/main.go`)
- [x] Verify SNI proxy allowlist/403 blocking, `.git` read-only mount enforcement, symlink escape detection, and global rule injection with unit and integration tests

---

## Phase 4: Global Configuration, Resource Sizing & Connector Policies
- **Goal:** Implement `~/.config/agentbox/config.yaml` profile loading (`internal/config`), customizable micro-VM compute resources (`--cpus`, `--memory`), fine-grained domain/connector policies, and workspace-scoped chat history isolation.
- **Artifact:** End-to-end configurable security and compute resource profiles (`--profile=strict|agent-only|permissive`) without repository config poisoning.

- [ ] Implement global configuration loader and profile presets (`~/.config/agentbox/config.yaml`: `agent-only`, `strict`, `permissive`) in `internal/config`, including compute settings (`cpus`, `memory_mb`) that fill `driver.VMResources` below CLI flags
- [x] Support configurable micro-VM compute resources via CLI flags (`--cpus`, `--memory`) through `driver.VMResources` to handle large repositories and heavy test suites
- [ ] Support fine-grained `claude.ai` and MCP connector controls (`allowed_domains` / `blocked_domains` in `config.yaml`, opt-in `--connectors` under `--network=agent-only`, and guest-side per-provider tool scoping via read-only `/etc/claude-code/managed-settings.json`)
- [ ] Scope or filter persisted agent chat histories (`~/.config/agentbox/agents/<id>`) per workspace/repository so unrelated project conversations are not exposed to the active session
- [x] Startup progress checklist with per-step timings (host steps + guest `STATUS` milestones over `hvc1`) and `-q` / `--quiet`

---

## Phase 5: Zero-Build Image Manager, Pure-Go Toolchain Sync & Self-Updater
- **Goal:** Formalize `internal/image` and `internal/updater` so end users never run `make` (automatic first-run base image pull with compile-time SHA-256 verification, pure-Go host-matched agent binary sync, and `agentbox update`).
- **Artifact:** Zero-build user experience: install via `curl ... | bash` or Homebrew, run `agentbox --claude` immediately, and update via `agentbox update`.

- [ ] Publish pre-built `vmlinuz-{arm64,amd64}` and `initramfs-{arm64,amd64}.cpio.gz` assets to GitHub Releases in CI (`guest/build_alpine.sh`), shared across macOS, Linux, and Windows hosts, and verify them on first run against compile-time pinned SHA-256 hashes embedded in the `agentbox` binary (`internal/image`)
- [ ] Auto-provision and version-sync host-matched Linux `musl` agent binaries (`claude`, `opencode`) at runtime in pure Go (`net/http`, `archive/tar`, `compress/gzip`) from `registry.npmjs.org` with `SHA-512` `dist.integrity` verification and bounded single-binary extraction into the read-only `/opt/agentbox` share (`~/.cache/agentbox/images/toolchain/bin/`)
- [ ] Track base image hashes (`guest/build_alpine.sh` + `guest/init/main.go` for local dev builds, release SHA-256 for distributed builds) and cached agent versions in `~/.cache/agentbox/images/manifest.json` so stale images or upgraded host agents are detected and updated automatically
- [ ] Implement CLI self-updater (`agentbox update` in `internal/updater`), one-line `install.sh` installer, and Homebrew tap
- [ ] Add `agentbox image pull` (refresh and verify cached guest assets) and a release update check to `agentbox version`

---

## Phase 6: Agent Credential Hardening & Host-Side Secret Broker
- **Goal:** Protect active agent credentials (LLM API keys and forwarded OAuth tokens) that the guest agent needs to operate, ensuring raw long-lived secrets and OAuth refresh tokens never reside in the guest VM environment or filesystem.
- **Artifact:** Host-side L7 credential gateway and secret broker that injects real `x-api-key` / `Authorization` headers on the host and handles OAuth token refreshes outside the VM.

- [ ] Implement host-side L7 credential-injecting gateway (`http://host.agentbox.internal:<port>/<provider>`) wired to guest `ANTHROPIC_BASE_URL` / `OPENAI_BASE_URL` / `GEMINI_BASE_URL` with per-session ephemeral placeholder tokens (`abx-session-<random>`)
- [ ] Keep long-lived OAuth `refreshToken` values exclusively on the host; handle OAuth access-token refresh transparently inside the host gateway against the host Keychain / credential store
- [ ] For any agent auth flow that cannot route via `*_BASE_URL`, strip `refreshToken` before boot and deliver short-lived tokens via a guest `apiKeyHelper` or volatile in-memory `tmpfs` (`/run/agentbox/creds`, mode `0600`) rather than persistent VirtioFS disk
- [ ] Add L7 path filtering on the host credential gateway for `mcp-proxy.anthropic.com` to support hard host-enforced per-connector allowlisting

---

## Phase 7: Post-Session Agentic Workspace Audit
- **Goal:** Build the optional `internal/audit` package (`.gitignore`-aware SHA-256 manifest hashing and tool-disabled LLM diff evaluation with `--audit` / `--no-audit` flags and `Ctrl+C` cancellation).
- **Artifact:** Post-session security inspection that flags suspicious build-script, `Makefile`, `package.json`, or hook mutations before the developer runs commands on the host.

- [ ] Implement `.gitignore`-aware pre-session and post-session SHA-256 workspace manifest hashing and unified diff generation (`internal/audit/manifest.go`, `diff.go`)
- [ ] Implement tool-disabled agentic diff reviewer (`internal/audit/evaluator.go`) wrapping untrusted diffs in `<untrusted_diff>` tags with `Ctrl+C` instant abort
- [ ] Wire `--audit` / `--no-audit` CLI flags and `agentbox audit --dir <path>` standalone command

---

## Phase 8: Multi-Platform Hypervisor Drivers (Linux & Windows)
- **Goal:** Expand `HypervisorDriver` (`internal/driver`) to Linux (`KVM/Firecracker`) and Windows (`Hyper-V/WSL2`), reusing the exact same Alpine Linux guest kernel, initramfs, and `GuestBootSpec` contract.
- **Artifact:** Cross-platform `agentbox` releases running on macOS, Linux, and Windows.

- [ ] Implement Linux `KVM` hypervisor driver (`internal/driver/kvm_linux.go`) with VirtioFS, VirtioNet, and dual VirtioConsole support
- [ ] Implement Windows `Hyper-V` / `WHPX` hypervisor driver (`internal/driver/hyperv_win.go`)
- [ ] Add cross-platform CI test matrix and release packaging for Linux (`amd64`/`arm64`) and Windows (`amd64`)

---

## Backlog (Unscheduled)
Tasks identified but not yet assigned to a phase. Move an item into a phase once its design is settled.

- [ ] Remote Worker Mode: let external IDEs and coding agent apps use the isolated VM as a remote workspace. Keep the connection transport-agnostic; SSH is a possible option.
- [ ] Generic `--continue` flag to reopen the last session of the current workspace, mapped per agent in `registry.json` (no agent-specific `--resume <id>`). Guest transcripts already persist in `~/.config/agentbox/agents/<id>/`, but every workspace maps to `/workspace`, so all Claude sessions share the `-workspace` slug and "last session" can belong to another project (depends on the Phase 4 history-scoping item). The guest's exit hint `claude --resume <id>` is also misleading when run on the host. Open design questions: per-workspace session scoping, a host-correct exit hint, and OpenCode (single `opencode.db`).
- [ ] Provision guest dev toolchains (`node`/`npm`, `python3`/`pip`, `make`, `gcc`/`g++`, `tar`). Today `guest/build_alpine.sh` installs only `curl`, `git` and `ripgrep`, so agents can't run builds or tests, and the `npm`/`PyPI` egress allowlist has no client. Open questions: initramfs size and boot-time budget vs. an on-demand toolchain share.
- [ ] Mirror the host OpenCode login and settings into the guest (`host_credentials` / `host_sync` for `opencode` in `registry.json`), matching the Claude experience.
- [ ] Register additional coding agents (Codex CLI, Gemini CLI, Aider) in `registry.json`, with host-matched provisioning in `guest/build_alpine.sh`.
