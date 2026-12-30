<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Handoff: Cardinal Runtime 3.0 — Stage R0 (rootless audit)

- **Task:** [`rootless-runtime-r0.md`](rootless-runtime-r0.md)
- **Status:** `Partial` (audit and architecture complete; implementation not started)
- **Date:** 2026-12-29
- **Commit:** uncommitted worktree on branch `work/rootless-runtime-r0` (base `b2fa2b643c5d1084557df116f1a75ab88b4ccd84`)
- **Agent / author:** Buffy

## What changed

| File | Change |
|---|---|
| `docs/work/active/rootless-runtime-r0.md` | Task record with repository state, evidence, verification, open questions |
| `docs/plans/rootless-runtime-3.0.md` | Architecture plan (17 sections) and R1–R8 roadmap |
| `docs/work/active/rootless-runtime-r0-handoff.md` | This handoff |
| `docs/status/known-issues.md` | New `T-12`–`T-19` rootless findings; `D-12`, `D-13` drift entries; extended `T-10` |
| `docs/architecture/runtime.md` | Corrected rootless/cgroup sentences to match code |
| `docs/en/usage.md`, `docs/ru/usage.md` | Corrected rootless mode statements to reflect non-functional status |

No Go code, no runtime behavior changed.

## Why

Stage R0 is an audit and architecture stage. It establishes that rootless mode
is non-functional (`Partial`) and defines the verified design for R1–R8 in
[`rootless-runtime-3.0.md`](../../plans/rootless-runtime-3.0.md).

## Verification actually run

See the final audit report for exact command output recorded by the agent.
Commands executed on this Windows host:

| Command | Result |
|---|---|
| `git status --short --branch` | clean `main...origin/main` before branching |
| `git rev-parse HEAD` | `b2fa2b643c5d1084557df116f1a75ab88b4ccd84` |
| `git checkout -b work/rootless-runtime-r0` | branch created |
| `sh scripts/sync-docs-version.sh --check` | exit 0, markers synchronized to 2.5.1 |
| `python3 scripts/check-docs-links.py` | first run: exit 1, 2 missing links from `docs/en|ru/usage.md`; fixed to `../plans/...`; rerun: exit 0 |
| `sh scripts/audit.sh` | exit 0, `WARN: 2, FAIL: 0` (placeholder password in `docs/compose`, no fresh `coverage.out`) |

## Verification not run

| Check | Reason | How to run it |
|---|---|---|
| `go test ./... -count=1` | Windows host; Go toolchain download timed out; no Linux kernel | Linux host |
| `go vet ./...` | same | Linux host |
| Rootless runtime scenarios (test matrix 1–20) | Windows host; no Linux, no unprivileged user namespace | Linux host as non-root user |
| Rootful E2E | Windows host | `.github/workflows/e2e.yml` |
| `gofmt` | no Go files changed | n/a |

## Remaining work

- R1 — User Namespace Foundation: see roadmap in the plan.

## Risks and drift

- New findings recorded in [`known-issues.md`](../../status/known-issues.md):
  `T-12` (no user namespace/mapping), `T-13` (rootless cgroups),
  `T-14` (rootless storage), `T-15` (rootless networking/ports),
  `T-16` (doctor preflight), `T-17` (rootless init), `T-18` (no rootless
  tests/CI), `T-19` (`info`/docs overstatement), `D-12`, `D-13`.
- All runtime claims remain unverified on Linux.

## Next safe action

Start R1 in a new branch: implement user-namespace creation and UID/GID mapping
for unprivileged start (`internal/container/start.go` `buildUnshareCmd`,
`internal/container/rootless.go`), add a non-root Linux test for `alpine`
`--network none`, and keep rootful behavior unchanged.
