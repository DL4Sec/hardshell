# AgentBox — OpenCode Behavioral & Architectural Rules

## Architecture & Source of Truth
- Full system design and threat model: `@docs/design.md`
- Active phase checklist and execution state: `@docs/roadmap.md`
- `GuestBootSpec` is the single source of truth passed to the guest VM at boot. Do not pass ad-hoc environment flags across `internal/driver`, `internal/hardening`, or `internal/agent`.
- Never inject `CLAUDE.md` or `AGENTS.md` into `/workspace`; inject boundary rules only into the guest's isolated home config directory.

## Build & Test Commands
- Build binary: `go build -o bin/agentbox ./cmd/agentbox`
- Run unit tests: `go test ./...`
- Note on macOS Cgo (`code-hex/vz`): binaries using `Virtualization.framework` must be signed with `com.apple.security.virtualization` (`codesign --entitlements entitlements.plist --force -s - bin/agentbox`) before running.

## Coding Guardrails
- Keep hypervisor-specific code strictly inside `internal/driver/` with build tags (`//go:build darwin`).
- Do not implement features belonging to future phases until the current phase checklist in `docs/roadmap.md` is verified and committed.
