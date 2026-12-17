<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Cardinal: comprehensive hardening and reliability plan

**Created:** 2026-12-17 · **Branch:** `arena/6b17a562-cardinal` · **Baseline:** `763f1ebc75100c730aac4c1202e6b048fc7a6516`

This is the persistent task list requested by the maintainer. Treat it as the continuation point across sessions. Work top-to-bottom where dependencies allow; close each item only with code/test or documentation evidence. Do not claim completion of kernel/runtime checks unless actually run on a suitable Linux host.

## Scope and definition of done

Improve the project's host isolation, state consistency, crash recovery, operational safety, auditability, and documentation accuracy. Preserve CLI/API compatibility unless a deliberate migration is documented. Security controls must fail closed; do not weaken them to make tests pass.

## Tasks

### A. Establish trustworthy baseline — In progress
- [x] Record current branch, base commit, and clean worktree.
- [x] Run static audit, local documentation-link check, version check, and Nexa structural check.
- [ ] Run `go test ./... -count=1`, `go test -race ./...`, `go vet ./...`, and `golangci-lint run ./...` on a host with the pinned Go toolchain.
- [ ] Run privileged Linux E2E and validate release/signature workflow in CI.

### B. Fix documentation/version drift — In progress
- [x] Extend version-marker synchronization/checking to README files with version markers, including `docs/README.md` and contrib READMEs.
- [x] Refresh `docs/status/known-issues.md` audit date/branch and clarify that resolved entries are historical; close the README-marker gap with evidence.
- [x] Ensure `docs/AUDIT.md` clearly separates historical output from current audit findings and records the latest local audit with its environment limitation.

### C. Host isolation and container security — Open, highest priority
- [ ] Audit default UID/GID, user namespace behavior, capability bounding/effective sets, seccomp, no-new-privileges, device policy, mounts, and error paths as one launch sequence.
- [x] Make the host-root implications of default UID 0 prominent in both language running/command guides and add a WARN diagnostic to `doctor`/`security check`.
- [ ] Design and test user-namespace support (or explicitly document the supported threat model and limitations if it cannot safely be implemented in scope).
- [x] Verify dangerous capability policy entries, including `SYS_MODULE`, and remove the false-positive audit ambiguity; tests now include SYS_MODULE aliases and audit checks the canonical policy map. Go tests remain unrun.
- [x] Correct security architecture documentation that incorrectly described `/proc/sys` and `/sys` read-only remount failures as best-effort; init returns an error on failure.
- [ ] Run negative tests for kernel feature/setup failures and ensure protected controls fail closed.

### D. State concurrency and lifecycle — Open
- [x] Add per-container advisory locking plus optimistic revision checks to `Save`/`DeleteState`, so stale state writes/deletes fail instead of silently replacing newer JSON.
- [x] Add stale-writer regression tests; move Remove's persisted-state conflict check before destructive cleanup, and document that conflict detection is not transaction-wide lifecycle serialization.
- [~] Source-scan confirms container JSON writes currently route through `Container.Save`; run Go tests/race detector and review all callers' conflict-error handling.
- [ ] Design transaction-wide locking/rollback or reconciliation for external lifecycle side effects; review prune/start/pull/remove lock ordering.

### E. Crash recovery and durable orchestration — Open
- [ ] Implement/review reconciliation of persisted cluster/service/function records against actual container state.
- [ ] Add crash/failure injection around container creation, record persistence, backup and restore.
- [ ] Make recovery idempotent and verify no orphaned or duplicated resources after restart.

### F. Storage accounting and garbage collection — In progress
- [x] Make content-addressed layer cache population serialized and atomic; verify copied bytes still match their digest.
- [x] Add tests for concurrent cache population, repair from an intact source, and falling back to an image-local layer if the cache copy is corrupt (not run: Go unavailable).
- [ ] Trace image/layer references and concurrent pull/run/remove behavior.
- [ ] Implement safe layer-cache accounting and garbage collection, protected against active references and concurrent operations.
- [ ] Ensure `system df` reports the relevant storage and test reclaimable-space estimates.

### G. API, network and compatibility contracts — Open
- [ ] Verify Docker API version negotiation and route-prefix behavior with supported clients; document exact compatibility subset.
- [ ] Review DNS parser, UDP/TCP behavior, A/AAAA responses, bounds, and concurrency; document supported resolver behavior.
- [ ] Review API transport defaults and document/enforce TLS expectations for non-loopback listeners.

### H. Backup/restore correctness — Open
- [ ] Exercise encrypted and unencrypted backup/restore end-to-end through the CLI.
- [ ] Test malformed, truncated, oversized, legacy, multi-chunk, and interrupted archives; verify integrity checks happen before extraction/overwrite.
- [ ] Verify atomicity, permissions, ownership, and recovery behavior on restore failure.

### I. CI/release and supply chain — In progress
- [x] React to PR CI `govulncheck` findings on Go 1.26.11 by advancing `go.mod`, workflows, installers, and package builds to Go 1.26.12; update pinned Linux archive SHA-256 values from independently matching GitHub mirrors.
- [ ] Re-run `govulncheck` on Go 1.26.12 and inspect full advisory output; this change is not considered resolved until the scan passes or findings are triaged.
- [ ] Run the pinned toolchain and release gates; inspect action permissions/pins, artifact checksums/signatures, SBOM attachment, and installer verification.
- [ ] Make coverage reproducible in CI and publish useful package-level coverage; distinguish freshness warnings from real regressions.
- [ ] Keep secrets scanning and static audit aligned with actual policy rather than brittle string checks.

### J. Final documentation and handoff — Open
- [ ] Update English/Russian docs and architecture/known-issues records for every behavior changed.
- [ ] Record exact verification commands, results, environment limitations, and remaining accepted risks.
- [ ] Re-run audit, links, version checks, Go tests, lint/vet, and appropriate Linux E2E; leave no unexplained warnings.

## Current verified baseline

- `bash scripts/audit.sh`: exit 0; WARN 3, FAIL 0 after correcting the `SYS_MODULE` check (Go unavailable; includes the skipped module tidy warning).
- `python3 scripts/check-docs-links.py`: 266 local links resolved.
- `sh scripts/sync-docs-version.sh --check`: Markdown and marked README version blocks synchronized to 2.5.1.
- `python3 contrib/nexa/check.py`: structural checks pass; Nix build/upstream validation not performed.
- Go tests, vet, lint and runtime E2E were not run: `go` is not installed in this environment.
