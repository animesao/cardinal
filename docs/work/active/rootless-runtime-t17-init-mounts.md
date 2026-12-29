<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Task: Cardinal Runtime 3.0 — T-17 user-namespace-aware init mounts

- **Status:** `In progress` (implementation and cross-build complete; Linux
  kernel execution NOT RUN on this Windows host)
- **Owner:** Buffy
- **Started:** 2026-12-29
- **Branch / commit:** `work/rootless-runtime-t17-init-mounts` (based on
  `54ad6d8` on the R4 branch; not merged)
- **Related issue / plan:** [`docs/plans/rootless-runtime-3.0.md`](../../plans/rootless-runtime-3.0.md)
  T-17 / R7; [`known-issues.md`](../../status/known-issues.md) `T-17`

## Goal

`InitContainer` handles mounts correctly inside an unprivileged user namespace:
minimal `/dev` without `devtmpfs`, required `sysfs`, `devpts` new instance,
fail-closed `/proc/sys` and `/sys` read-only handling, and direct-syscall
device restrictions instead of `mount(8)`. Rootful init keeps its existing
mount sequence.

## Scope

- Detect rootless init from the R1 user namespace handshake environment.
- Prepare a minimal `/dev` tmpfs before `pivot_root` with bind mounts of host
  pseudo-devices (`null`, `zero`, `full`, `random`, `urandom`, `tty`) and
  standard symlinks; reject a symlink/non-directory `/dev` target.
- Never mount or prune `devtmpfs` in rootless mode.
- Mount `proc`, required `sysfs` (explicit fail-closed error), and `devpts`
  with `newinstance,ptmxmode=0666,mode=0620` in rootless mode.
- Keep `/proc/sys` and `/sys` read-only remounts fail-closed.
- Apply rootless `/dev/shm` and `/dev/mqueue` restrictions with direct syscalls.
- Keep rootful mount sequence and `ApplyDeviceRestrictions` unchanged.
- Add platform-neutral mount plan (`internal/initmount`) with unit tests and
  Linux init tests (compiled, NOT RUN on Windows).

## Non-goals

- R2 ownership translation (named volumes, writable layers, backups, `cp`).
- R3 rootless storage, R5 rootless networking, R6 lifecycle reconciliation.
- Seccomp/capability changes or weakening any existing control.
- Rootful init rewrite.

## Current behavior and evidence

| Claim | Evidence (file, test, command) | Fact label |
|---|---|---|
| Rootless init is detected from `CARDINAL_USERNS_*` handshake env | `internal/container/userns.go` `initInUserNamespace`; `internal/container/rootless_init_mounts_linux_test.go` | `Implemented` (compiled only) |
| Minimal rootless `/dev` tmpfs, host pseudo-device binds and symlinks | `internal/container/rootless_init_mounts.go`, `internal/initmount/plan.go`; `go test ./internal/initmount -count=1` passed | `Implemented` (Linux runtime NOT RUN) |
| Rootless `proc`/`sysfs`/`devpts` plan has no `devtmpfs`; sysfs and devpts fail closed | `internal/initmount/plan.go`; `internal/container/rootless_init_mounts.go` `mountRootlessInitFilesystems` | `Implemented` (cross-built only) |
| Rootless `/dev/shm` and `/dev/mqueue` use direct syscalls | `internal/container/dev_restrictions.go` `ApplyRootlessDeviceRestrictions` | `Implemented` (cross-built only) |
| Rootful init mount sequence is unchanged | `internal/container/init.go` rootless branch guarded by `rootlessInit`; `ApplyDeviceRestrictions` still used for rootful | `Implemented` (cross-built only) |
| Rootless start still needs R2/R3/R5 | Ownership, storage and networking stages remain open | `Blocked` |

## Constraints

- Security controls from the root [`AGENTS.md`](../../../AGENTS.md) must not be
  weakened.
- Rootful mount sequence and error behavior must stay unchanged.
- No new external Go dependency; Linux syscalls stay in `internal/container`.
- Fail-closed `/sys`, `/proc/sys`, `/dev/shm`, `/dev/mqueue`.

## Plan

1. Add platform-neutral rootless mount/device plan and unit tests — verify with
   `go test ./internal/initmount -count=1`.
2. Implement rootless `/dev` preparation and mount plan in Linux init — verify
   with `GOOS=linux GOARCH=amd64 go build ./...` and `go vet ./...`.
3. Add direct-syscall rootless device restrictions and Linux tests — verify with
   Linux test compilation.
4. Update architecture, security, usage, known issues, plan, task record and
   handoff — verify docs gates.

## Verification

| Check | Command | Expected | Actual |
|---|---|---|---|
| Format | `gofmt -l <changed Go files>` | no output | no output, exit 0 |
| Unit tests | `go test ./internal/initmount ./internal/cgroupv2 ./internal/network/... -count=1` | pass | all three packages `ok`, exit 0 |
| Cross-build (Windows host) | `GOOS=linux GOARCH=amd64 go build ./...` | pass | exit 0 |
| Cross-vet | `GOOS=linux GOARCH=amd64 go vet ./...` | pass | exit 0, no output |
| Linux container tests compile | `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 | exit 0 (binary not run) |
| Linux container tests run | `go test ./internal/container/... -count=1` | pass | NOT RUN: Windows host, package Linux-only |
| Docs version | `sh scripts/sync-docs-version.sh --check` | synchronized | synchronized to 2.5.1, exit 0 |
| Docs links | `python3 scripts/check-docs-links.py` | all resolve | `checked 285 local links, all targets resolve`, exit 0 |
| Audit | `sh scripts/audit.sh` | `FAIL: 0` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings) |

## Open questions

- Linux kernel verification of userns bind mounts of host pseudo-devices,
  `sysfs` in a userns-owned netns, `devpts` newinstance, `/proc/sys` and `/sys`
  read-only bind remounts, and direct `tmpfs`/`mqueue` mounts — needed before
  calling T-17 runtime verified.
- Rootless `--network host` may not satisfy the kernel rule for mounting
  `sysfs` in a user namespace; current code fails closed with an explicit error.

## Done criteria

- [x] Behavior matches the goal in code and cross-builds (Linux runtime not yet
      executed).
- [x] Unit tests cover the rootless mount/device plan; Linux tests cover init
      detection and `/dev` target validation (compiled, NOT RUN on Windows).
- [x] Documentation and both language mirrors are updated if user-facing.
- [x] `known-issues.md` is updated (`T-17` partial).
- [x] Handoff records exact results, including checks not run.
