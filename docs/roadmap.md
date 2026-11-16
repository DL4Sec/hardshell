# AgentBox Execution Roadmap

## Phase 1: Minimal Micro-VM Boot & Custom `/init` Pipeline
- [x] Scaffold Go project layout (`cmd/agentbox`, `internal/driver`, `guest/`) and macOS `entitlements.plist`
- [x] Implement `HypervisorDriver` interface (`internal/driver/driver.go`) and `GuestBootSpec` struct
- [x] Implement macOS `Virtualization.framework` driver (`internal/driver/vz_darwin.go` using `code-hex/vz`)
- [x] Create Alpine Linux kernel + minimal `/init` rootfs build script (`guest/build_alpine.sh`)
- [x] Wire `agentbox run -- <cmd>` to boot the VM, mount `./` at `/workspace` via VirtioFS, execute `<cmd>`, propagate exit code, and shut down cleanly
- [x] Verify sub-500ms boot and clean exit code propagation on macOS

## Future Phases (Tracked Enhancements)
- [ ] **Configurable Micro-VM Compute Resources (Phase 4):** Support customizable vCPU count and RAM allocation via CLI flags (`--cpus`, `--memory`) and global profile presets (`cpus`, `memory_mb` in `~/.config/agentbox/config.yaml`) to handle heavy test suites and large repositories.

