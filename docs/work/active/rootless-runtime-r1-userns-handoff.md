<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Handoff: Cardinal Runtime 3.0 — Stage R1 user namespace foundation

- **Task:** [`rootless-runtime-r1-userns.md`](rootless-runtime-r1-userns.md)
- **Status:** `Partial` (mapping foundation implemented and cross-built; Linux
  kernel behavior and full container start NOT RUN on this Windows host)
- **Date:** 2026-12-29
- **Branch:** `work/rootless-runtime-r1-userns` (based on R0 `ffa9256`)
- **Commit:** see final commit on this branch (not merged, not pushed)
- **Agent / author:** Buffy

## What changed

| File | Change |
|---|---|
| `internal/userns/map.go` | Pure mapping package: parse/validate `/etc/subuid`/`subgid`, deterministic multi-range plan, formatting, helper args, readback parse/verify |
| `internal/userns/map_test.go` | Unit tests for parsing, validation, overflow, overlaps, duplicates, determinism, formatting, readback |
| `internal/container/userns.go` | Linux mapping application via `newuidmap`/`newgidmap`, `setgroups=deny` before `gid_map`, readback verification, init gate, inside verification, real mapping probe |
| `internal/container/userns_linux_test.go` | Non-root Linux integration tests (flow, mapping failure abort, probe no-leak, no host-root mapping); NOT RUN on this host |
| `internal/container/start.go` | Rootless `--user`, mapping plan before filesystem setup, combined handshake pipes/env, map/verify before release, abort/reap on failure; rootful argv unchanged |
| `internal/container/init.go` | Calls `waitForUserNamespaceSetup()` before loading state; no-op in rootful mode |
| `internal/container/rootless.go` | `CheckRootlessPrereqs` uses real probe; `GetRootlessUIDMappings` returns validated plan format |
| `internal/container/storage.go` | Removed automatic rootless `sudo helper-mount` fallback selection/invocation |
| `cmd/doctor.go` | Reports mapping probe outcome categories and rootless helper warning |
| Docs | `runtime.md`, `security.md`, `en/ru usage.md`, `en/ru commands.md`, `known-issues.md` (`T-12`, `T-14`, `T-16`, `T-18`, `T-19`, new `T-20`) |

## Why

R0 (`T-12`) established that the rootless start path never created a user
namespace or ID maps. R1 implements the namespace bootstrap and mapping
handshake without touching rootful argv, security controls or persisted state.
The handshake prevents the init process from doing privileged setup before
`uid_map`/`gid_map` are written and verified.

## Startup and mapping handshake (implemented)

1. Parent (unprivileged) loads and validates `/etc/subuid`/`/etc/subgid` before
   filesystem setup. Container ID 0 maps to its host UID/GID; container IDs
   start at 1 over subordinate ranges sorted by host start.
2. `buildUnshareCmd` adds `--user` only when `IsRootless()`. The launcher is
   `unshare --user --fork --pid --mount --uts --ipc --kill-child [--net] ...`.
3. Parent passes two pipes as inherited FDs (`ready`/`go`), plus the network
   handshake pipes when needed, and sets `CARDINAL_USERNS_*` environment keys
   with a sanitized environment.
4. Init child (`InitContainer`) writes `ready`, then blocks reading `go`.
5. Parent resolves the namespaced child PID via `resolveChildPID` (direct child
   of `unshare`, never the launcher PID), verifies it is in a different user
   namespace, runs `newuidmap <childPID> ...` and `newgidmap <childPID> ...`,
   and verifies readback maps and `setgroups=deny`.
6. Parent writes `go`; child verifies inside the namespace that UID/GID are 0,
   container 0 maps to the expected non-root host ID, no host 0 mapping exists,
   and setgroups is `deny`, then continues.
7. Any failure writes `abort`/closes the pipe, aborts and kills/reaps the
   `unshare` tree; the workload never starts.

## Verification actually run

