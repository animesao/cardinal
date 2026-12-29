<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Handoff: Cardinal Runtime 3.0 — Stage R4 delegated cgroup v2

- **Task:** [`rootless-runtime-r4-cgroups.md`](rootless-runtime-r4-cgroups.md)
- **Status:** `Partial` (implementation and cross-build complete; Linux
  delegated-kernel behavior NOT RUN on this Windows host)
- **Date:** 2026-12-29
- **Branch:** `work/rootless-runtime-r4-cgroups` (based on
  `a43e3a09fe2a9d2a8017988cd853786499553d01`)
- **Commit:** see the final commit on this branch (not merged, not pushed)
- **Agent / author:** Buffy

## What changed

| File | Change |
|---|---|
| `internal/cgroupv2/cgroup.go` | Pure cgroup v2 parsing/planning: `/proc/self/cgroup`, mount path join, safe child names, controller lists, required controllers, procs parsing, controller-enable plan |
| `internal/cgroupv2/cgroup_test.go` | Unit tests for parsing, path escape safety, controllers, required sets, procs and fail-closed plan decisions |
| `internal/container/cgroup_delegation.go` | Linux delegated-base validation, cached preparation, self-move to `cardinal-manager`, fail-closed controller enable, `<base>/cardinal/<id>` leaf setup and read-only doctor probe |
| `internal/container/cgroup.go` | Rootless branch calls delegated preparation/leaf setup; rootful branch keeps `/sys/fs/cgroup/cardinal` via shared `configureContainerCgroupLeaf` |
| `internal/container/start.go` | Early `prepareRootlessCgroup` in `startInternal` before `setupFilesystem`/`unshare` spawning; failure aborts start |
| `internal/container/rootless.go` | `CheckRootlessPrereqs` adds non-available delegated cgroup error |
| `internal/container/cgroup_delegation_linux_test.go` | Linux fake-cgroupfs tests for move/enable/cache, shared-cgroup rejection, missing controller, probe statuses, leaf limits/escape/occupied rejection, plus real delegated-kernel integration test (NOT RUN) |
| `cmd/doctor.go` | `rootless cgroup delegation` diagnostic row and updated container-userns detail |
| Docs | `runtime.md`, `security.md`, `en/ru usage.md`, `en/ru commands.md`, `known-issues.md` (`T-13`, `T-16`, `T-18`), `plans/rootless-runtime-3.0.md` R4 status |

## Why

R0 (`T-13`) showed that rootless starts target root-owned cgroup paths and fail
after the mapping gate. R4 implements delegated cgroup v2 setup on the caller's
own cgroup only, preserving fail-closed behavior and rootful layout.

## Review fixes (2026-12-29, after first R4 commit)

- `internal/cgroupv2/cgroup.go`: `PlanControllerEnable` now rejects a delegated
  cgroup that contains other processes even when requested controllers are
  already enabled; duplicate self entries are treated as only Cardinal.
- `internal/container/start.go`: rootless init stays blocked on the user
  namespace gate until the container cgroup leaf is configured and verified.
  `setupContainerCgroupResources` runs before `releaseUserns`;
  `setupContainerNetworkResources` still runs after the network handshake.
  `setupContainerResources` keeps the original rootful call order.
- `internal/container/cgroup.go` / `cgroup_delegation.go`:
  `configureContainerCgroupLeaf` moved back to `cgroup.go` beside rootful
  setup; the delegation file contains only delegation logic.
- Tests added: shared cgroup with enabled controllers, no-limits leaf
  behavior, leaf-only cleanup, duplicate-self planning.

## Delegation design (implemented)

1. Read `/proc/self/cgroup`, require the unified `0::/path` entry; reject hosts
   without cgroup v2. Join against `/sys/fs/cgroup` safely (escape attempts
   fail).
2. Check that the current cgroup base directory, `cgroup.procs` and
   `cgroup.subtree_control` are writable; otherwise fail with a delegation
   hint (`systemd-run --user --scope -p Delegate=yes -- cardinal ...` or a
   user service with `Delegate=yes`).
3. Required controllers: `pids` always (default `pids.max` 512); `memory` when
   `MemoryLimit > 0`; `cpu` when `CPUCount > 0`. Controllers must be present in
   base `cgroup.controllers`.
4. Plan: if any process other than Cardinal is in the base, abort without
   mutation even when controllers are already enabled. If controllers are
   already in base `cgroup.subtree_control`, keep the base as is. Otherwise
   the base must contain only Cardinal (or be empty); if it contains Cardinal,
   move Cardinal to `<base>/cardinal-manager` and verify the move before
   enabling controllers in `<base>/cgroup.subtree_control`.
5. Create `<base>/cardinal`, require required controllers in its
   `cgroup.controllers`, enable them in its `cgroup.subtree_control`, then
   create `<base>/cardinal/<id>` leaves. Leaf setup reuses fail-closed limit
   writes and PID attachment verification; existing leaves with processes are
   rejected without removing them.
6. `prepareRootlessCgroup` runs in `startInternal` before filesystem helpers or
   `unshare` are spawned, so helpers inherit the manager cgroup and do not
   block controller enabling. Prepared base/parent paths are cached per process
   because moving self changes `/proc/self/cgroup`. The container leaf is
   configured after user namespace mapping but before init is released from
   the user namespace gate, so init cannot fork outside the container cgroup.
