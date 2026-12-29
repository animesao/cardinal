<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Task: Cardinal Runtime 3.0 — Stage R1 user namespace foundation

- **Status:** `In progress` (implementation complete on branch; Linux runtime verification not run)
- **Owner:** Buffy (AI agent)
- **Started:** 2026-12-29
- **Branch / commit:** `work/rootless-runtime-r1-userns`, based on R0 `ffa9256e29a12ccb5893ef7e5a31d583cdeb82c1` (`work/rootless-runtime-r0`)
- **Related issue / plan:** [`docs/plans/rootless-runtime-3.0.md`](../../plans/rootless-runtime-3.0.md); known issues `T-12`–`T-20`

## Repository state at start

- Branch before work: `work/rootless-runtime-r0`, HEAD `ffa9256e29a12ccb5893ef7e5a31d583cdeb82c1` (R0 docs commit; exists locally, not pushed).
- `main` remained at `b2fa2b643c5d1084557df116f1a75ab88b4ccd84`; no merge, reset, clean or push.
- Working tree clean before creating the R1 branch.
- Host: Windows (`win32`), Git Bash. `go1.26.12 windows/amd64` works for unit tests and cross-build; no Linux kernel, WSL or Docker.

## Goal

Create a real user namespace for rootless container execution and map container
UID 0 to the invoking unprivileged host UID plus subordinate UID/GID ranges,
with a parent-child synchronization gate so container init cannot start work
before mappings are written and verified.

## Scope

- Add `--user` to the namespace launcher in the rootless path only.
- Build deterministic multi-range mapping plans from `/etc/subuid` and
  `/etc/subgid`; validate them fail-closed.
- Invoke `newuidmap`/`newgidmap` against the correct namespaced child PID with
  argument arrays; write `setgroups=deny` before `gid_map`; read back and verify.
- Gate container init on a pipe handshake and verify mapped identity inside the
  namespace.
- Roll back and reap on any mapping or handshake failure; remove the automatic
  rootless `sudo helper-mount` fallback.
- Replace presence-only mapping diagnostics with a real probe.
- Unit tests for mapping logic and Linux integration tests for real kernel
  mappings.

## Non-goals

- R2 UID/GID ownership translation for files, volumes, backups, exec, cp, stats.
- R3 rootless storage driver selection and FUSE supervision.
- R4 delegated cgroup v2.
- R5 supervised slirp4netns/pasta networking and rootless port forwarding.
- R6 lifecycle reconciliation, R7 full security verification, R8 rootless CI.
- Rewriting `InitContainer` for user namespaces (`T-17`); R1 only gates it.
- No change to rootful namespace arguments, capabilities, seccomp,
  `no_new_privs`, protected host paths, API/cluster tokens or archive checks.
- No new external Go dependency.

## Current behavior and evidence (verified at `ffa9256` before edits)

| Claim | Evidence (file, test, command) | Fact label |
|---|---|---|
| `buildUnshareCmd` created PID, mount, UTS, IPC and optional net namespaces only; no `--user`/`CLONE_NEWUSER` | `internal/container/start.go:432-445` | `Partial` (no user namespace) |
| `GetRootlessUIDMappings` returned a single `0:<uid>:1` mapping and had no call sites | `internal/container/rootless.go:240`; repo-wide search | `Planned` (dead code) |
| `newuidmap`/`newgidmap` and `/etc/subuid`/`/etc/subgid` were checked only by presence | `internal/container/rootless.go:23-88` | `Partial` (check only) |
| Rootless init had no mapping synchronization gate | `internal/container/init.go:322`, no env handshake | `Partial` |
| `InitContainer` mounts `devtmpfs` and requires `sysfs`, not user-namespace aware | `internal/container/init.go:390-430`; `T-17` | `Planned` (R1 out of scope) |
| Rootless storage could invoke `sudo helper-mount` automatically | `internal/container/storage.go` `DetectStorageDriver`, `MountOverlayWithFallback`; `T-14` | `Partial` (removed for rootless in R1) |
| Cgroup setup targets `/sys/fs/cgroup/cardinal` | `internal/container/cgroup.go`; `T-13` | `Partial` (R4) |
| Rootless doctor checks did not verify mappings | `cmd/doctor.go`, `internal/container/rootless.go`; `T-16` | `Partial` (replaced by probe in R1) |

## Constraints

- Security controls from root [`AGENTS.md`](../../../AGENTS.md) must not be
  weakened.
- Persisted JSON names, Docker-compatible response fields and 204/304
  semantics are contracts; no persisted field was changed in R1.
- Rootful execution path remains unchanged; rootless must never silently gain
  host-root privileges.
- Do not claim rootless runtime readiness after R1.
- Do not claim Linux kernel behavior from a Windows cross-build.

