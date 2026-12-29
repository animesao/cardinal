<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Task: Cardinal Runtime 3.0 — Stage R4 delegated cgroup v2

- **Status:** `In progress` (implementation and cross-build complete; Linux
  delegated-kernel execution NOT RUN on this Windows host)
- **Owner:** Buffy
- **Started:** 2026-12-29
- **Branch / commit:** `work/rootless-runtime-r4-cgroups` (based on
  `a43e3a09fe2a9d2a8017988cd853786499553d01`; R4 commit is the tip of this
  branch, not merged)
- **Related issue / plan:** [`docs/plans/rootless-runtime-3.0.md`](../../plans/rootless-runtime-3.0.md)
  stage R4; [`known-issues.md`](../../status/known-issues.md) `T-13`, `T-16`,
  `T-18`

## Goal

A non-root Cardinal start prepares a per-container cgroup leaf under the
caller's delegated cgroup v2 base, with required controllers enabled and limits
verified, without modifying unrelated cgroups. Any missing cgroup v2,
controller, delegation permission, write or PID attachment aborts the start.
Rootful cgroup setup keeps using `/sys/fs/cgroup/cardinal/<id>` unchanged.

## Scope

- Discover the current cgroup v2 path from `/proc/self/cgroup`; reject legacy
  or non-cgroup v2 hosts.
- Validate delegation (writable directory, `cgroup.procs`,
  `cgroup.subtree_control`) before mutation.
- Require `pids` always; require `memory`/`cpu` only when limits are requested.
- Move the Cardinal process to `<base>/cardinal-manager` when the delegated
  base needs controllers enabled and contains only Cardinal; fail closed when
  other processes share the base.
- Create and configure `<base>/cardinal/<id>` leaves; verify limits and PID
  attachment; remove only the container leaf on cleanup.
- Prepare the delegated base before spawning `unshare`/helpers in
  `startInternal`; configure the container leaf before releasing rootless init
  from the user namespace gate.
- Report delegated readiness in `cardinal doctor` and `CheckRootlessPrereqs`.
- Add pure unit tests (`internal/cgroupv2`) and Linux tests with fake cgroupfs
  plus one delegated-kernel integration test (NOT RUN on Windows).

## Non-goals

- Rootless storage selection (R3), rootless networking (R5), userns-aware init
  mounts (R7/T-17), lifecycle reconciliation (R6), CI job (R8).
- Cgroup namespaces, cgroup v1, systemd D-Bus APIs, or modifying unrelated
  cgroups.
- Changing rootful cgroup layout/behavior or adding external dependencies.

## Current behavior and evidence

| Claim | Evidence (file, test, command) | Fact label |
|---|---|---|
| Rootful setup stays on `/sys/fs/cgroup/cardinal/<id>` with the same checks | `internal/container/cgroup.go` `setupContainerCgroup` rootful branch; shared leaf helper `configureContainerCgroupLeaf` | `Implemented` (cross-built only) |
| Rootless discovery and fail-closed planning are pure and unit-tested | `internal/cgroupv2/cgroup.go`, `internal/cgroupv2/cgroup_test.go`; `go test ./internal/cgroupv2 -count=1` passed; shared cgroup rejected with and without enabled controllers | `Implemented` |
| Delegated base validation, self-move, controller enable and leaves are implemented | `internal/container/cgroup_delegation.go`; `internal/container/cgroup.go` rootless branch; Linux tests compile with `GOOS=linux go test -c ./internal/container` | `Implemented` (Linux runtime NOT RUN) |
| Delegated preparation runs before `unshare`/helpers spawn and leaf setup before init release | `internal/container/start.go` `startInternal`; `setupContainerCgroupResources` before `releaseUserns`, `setupContainerNetworkResources` after network handshake | `Implemented` (cross-built only) |
| `doctor` and prerequisites report delegated readiness | `cmd/doctor.go` `checkRootlessCgroup`; `internal/container/rootless.go` `CheckRootlessPrereqs` | `Implemented` (cross-built only) |
| Full rootless start remains blocked | R3 storage, R5 networking, T-17 init mounts remain unimplemented | `Blocked` |

