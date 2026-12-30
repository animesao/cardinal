<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Task: Cardinal Runtime 3.0 — Stage R0 rootless audit

- **Status:** `In progress` (audit complete; handoff in `rootless-runtime-r0-handoff.md`)
- **Owner:** Buffy (AI agent)
- **Started:** 2026-12-29
- **Branch / commit:** `work/rootless-runtime-r0`, based on `main@b2fa2b643c5d1084557df116f1a75ab88b4ccd84`
- **Related issue / plan:** [`docs/plans/rootless-runtime-3.0.md`](../../plans/rootless-runtime-3.0.md)

## Repository state at start

- Branch: `main`, clean working tree (`git status --short --branch` → `## main...origin/main`).
- HEAD: `b2fa2b643c5d1084557df116f1a75ab88b4ccd84`, equal to the expected baseline.
- `VERSION`: `2.5.1`.
- Host: Windows (`win32`), Git Bash. No Linux kernel, no root, no container runtime.

## Goal

Produce a source-backed audit of the current rootless implementation and a verified
architecture for Stages R1–R8 of Cardinal Runtime 3.0. The central question: can an
unprivileged Linux user reliably run isolated containers through Cardinal without
running the Cardinal process as root?

## Scope

- Trace the actual rootless execution path through the code (user namespaces,
  init, cgroups, storage, networking, lifecycle, diagnostics).
- Compare documentation claims against code.
- Design UID/GID mapping, cgroup delegation, storage selection, network backend,
  lifecycle cleanup, security model, compatibility model, test matrix and CI.
- Record new confirmed findings in `docs/status/known-issues.md`.
- Correct documentation that currently misstates rootless support.

## Non-goals

- No implementation of Runtime 3.0 in this stage.
- No change to namespace init, cgroup hierarchy, capabilities, seccomp, network
  isolation or storage drivers.
- No security control weakened to make rootless appear to work.
- No new user-facing feature advertised as supported.

## Current behavior and evidence

| Claim | Evidence (file, test, command) | Fact label |
|---|---|---|
| Rootless mode is detected by `os.Geteuid() != 0` | `internal/container/rootless.go:17` | `Implemented` |
| `buildUnshareCmd` creates PID, mount, UTS, IPC and optional net namespaces only; no `--user`, no `CLONE_NEWUSER` | `internal/container/start.go:434-445` | `Partial` (no user namespace) |
| `GetRootlessUIDMappings` returns a single `0:<uid>:1` mapping and has **zero call sites** | `internal/container/rootless.go:240`; repo-wide grep found only the definition | `Planned` (dead code) |
| `newuidmap`/`newgidmap` and `/etc/subuid`/`/etc/subgid` are only checked for presence; they are never invoked | `internal/container/rootless.go:41-88`; grep for `newuidmap` shows only diagnostics strings | `Partial` (check only) |
| Rootless cgroups write to `/sys/fs/cgroup/cardinal`; no delegation discovery | `internal/container/cgroup.go` (`cgroupRoot`, `setupContainerCgroup`) | `Partial` (rootful only) |
| Cgroup setup is fail-closed at start | `internal/container/start.go` `setupContainerResources`, `internal/container/cgroup.go` `setupContainerCgroup` | `Implemented` |
| Rootless default bridge network calls `slirp4netns ... CombinedOutput()` and allocates a 10.0.2.x IP from the rootful pool | `internal/container/rootless.go:131`, `internal/container/start.go:616-630` | `Partial` (unvalidated; blocks) |
| `pasta` is detected but not attached | `internal/container/rootless.go:102`, `rootless.go` switch in `SetupRootlessNetwork` | `Partial` (`T-10`) |
| Rootless port forwarding uses `rootlessctl` or `socat`; failures are logged as warnings during start | `internal/container/rootless.go` `RootlessPortForward`, `internal/container/start.go:625-630` | `Partial` |
| Storage: `DetectStorageDriver` picks fuse-overlayfs, else `helper` when `sudo` exists, else VFS; fallback tries native mount, fuse, sudo helper, VFS | `internal/container/storage.go:41-121`, `internal/container/helper.go:76-92` | `Partial` |
| Rootless user-defined bridge networks are rejected at start | `internal/container/start.go:122` | `Implemented` (fail-closed) |
| `cardinal doctor` rootless checks inspect binaries and `/etc/subuid` lines only | `cmd/doctor.go:201-218`, `internal/container/rootless.go:23-88` | `Partial` |
| No test exercises rootless execution; the only lifecycle e2e requires root | `internal/container/lifecycle_e2e_test.go:11-13`; grep for `Test.*Rootless` returns 0 matches | `Unknown` (untested) |
| Docs claim rootless support works with `newuidmap`/`newgidmap` | `docs/en/usage.md:1190-1193`, `docs/ru/usage.md:1213-1216` | Contradicted by code |
| Docs claim user namespaces are used by the rootless path | `docs/architecture/runtime.md` "Namespaces and cgroups" | Contradicted by code |