| Command | Result |
|---|---|
| `git status --short --branch`; `git rev-parse HEAD`; `git cat-file -e ffa9256^{commit}` | on `work/rootless-runtime-r0`, HEAD `ffa9256e29a12ccb5893ef7e5a31d583cdeb82c1`, commit exists; clean tree |
| `git checkout -b work/rootless-runtime-r1-userns ffa9256` | branch created |
| `gofmt -l <changed Go files>` | no output, exit 0 |
| `go test ./internal/userns -count=1` | `ok cardinal/internal/userns 0.629s`, exit 0 |
| `GOOS=linux GOARCH=amd64 go build ./...` | exit 0 |
| `GOOS=linux GOARCH=amd64 go vet ./...` | exit 0, no output |
| `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 (test files compile; binary not run) |
| `go test ./internal/network/... -count=1` | `ok cardinal/internal/network 0.800s`, exit 0 |
| `go test ./internal/container/... -count=1` | NOT RUN on Windows: `matched no packages`, exit 1 (all files `//go:build linux`) |
| `sh scripts/sync-docs-version.sh --check` | `Documentation version markers are synchronized to 2.5.1`, exit 0 |
| `python3 scripts/check-docs-links.py` | `checked 277 local links, all targets resolve`, exit 0 |
| `sh scripts/audit.sh` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings: placeholder password in `docs/compose`, stale `coverage.out`) |

## Verification not run

| Check | Reason | How to run it |
|---|---|---|
| `go test ./internal/container/... -count=1` | Windows host; package is Linux-only | Linux host |
| `go test ./internal/container -run 'TestUserNamespace|TestProbeRootless' -count=1` | Windows host; needs Linux kernel and non-root user with subordinate IDs | Linux host as normal user |
| `go test ./internal/container -run TestContainerLifecycleE2E -count=1` | Windows host; needs Linux root | `.github/workflows/e2e.yml` or `sudo env CARDINAL_E2E_IMAGE=alpine:latest ...` |
| `cardinal run alpine --network none` as non-root | Windows host; R1 handshake untested on kernel | Linux host with `uidmap`, `/etc/subuid`, `/etc/subgid` |
| Rootful startup before/after comparison | No Linux host | Linux root E2E / compare argv: rootful `buildUnshareCmd` output unchanged |
| `go test ./internal/userns -race` | Not run on Windows | Linux/time permitting |

## Remaining work

- **R1 follow-up on Linux:** run integration tests and confirm parent
  `setgroups=deny` write, newgidmap behavior with pre-existing deny, `unshare
  --user` ordering and readback semantics. Fix any kernel-specific issue before
  claiming R1 runtime implementation verified.
- **R2:** ownership translation for files/volumes/backups/cp/stats; ensure
  non-root image users work; test supplementary-group limitations (`T-20`).
- **R3:** rootless storage driver selection and FUSE supervision; make VFS
  opt-in; verify privileged helper removal; `T-14`.
- **R4:** delegated cgroup v2; today a non-root start fails at
  `/sys/fs/cgroup/cardinal` after releasing the mapping gate (`T-13`).
- **R5:** supervised slirp4netns with hostfwd; wire/reject pasta; fail start on
  port-forward failure (`T-15`).
- **R7/T-17:** user-namespace-aware init mounts (`devtmpfs`, `sysfs`, `devpts`,
  `mqueue`, `mount(8)` device restrictions) — full rootless smoke is expected
  to fail there after R4 if cgroups were resolved first.
- **R6/R8:** lifecycle reconciliation and non-root Linux CI job (`T-18`).

## Risks and drift

- R1 code is cross-compiled only; **no kernel mapping was executed** in this
  workspace. Rootless is still `Partial` and not usable: `cardinal run` will
  fail at R3/R4 prerequisites and `InitContainer` is not userns-aware (`T-17`).
- `setgroups(2)` is permanently denied in rootless namespaces (`T-20`).
- `newuidmap`/`newgidmap` are privileged helpers; they are given only
  validated subordinate ranges via argv arrays and a reduced environment.
- `T-14` auto-sudo fallback was removed early (security requirement in R1);
  VFS fallback remains unsupervised until R3.
- Updated known issues: `T-12`, `T-14`, `T-16`, `T-18`, `T-19`, new `T-20`.

## Next safe action

On a Linux host as a normal user with subordinate IDs and `uidmap` installed,
run:

```sh
go test ./internal/userns -count=1
go test ./internal/container -run 'TestUserNamespace|TestProbeRootless' -count=1
```

Record the exact output in this handoff before starting R2/R4 work.
