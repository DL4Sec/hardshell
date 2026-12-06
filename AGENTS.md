# HardShell — OpenCode Behavioral & Architectural Rules

## Architecture & Source of Truth
- Full system design and threat model: `@docs/design.md`
- Active phase checklist and execution state: `@docs/roadmap.md`
- User-facing CLI reference and feature status: `@README.md`
- `GuestBootSpec` is the single source of truth passed to the guest VM at boot. Do not pass ad-hoc environment flags across `internal/driver`, `internal/hardening`, or `internal/agent`.
- **Host Environment as Agent Toolchain Source of Truth:** During guest image provisioning (`guest/build_alpine.sh`), inspect the developer's host environment (`command -v claude`, `command -v opencode`) and install only the agents present on the host (matching the host version when possible; overrideable via `HARDSHELL_FORCE_AGENTS`). Skip installing agent binaries that are not present on the host.
- Never inject `CLAUDE.md` or `AGENTS.md` into `/workspace`; inject boundary rules only into the guest's isolated home config directory.

## Build & Test Commands
- Build & sign binary: `make build` (runs `go build -o bin/hardshell ./cmd/hardshell` and signs with `entitlements.plist`)
- Build guest Alpine kernel & initramfs: `make guest` (runs `./guest/build_alpine.sh`)
- Run unit & integration tests: `make test` (auto-signs test binaries via `scripts/sign_and_run.sh` for `Virtualization.framework`)
- Note on macOS Cgo (`code-hex/vz`): binaries and test binaries using `Virtualization.framework` must be signed with `com.apple.security.virtualization` (`codesign --entitlements entitlements.plist --force -s - <binary>`) before running.

## Documentation Sync & Hygiene
- Keep `@README.md`, `@docs/design.md`, and `@docs/roadmap.md` strictly synchronized as the project evolves:
  - `@docs/roadmap.md` is the product roadmap: one goal per phase and checkboxes for observable outcomes. Preserve completion status. A short, explicitly labeled possible approach is fine; defer technical design until work begins. Check off implemented items and update the README feature list.
  - When architectural contracts, CLI flags, or configuration schemas change, update `@docs/design.md` and `@README.md` in the same task.
  - Keep `@README.md` user-facing: setup, supported behavior, and usage. `@docs/design.md` describes the implemented architecture, data contracts, and threat model. Distinguish enforced controls, detection, guidance, and residual risk. A future mitigation in the threat model may have one explicitly unimplemented sentence; do not document proposed systems as current architecture.
  - Check design and README claims against the implementation and relevant tests when changing or reviewing behavior. Correct stale descriptions. If they disagree about a security boundary, public contract, or intended behavior, show the user the claim, the observed behavior, and the decision needed. Ask before changing the contract or accepting the divergence as intended.

## Commit Messages & Pull Requests
- Use Conventional Commits for commit subjects and pull request titles. Prefer `type(scope): short imperative summary`, such as `feat(release): add a one-line installer`, `fix(driver): handle VM startup failures`, or `docs(readme): clarify installation requirements`.
- When squash-merging, use the pull request title as the squash commit subject.

## Coding Guardrails
- Implement one agreed feature at a time. Discuss new subsystems or architectural boundary changes before proceeding. Record future work by its goal, without prescribing a design that has not been agreed.
- Keep hypervisor-specific code strictly inside `internal/driver/` with build tags (`//go:build darwin`).
- Do not implement features belonging to future phases until the current phase checklist in `docs/roadmap.md` is verified and committed.
