# AgentBox Execution Roadmap

## Phase 1: Minimal Micro-VM Boot & Custom `/init` Pipeline
- [ ] Scaffold Go project layout (`cmd/agentbox`, `internal/driver`, `guest/`) and macOS `entitlements.plist`
- [ ] Implement `HypervisorDriver` interface (`internal/driver/driver.go`) and `GuestBootSpec` struct
- [ ] Implement macOS `Virtualization.framework` driver (`internal/driver/vz_darwin.go` using `code-hex/vz`)
- [ ] Create Alpine Linux kernel + minimal `/init` rootfs build script (`guest/build_alpine.sh`)
- [ ] Wire `agentbox run -- <cmd>` to boot the VM, mount `./` at `/workspace` via VirtioFS, execute `<cmd>`, propagate exit code, and shut down cleanly
- [ ] Verify sub-500ms boot and clean exit code propagation on macOS