7. `ProbeRootlessCgroupDelegation` is read-only and reports `not-rootless`,
   `available`, `unsupported`, `not-delegated`, `no-controllers` or `blocked`;
   `doctor` maps non-available to FAIL and `CheckRootlessPrereqs` includes the
   error.
8. Cleanup kills remaining processes and removes only the per-container leaf;
   `<base>/cardinal` and the manager cgroup are not removed. Rootful cleanup
   path is unchanged.

## Verification actually run

| Command | Result |
|---|---|
| `git checkout -b work/rootless-runtime-r4-cgroups a43e3a0` | branch created at R1/R0 base |
| `gofmt -l <changed Go files>` | no output, exit 0 |
| `go test ./internal/cgroupv2 ./internal/network/... -count=1` | `ok cardinal/internal/cgroupv2 0.619s`, `ok cardinal/internal/network 0.852s`, exit 0 |
| `GOOS=linux GOARCH=amd64 go build ./...` | exit 0 |
| `GOOS=linux GOARCH=amd64 go vet ./...` | exit 0, no output |
| `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 (test files compile; binary not run) |
| `sh scripts/sync-docs-version.sh --check` | `Documentation version markers are synchronized to 2.5.1`, exit 0 |
| `python3 scripts/check-docs-links.py` | `checked 281 local links, all targets resolve`, exit 0 |
| `sh scripts/audit.sh` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings: placeholder password in `docs/compose`, stale `coverage.out`) |
| Review re-run (2026-12-29): `gofmt -l <changed Go files>` | no output, exit 0 |
| Review re-run: `go test ./internal/cgroupv2 ./internal/network/... -count=1` | `ok cardinal/internal/cgroupv2 0.670s`, `ok cardinal/internal/network 0.883s`, exit 0 |
| Review re-run: `GOOS=linux GOARCH=amd64 go build ./...` / `go vet ./...` / `go test -c ./internal/container` | all exit 0; test binary compiled, NOT RUN |
| Review re-run: `sync-docs-version.sh --check` / `check-docs-links.py` / `audit.sh` | markers synchronized; 281 links resolve; `WARN: 2, FAIL: 0`, exit 0 |

## Verification not run

| Check | Reason | How to run it |
|---|---|---|
| `go test ./internal/container/... -count=1` | Windows host; package files are Linux-only (`matched no packages`) | Linux host |
| `go test ./internal/cgroupv2 -count=1` on Linux | Not run on Linux; passed on Windows only | Linux host |
| `go test ./internal/container -run 'TestPrepareRootlessCgroup\|TestProbeRootlessCgroup\|TestSetupRootlessContainerCgroup\|TestRootlessCgroupDelegatedIntegration' -count=1` | Windows host; fake-cgroupfs tests and kernel integration test are Linux-only | Linux host as normal user |
| Kernel delegated run under `systemd-run --user --scope -p Delegate=yes -- cardinal ...` | No Linux host | Linux host with cgroup v2 and systemd user session |
| Rootful cgroup start regression | No Linux root host; rootful branch is cross-built only | Linux root E2E / existing rootful tests |
| Full rootless `cardinal run` | Blocked by R3, R5 and T-17 regardless of R4 | After R3/R5/T-17 |

## Remaining work

- **Linux verification of R4:** run `go test ./internal/container -run
  'TestPrepareRootlessCgroup|TestProbeRootlessCgroup|TestSetupRootlessContainerCgroup|TestRootlessCgroupDelegatedIntegration' -count=1`
  under a delegated user scope; record exact output and fix kernel-specific
  issues (permission checks, subtree_control writes, manager move).
- **R3:** rootless storage selection and FUSE supervision; make VFS explicit
  opt-in; `T-14`.
- **R5:** supervised slirp4netns/pasta networking and fail-closed port
  forwarding; `T-15`.
- **R7/T-17:** user-namespace-aware init mounts.
- **R6/R8:** lifecycle reconciliation and non-root Linux CI job (`T-18`).

## Risks and drift

- R4 code is cross-compiled only; **no delegated cgroup logic executed on a
  Linux kernel** in this workspace. Fake-cgroupfs Linux tests are compiled but
  NOT RUN on Windows; do not claim R4 runtime verified until they run.
- Rootless remains non-functional: R3 storage, R5 networking and T-17 mounts
  still fail after cgroup setup succeeds.
- Early preparation mutates the Cardinal process's cgroup (enables controllers
  in the delegated base and keeps Cardinal in `cardinal-manager` for the
  process lifetime) even if a later start step fails; this is intentional and
  documented in `runtime.md`/`security.md`.
- Existing leaf cgroups with processes are rejected rather than adopted; stale
  empty leaves are reused. Cleanup does not remove the shared parent/manager.
- `/proc/self/cgroup` path is treated as the host cgroup path; nested cgroup
  namespaces are not translated via mountinfo and fail closed without
  writable delegation.
- Updated known issues: `T-13`, `T-16`, `T-18`.

## Next safe action

On a Linux host as a normal user with cgroup v2 and a delegated scope, run:

```sh
systemd-run --user --scope -p Delegate=yes -- \
  go test ./internal/cgroupv2 ./internal/network/... -count=1
systemd-run --user --scope -p Delegate=yes -- \
  go test ./internal/container -run 'TestPrepareRootlessCgroup|TestProbeRootlessCgroup|TestSetupRootlessContainerCgroup|TestRootlessCgroupDelegatedIntegration' -count=1
```

Record the exact output in this handoff before starting R3/R5 work.