## Key finding

For a non-root user, `cardinal run` cannot complete today:

1. `unshare --fork --pid --mount ...` needs `CAP_SYS_ADMIN` in the caller's user
   namespace. Without `--user`/`CLONE_NEWUSER`, the unprivileged `unshare` fails.
2. If `unshare` were bypassed, `setupContainerCgroup` tries to create
   `/sys/fs/cgroup/cardinal/<id>` and fails closed with EACCES.
3. `SetupRootlessNetwork` uses `CombinedOutput()` on a long-running helper and
   would block, and it assumes a tap/IPv4 model (`eth0`) the init does not use
   for slirp.
4. No UID/GID mapping is ever written to `/proc/<pid>/uid_map` or `gid_map`.

Rootless mode is therefore **not working**. It is a collection of partial helpers.

## Constraints

- Security controls from root `AGENTS.md` remain unchanged: seccomp default
  profile, `no_new_privs`, capability/bounding drops, bind-mount blocklist,
  API token, cluster token, archive path checks.
- Persisted JSON field names, Docker-compatible fields and 204/304 semantics
  stay unchanged.
- Rootful behavior and existing E2E tests must keep working.
- Documentation must not advertise unimplemented rootless functionality.

## Plan

1. Inspect repository state and required documents — done.
2. Read rootless execution path (`rootless.go`, `start.go`, `init.go`, `cgroup.go`,
   `storage.go`, `overlay.go`, `helper.go`, `port_mgr.go`, `network/*`,
   `doctor.go`) — done.
3. Write the architecture plan — `docs/plans/rootless-runtime-3.0.md`.
4. Record findings in `docs/status/known-issues.md` — done.
5. Correct misleading rootless statements in architecture and user docs — done.
6. Run documentation gates; record results in the handoff.

## Verification

| Check | Command | Expected | Actual |
|---|---|---|---|
| Branch base | `git rev-parse HEAD` | `b2fa2b64...` | `b2fa2b643c5d1084557df116f1a75ab88b4ccd84` |
| Docs version markers | `sh scripts/sync-docs-version.sh --check` | synchronized | see handoff |
| Docs links | `python3 scripts/check-docs-links.py` | pass | see handoff |
| Static audit | `sh scripts/audit.sh` | `FAIL: 0` | see handoff |
| Go build/tests | Linux host | pass | not run (Windows host, no Linux runtime) |

## Open questions

- Debian/Ubuntu `newuidmap` behavior and `setgroups` policy for multi-ID maps —
  verify on Linux in R1.
- Kernel version support for unprivileged OverlayFS with `userxattr` on target
  distros — verify in R3.
- Availability of `slirp4netns --api-socket` on the minimum supported distro —
  verify in R5.
- Whether systemd user session delegation is guaranteed in installer-managed
  deployments — verify in R4.

## Done criteria

- [x] Rootless execution path traced with file evidence.
- [x] Existing documentation claims compared against code.
- [x] Every major finding recorded in `known-issues.md` or the plan.
- [x] UID/GID mapping model and cgroup delegation model explicit.
- [x] Storage and network approaches selected and justified.
- [x] Lifecycle cleanup requirements specified.
- [x] Rootful compatibility addressed.
- [x] Rootless Linux test matrix and CI strategy defined.
- [x] R1–R8 roadmap actionable.
- [x] Documentation distinguishes Implemented/Partial/Planned/Unknown.
- [x] Handoff written with commands and actual results.