## Plan

1. Verify R0 commit/branch and create `work/rootless-runtime-r1-userns` — done.
2. Add pure mapping package `internal/userns` with deterministic plan
   generation, validation, formatting and readback verification — done; verify
   with `go test ./internal/userns -count=1` (passes on Windows).
3. Add Linux mapping application, setgroups policy, handshake, inside
   verification and probe in `internal/container/userns.go` — done; verify with
   `GOOS=linux go build ./...` and `GOOS=linux go vet ./...` (pass).
4. Integrate handshake into `start.go`/`init.go`; add `--user` rootless only;
   abort/reap on failure; remove rootless sudo helper fallback — done.
5. Update doctor diagnostics, architecture/security docs, usage/commands
   mirrors and known issues — done.
6. Add unit and Linux integration tests; run mapping unit tests; record Linux
   integration and container tests as NOT RUN on Windows — see Verification.
7. Commit on the R1 branch and write handoff — done.

## Verification

| Check | Command | Expected | Actual |
|---|---|---|---|
| Format | `gofmt -l <changed Go files>` | no output | no output, exit 0 |
| Mapping unit tests | `go test ./internal/userns -count=1` | pass | `ok cardinal/internal/userns 0.629s`, exit 0 |
| Linux cross-build | `GOOS=linux GOARCH=amd64 go build ./...` | pass | exit 0 |
| Linux vet | `GOOS=linux GOARCH=amd64 go vet ./...` | pass | exit 0 (no output) |
| Linux container test compile | `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | compiles | exit 0 |
| Network tests | `go test ./internal/network/... -count=1` | pass | `ok cardinal/internal/network 0.800s`, exit 0 |
| Container package tests | `go test ./internal/container/... -count=1` | pass on Linux | NOT RUN on Windows: `matched no packages`, exit 1 (all files `//go:build linux`) |
| Linux userns integration tests | `go test ./internal/container -run 'TestUserNamespace|TestProbeRootless' -count=1` | pass as non-root Linux user | NOT RUN: Windows host, no Linux/WSL/Docker |
| Rootful lifecycle E2E | `sudo env CARDINAL_E2E_IMAGE=alpine:latest go test ./internal/container -run TestContainerLifecycleE2E -count=1` | pass on Linux root host | NOT RUN: Windows host |
| Full rootless smoke | `cardinal run alpine --network none` as non-root | reaches user namespace stage; expected to fail later at R3/R4 | NOT RUN: Windows host; predicted blocker R4 cgroup setup (and T-17 init mounts if cgroups were bypassed) |
| Docs version | `sh scripts/sync-docs-version.sh --check` | synchronized | `Documentation version markers are synchronized to 2.5.1`, exit 0 |
| Docs links | `python3 scripts/check-docs-links.py` | pass | `checked 277 local links, all targets resolve`, exit 0 |
| Static audit | `sh scripts/audit.sh` | `FAIL: 0` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings: placeholder password in `docs/compose`, stale `coverage.out`) |

## Open questions

- Debian/Ubuntu `newgidmap` behavior with an already-`deny` setgroups policy
  and multi-range maps: expected no-op (newgidmap reads the policy and skips
  writing), but must be confirmed on Linux in `TestUserNamespaceMappingFlow`.
- Writing `deny` from the unprivileged parent to the child's
  `/proc/<pid>/setgroups`: standard rootless runtimes do this; confirm on the
  target Linux host in R1 integration tests.
- Whether the target kernel allows the full `/etc/subuid`/`/etc/subgid` extent
  count and whether `unshare --user` ordering works on the minimum supported
  util-linux version (R1 Linux run / R8 CI).
- `InitContainer` in a user namespace (`T-17`) remains blocked on `devtmpfs`,
  `sysfs`, `devpts` and `mount(8)` device restrictions — R2/R7.

## Done criteria

- [x] Rootless launcher adds user namespace (`--user`).
- [x] Mapping plan generated from configured subordinate ranges and validated.
- [x] Helpers invoked against the namespaced child PID with verification.
- [x] `setgroups` policy follows kernel ordering and is verified.
- [x] Init cannot proceed before mapping verification; failure aborts/reaps.
- [x] No automatic rootless `sudo helper-mount` fallback.
- [x] Mapping unit tests added and pass.
- [x] Linux integration tests added (NOT RUN on this Windows host).
- [ ] Linux runtime verification and full container smoke — blocked by host
      and by R3/R4/R5/T-17 prerequisites; do not claim readiness.
- [x] Security controls unchanged; rootful argv unchanged.
- [x] Remaining R2–R8 blockers documented.
- [x] Work record and handoff written; commit on R1 branch, `main` untouched.