## Constraints

- Security controls from the root [`AGENTS.md`](../../../AGENTS.md) must not be
  weakened.
- Rootful path must remain compatible and unchanged in layout, limit writes,
  verification and cleanup.
- Never write to unrelated cgroups; never add privileged/sudo helpers; no new
  external Go dependency.
- Persisted JSON names and Docker-compatible API fields are contracts (container
  cgroup path persistence unchanged).

## Plan

1. Add pure cgroup v2 parsing/planning package — verify with
   `go test ./internal/cgroupv2 -count=1`.
2. Implement Linux delegation discovery, base preparation and leaf setup —
   verify with `GOOS=linux GOARCH=amd64 go build ./...` and
   `GOOS=linux GOARCH=amd64 go vet ./...`.
3. Integrate early preparation and diagnostics — verify with Linux test
   compilation and `gofmt -l`.
4. Update architecture, usage, commands, known issues, plan and handoff — verify
   with `sh scripts/sync-docs-version.sh --check`,
   `python3 scripts/check-docs-links.py` and `sh scripts/audit.sh`.

## Verification

| Check | Command | Expected | Actual |
|---|---|---|---|
| Format | `gofmt -l <changed Go files>` | no output | no output, exit 0 |
| Unit tests | `go test ./internal/cgroupv2 ./internal/network/... -count=1` | pass | both packages `ok`, exit 0 (re-run after review fixes) |
| Cross-build (Windows host) | `GOOS=linux GOARCH=amd64 go build ./...` | pass | exit 0 |
| Cross-vet | `GOOS=linux GOARCH=amd64 go vet ./...` | pass | exit 0, no output |
| Linux container tests compile | `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 | exit 0 (binary not run) |
| Linux container tests run | `go test ./internal/container/... -count=1` | pass | NOT RUN: Windows host, package Linux-only (`matched no packages`) |
| Docs version | `sh scripts/sync-docs-version.sh --check` | synchronized | `Documentation version markers are synchronized to 2.5.1`, exit 0 |
| Docs links | `python3 scripts/check-docs-links.py` | all resolve | `checked 281 local links, all targets resolve`, exit 0 |
| Audit | `sh scripts/audit.sh` | `FAIL: 0` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings) |

## Review fixes (2026-12-29)

- Shared delegated cgroup is rejected even when controllers are already
  enabled (`PlanControllerEnable`); probe reports `blocked`.
- Rootless start no longer releases init before cgroup leaf setup. The leaf
  is configured while init is blocked on the user namespace gate; network
  setup still runs after the network handshake. Rootful call order is
  unchanged.
- `configureContainerCgroupLeaf` moved back to `cgroup.go` next to the
  rootful setup; `internal/container/cgroup_delegation.go` keeps only
  delegation logic. Rootful setup diff is limited to calling the shared leaf
  helper.
- Added tests for shared-enabled cgroup, no-limits leaf, leaf-only cleanup and
  duplicate-self planning.

## Open questions

- Linux kernel behavior of delegated controller enable after self-move and
  `systemd-run --user --scope -p Delegate=yes` integration — owner: next Linux
  session; needed before claiming R4 runtime verified.
- Whether cgroup namespace path translation via `/proc/self/mountinfo` is needed
  for nested rootless environments — defer until a concrete use case; current
  code fails closed without delegation.

## Done criteria

- [x] Behavior matches the goal in code and cross-builds (Linux runtime not yet
      executed).
- [x] Unit tests cover pure planning; Linux tests cover delegation flow and
      fail-closed cases (compiled, NOT RUN on Windows).
- [x] Documentation and both language mirrors are updated if user-facing.
- [x] `known-issues.md` is updated for newly found or fixed drift.
- [x] Handoff records exact results, including failures.
