<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Handoff: Cardinal Runtime 3.0 — T-17 user-namespace-aware init mounts

- **Task:** [`rootless-runtime-t17-init-mounts.md`](rootless-runtime-t17-init-mounts.md)
- **Status:** `Partial` (mount handling implemented and cross-built; Linux
  kernel behavior NOT RUN on this Windows host)
- **Date:** 2026-12-29
- **Branch:** `work/rootless-runtime-t17-init-mounts` (based on `54ad6d8` on
  the R4 branch)
- **Commit:** see the final commit on this branch (not merged, not pushed)
- **Agent / author:** Buffy

## What changed

| File | Change |
|---|---|
| `internal/initmount/plan.go` | Platform-neutral rootless mount/device plan: `proc`/required `sysfs`/required `devpts` newinstance (no `devtmpfs`), `/dev` tmpfs options/flags, six host pseudo-device binds, standard symlinks |
| `internal/initmount/plan_test.go` | Unit tests for rootless mount plan, `/dev` options/flags, device binds and symlinks |
| `internal/container/rootless_init_mounts.go` | Linux rootless `/dev` tmpfs + host pseudo-device bind mounts before `pivot_root`; rootless `proc`/`sysfs`/`devpts` mounts; symlink-safe `/dev` target validation |
| `internal/container/init.go` | Detects rootless init via handshake env; prepares rootless `/dev` before pivot; uses rootless mount path and direct-syscall device restrictions; rootful path unchanged |
| `internal/container/dev_restrictions.go` | Adds `ApplyRootlessDeviceRestrictions` with direct `syscall.Mount` for `/dev/shm` and `/dev/mqueue`; rootful `mount(8)` path unchanged |
| `internal/container/userns.go` | Adds `initInUserNamespace` (euid is 0 inside the namespace, so `IsRootless` cannot be used) |
| `internal/container/rootless_init_mounts_linux_test.go` | Linux tests for handshake env detection and `/dev` target validation; compiled, NOT RUN |
| `cmd/doctor.go` | Rootless detail now lists R2/R3/R5 as remaining blockers, not T-17 mounts |
| Docs | `runtime.md`, `security.md`, `en/ru usage.md`, `known-issues.md` (`T-17`), `plans/rootless-runtime-3.0.md` (R4/R7 status) |

## Why

T-17 recorded that `InitContainer` was rootful-only: `devtmpfs` cannot be
mounted in a non-initial user namespace, device nodes cannot be created with
`mknod` there, `devpts` needs `newinstance`, and device restrictions relied on
`mount(8)` from the container rootfs. The new rootless path builds a minimal
`/dev` from a tmpfs plus host pseudo-device bind mounts and uses direct
syscalls for mounts and restrictions while preserving the rootful sequence.

## Rootless init sequence (implemented)

1. `InitContainer` completes the user namespace gate and detects rootless
   init from `CARDINAL_USERNS_*` env.
2. Before `pivot_root`, `prepareRootlessDev` validates that rootfs `/dev` is a
   real directory (or creates it; symlink/non-directory fails closed), mounts
   a tmpfs (`mode=0755,size=1M,nosuid,noexec`) at `/dev`, creates target files
   and bind-mounts host `/dev/null`, `/dev/zero`, `/dev/full`, `/dev/random`,
   `/dev/urandom`, `/dev/tty` (each source must be a character device), creates
   `/dev/pts`, and adds symlinks `ptmx -> pts/ptmx`, `fd -> /proc/self/fd`,
   `stdin`/`stdout`/`stderr -> /proc/self/fd/{0,1,2}`.
3. After `pivot_root`, rootless mounts `proc` (required), `sysfs` (required;
   explicit error explaining kernel/netns ownership requirement), and `devpts`
   with `newinstance,ptmxmode=0666,mode=0620` (required). `devtmpfs` is never
   mounted and `PruneDevtmpfs` is not called.
4. Sysctls are checked against the existing allowlist; `/proc/sys` and `/sys`
   are remounted read-only fail-closed (rootless error names the user
   namespace).
