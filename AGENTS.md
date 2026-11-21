# AgentBox — OpenCode Behavioral & Architectural Rules

## Architecture & Source of Truth
- Full system design and threat model: `@docs/design.md`
- Active phase checklist and execution state: `@docs/roadmap.md`
- User-facing CLI reference and feature status: `@README.md`
- `GuestBootSpec` is the single source of truth passed to the guest VM at boot. Do not pass ad-hoc environment flags across `internal/driver`, `internal/hardening`, or `internal/agent`.
- **Host Environment as Agent Toolchain Source of Truth:** During guest image provisioning (`guest/build_alpine.sh`), inspect the developer's host environment (`command -v claude`, `command -v opencode`) and install only the agents present on the host (matching the host version when possible; overrideable via `AGENTBOX_FORCE_AGENTS`). Skip installing agent binaries that are not present on the host.
- Never inject `CLAUDE.md` or `AGENTS.md` into `/workspace`; inject boundary rules only into the guest's isolated home config directory.

## Build & Test Commands
- Build & sign binary: `make build` (runs `go build -o bin/agentbox ./cmd/agentbox` and signs with `entitlements.plist`)
- Build guest Alpine kernel & initramfs: `make guest` (runs `./guest/build_alpine.sh`)
- Run unit & integration tests: `make test` (auto-signs test binaries via `scripts/sign_and_run.sh` for `Virtualization.framework`)
- Note on macOS Cgo (`code-hex/vz`): binaries and test binaries using `Virtualization.framework` must be signed with `com.apple.security.virtualization` (`codesign --entitlements entitlements.plist --force -s - <binary>`) before running.

## Documentation Sync & Hygiene
- Keep `@README.md`, `@docs/design.md`, and `@docs/roadmap.md` strictly synchronized as the project evolves:
  - `@docs/roadmap.md` is the single source of truth for the phase-by-phase development roadmap. When a phase item or feature is implemented, check it off in `@docs/roadmap.md` and update the high-level feature checkbox list (and any new CLI flags/usage) in `@README.md`.
  - When architectural contracts, CLI flags, or configuration schemas change, update `@docs/design.md` and `@README.md` in the same task.
  - Keep `@README.md` concise, human-friendly, and user-facing (introduction, high-level feature checkboxes, quickstart, user guide, and CLI flags); keep deep technical specifications and threat modeling in `@docs/design.md`.

## Coding Guardrails
- Implement one agreed feature at a time. Discuss new subsystems or architectural boundary changes before proceeding. Record future work by its goal, without prescribing a design that has not been agreed.
- Keep hypervisor-specific code strictly inside `internal/driver/` with build tags (`//go:build darwin`).
- Do not implement features belonging to future phases until the current phase checklist in `docs/roadmap.md` is verified and committed.
