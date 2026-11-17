# AgentBox Execution Roadmap

## Phase 1: Minimal Micro-VM Boot & Custom `/init` Pipeline
- [x] Scaffold Go project layout (`cmd/agentbox`, `internal/driver`, `guest/`) and macOS `entitlements.plist`
- [x] Implement `HypervisorDriver` interface (`internal/driver/driver.go`) and `GuestBootSpec` struct
- [x] Implement macOS `Virtualization.framework` driver (`internal/driver/vz_darwin.go` using `code-hex/vz`)
- [x] Create Alpine Linux kernel + minimal `/init` rootfs build script (`guest/build_alpine.sh`)
- [x] Wire `agentbox run -- <cmd>` to boot the VM, mount `./` at `/workspace` via VirtioFS, execute `<cmd>`, propagate exit code, and shut down cleanly
- [x] Verify sub-500ms boot and clean exit code propagation on macOS

## Phase 2: Interactive PTY & Declarative Agent Registry
- [x] Implement declarative Agent Registry (`internal/agent/registry.json`, `agent.go`, `registry.go`) for `claude` and `opencode`
- [x] Map isolated host config storage (`~/.config/agentbox/agents/<id>`) and `history_files` symlinks into `GuestBootSpec`
- [x] Implement host raw terminal (`termios`) passthrough and `SIGWINCH` window resize forwarding (`internal/session/tty.go`)
- [x] Update `/init` (`guest/init/main.go`) to mount dynamic VirtioFS shares, allocate a Linux PTY (`/dev/ptmx`), and handle `WINCH <cols> <rows>` over `/dev/hvc1`
- [x] Update `guest/build_alpine.sh` to provision base tools (`git`, `curl`, `bash`, `ripgrep`) and host-detected coding agents (`claude`, `opencode`) matching the developer's host environment
- [x] Wire `agentbox run --claude`, `agentbox run --opencode`, `agentbox --claude`, `agentbox --opencode`, and `agentbox shell` in `cmd/agentbox/main.go`
- [x] Verify interactive PTY rendering, `SIGWINCH` resizing, and isolated config persistence with unit and integration tests
- [x] Forward the host Claude login (macOS Keychain `Claude Code-credentials` / `~/.claude/.credentials.json`) and mirror allowlisted host settings and onboarding state into the guest on every launch (`host_credentials`, `host_sync` in `internal/agent/registry.json`, `internal/agent/hostsync.go`)

## Phase 3: Hardening Engine (SNI Egress Proxy, Git Isolation & Global Agent Rules)
- [x] Implement `internal/hardening` (`HardeningEngine`, `NetworkPolicy`, `GitPolicy`)
- [x] Implement host-side SNI/HTTP `CONNECT` egress proxy (`internal/hardening/network.go`) returning `HTTP/1.1 403 Forbidden` with `X-AgentBox-Block-Reason`
- [x] Isolate claude.ai connectors according to `--network`: `disableClaudeAiConnectors` guest override (`restricted_network_overrides`) plus egress denylist for `mcp-proxy.anthropic.com` (`DefaultBlockedDomains`)
- [x] Implement multi-mount `.git` read-only isolation (`--git=read-only|local-only|unrestricted`) and credential filtering (`internal/hardening/git.go`)
- [x] Implement post-session workspace symlink escape scanner (`internal/hardening/filesystem.go`)
- [x] Implement global sandbox boundary rule injection into isolated guest agent config (`internal/session/agent_rules.go`)
- [x] Wire `VirtioNet` NAT attachment (`internal/driver/vz_darwin.go`), guest DHCP + gateway proxy routing (`guest/init/main.go`), and `--network` / `--git` CLI flags (`cmd/agentbox/main.go`)
- [x] Verify SNI proxy allowlist/403 blocking, `.git` read-only mount enforcement, symlink escape detection, and global rule injection with unit and integration tests

## Future Phases (Tracked Enhancements)
- [ ] **Configurable Micro-VM Compute Resources (Phase 4):** Support customizable vCPU count and RAM allocation via CLI flags (`--cpus`, `--memory`) and global profile presets (`cpus`, `memory_mb` in `~/.config/agentbox/config.yaml`) to handle heavy test suites and large repositories.
- [ ] **Workspace-Scoped Chat History Filtering (Phase 4/5):** Scope or filter persisted agent chat histories (`~/.config/agentbox/agents/<id>`) per workspace/repository so unrelated project conversations are not exposed to the active session.
- [ ] **Guest Agent Toolchain Version Sync & Update Management (Phase 5):** Keep pre-installed guest agent binaries (`claude`, `opencode`) synchronized with host versions (`agentbox image update-agents`) and suppress ephemeral in-VM auto-updater warnings (`DISABLE_AUTOUPDATER=1`).
- [ ] **Agent Credential Hardening (Phase 5):** Design how agentbox stores and delivers credentials and API keys for all registered agents (Claude OAuth session, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `OPENCODE_API_KEY`, ...). Phase 2 forwards the host Claude login (macOS Keychain / `~/.claude/.credentials.json`) and `oauthAccount` into the VM as an accepted risk, since the threat model protects the host. Open questions: agentbox-owned secret store vs host Keychain forwarding, narrowly scoped tokens (e.g. `claude setup-token`), refresh-token rotation between host and guest, and a host-side credential-injecting proxy so raw keys never enter the VM.