5. `ApplyRootlessDeviceRestrictions` mounts `/dev/shm` (64 MiB tmpfs,
   `noexec,nosuid,nodev`; hardening failure aborts) and `/dev/mqueue`
   (`noexec,nosuid,nodev`; mount mandatory, hardening remount warns) using
   direct `syscall.Mount`, without `mount(8)`.
6. Capabilities, user switch, `no_new_privs`, readonly rootfs, seccomp and exec
   remain in their existing order.
7. Rootful init still uses the old mount loop, `devtmpfs` + `PruneDevtmpfs`,
   and `ApplyDeviceRestrictions` via `mount(8)`.

## Verification actually run

| Command | Result |
|---|---|
| `git checkout -b work/rootless-runtime-t17-init-mounts` | branch created from `54ad6d8` |
| `gofmt -l <changed Go files>` | no output, exit 0 |
| `go test ./internal/initmount ./internal/cgroupv2 ./internal/network/... -count=1` | all three packages `ok`, exit 0 (`initmount 0.632s`, `cgroupv2 0.634s`, `network 0.868s`) |
| `GOOS=linux GOARCH=amd64 go build ./...` | exit 0 |
| `GOOS=linux GOARCH=amd64 go vet ./...` | exit 0, no output |
| `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 (test files compile; binary not run) |
| `sh scripts/sync-docs-version.sh --check` | markers synchronized to 2.5.1, exit 0 |
| `python3 scripts/check-docs-links.py` | `checked 285 local links, all targets resolve`, exit 0 |
| `sh scripts/audit.sh` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings) |

## Verification not run

| Check | Reason | How to run it |
|---|---|---|
| `go test ./internal/container/... -count=1` | Windows host; package files are Linux-only (`matched no packages`) | Linux host |
| `go test ./internal/container -run 'TestInitInUserNamespace|TestPrepareRootlessDevDirectory' -count=1` | Windows host; tests are Linux-only | Linux host as normal user |
| Real rootless init mounts (`devtmpfs`-free `/dev`, host device binds, `sysfs`, `devpts newinstance`, `/proc/sys` and `/sys` read-only, direct `/dev/shm` and `/dev/mqueue`) | No Linux kernel/userns host | Linux host after R3/R5 prerequisites or an isolated init harness |
| Rootful mount regression | No Linux root host; rootful branch is cross-built only | Linux root E2E / existing lifecycle tests |
| Full rootless `cardinal run` | Still blocked by R2 ownership, R3 storage and R5 networking | After R2/R3/R5 |

## Remaining work

- **Linux verification of T-17:** test the rootless mount sequence on a real
  kernel; pay special attention to bind-mounting host pseudo-devices inside a
  userns, `sysfs` in a userns-owned netns (and fail-closed `--network host`),
  `devpts newinstance`, read-only bind remounts of `/proc/sys` and `/sys`, and
  direct tmpfs/mqueue mounts.
- **R2:** ownership translation (named-volume chown, writable layers, backups,
  `cp`, stats); still open for rootless images with non-root users.
- **R3:** rootless storage selection and FUSE supervision.
- **R5:** supervised rootless networking.
- **R6/R8:** lifecycle reconciliation and non-root Linux CI.

## Risks and drift

- T-17 code is cross-compiled only; **no rootless init mount was executed on a
  Linux kernel** in this workspace. Linux tests are compiled but NOT RUN.
- Rootless `/dev` depends on host `/dev/{null,zero,full,random,urandom,tty}`
  existing as character devices; a missing one fails the rootless start.
- `sysfs` mount in a userns may fail when the network namespace is not owned by
  that userns (for example `--network host`); current code fails closed with an
  explicit message rather than skipping `/sys`.
- Rootless named-volume ownership translation remains R2; rootless start is
  still blocked by R2/R3/R5.
- Updated known issues: `T-17` (partial).

## Next safe action

On a Linux host as a normal user, run:

```sh
go test ./internal/initmount ./internal/container -run 'TestInitInUserNamespace|TestPrepareRootlessDevDirectory|TestRootless' -count=1
```

Then verify the rootless init mount sequence in a real user namespace (for
example with a minimal rootfs and `--network none`) and record the exact output
in this handoff before moving to R2/R3/R5.
