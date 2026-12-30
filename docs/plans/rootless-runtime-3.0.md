<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Cardinal Runtime 3.0 — Rootless Runtime Architecture (Stage R0)

- **Status:** Accepted intent for stages R1–R8; no runtime code changed in R0.
- **Date:** 2026-12-29
- **Baseline:** `main@b2fa2b643c5d1084557df116f1a75ab88b4ccd84` (`v2.5.1`)
- **Task record:** [`docs/work/active/rootless-runtime-r0.md`](../work/active/rootless-runtime-r0.md)

Every claim below is tied to a source file or command. "Unknown" means not
verified on a Linux runtime host.

---

## 1. Executive summary

The current rootless implementation is **Partial and non-functional**. It
contains detection helpers, a storage fallback chain, a slirp4netns call, and a
port-forward helper, but the main execution path never creates a user namespace,
never writes UID/GID maps, and always tries to write rootful cgroup paths. An
unprivileged Linux user cannot complete `cardinal run` today:

- `internal/container/start.go:438` `buildUnshareCmd` passes
  `--fork --pid --mount --uts --ipc --kill-child [--net]` and no `--user`.
  Unprivileged `unshare --mount`/`--pid` fails with `EPERM` without
  `CAP_SYS_ADMIN` in a user namespace.
- `internal/container/rootless.go:240` `GetRootlessUIDMappings` is never called.
  `newuidmap`/`newgidmap` are only checked for existence
  (`rootless.go:41-48`) and never invoked.
- `internal/container/cgroup.go` creates `/sys/fs/cgroup/cardinal`; a regular
  user cannot write there. Start fails closed at `setupContainerResources`.
- `internal/container/rootless.go:131` `SetupRootlessNetwork` runs
  `slirp4netns` with `CombinedOutput()`, which waits for the helper to exit;
  slirp4netns lives as long as the namespace, so the call blocks. It also
  returns a rootful pool IP, while init waits for `eth0` and slirp creates
  `tap0`.
- `internal/container/storage.go:93` can silently move a rootless start through
  `sudo cardinal helper-mount`, acquiring host root. That violates the
  rootless expectation and is a security/operational surprise.
- `docs/en/usage.md:1190` and `docs/ru/usage.md:1213` claim rootless support
  works with `newuidmap`/`newgidmap`; `docs/architecture/runtime.md` claims the
  rootless path uses user namespaces. Both are false today.
- There are zero rootless tests; the only lifecycle E2E requires root
  (`internal/container/lifecycle_e2e_test.go:11`).

**Recommended architecture (option D, hybrid):** direct user namespaces managed
by Cardinal, with `newuidmap`/`newgidmap` subordinate-ID mapping,
`fuse-overlayfs` (or kernel OverlayFS inside the user namespace where
supported) for storage, systemd-delegated cgroup v2, and `slirp4netns`
(supervised) for rootless networking. No rootlesskit daemon, no new Go module,
no privileged fallback by default.

**Rootless status label after R0:** `Partial` (foundation only; not usable).

---

## 2. Current implementation audit

### 2.1 Source map

| Area | Files | Current state |
|---|---|---|
| Detection and prerequisites | `internal/container/rootless.go` | `Implemented` detection; `Partial` prerequisites |
| Namespace launch | `internal/container/start.go` `buildUnshareCmd` | `Partial` (no user namespace) |
| Init | `internal/container/init.go` | `Partial` (rootful design) |
| cgroups | `internal/container/cgroup.go` | `Partial` (rootful only) |
| Storage | `internal/container/storage.go`, `rootless.go`, `helper.go`, `overlay.go`, `internal/overlayutil` | `Partial` (fallback chain, silent escalation) |
| Networking | `internal/container/rootless.go`, `internal/network/*`, `start.go`, `port_mgr.go` | `Partial` (blocking slirp call, pasta unwired) |
| Lifecycle | `start.go`, `stop.go`, `remove.go` | `Partial` (rootless helpers not supervised) |
| Diagnostics | `cmd/doctor.go`, `rootless.go` | `Partial` (presence checks only) |
| Docs | `docs/architecture/runtime.md`, `docs/en|ru/usage.md` | Drift confirmed |
| Tests/CI | `internal/container/*_test.go`, `.github/workflows/e2e.yml` | No rootless coverage |

### 2.2 Workstream A — user namespaces

- `IsRootless()` is `os.Geteuid() != 0` (`rootless.go:17`). It is used to
  choose network/storage paths, not to create a user namespace.
- `buildUnshareCmd` (`start.go:434-445`) has no user namespace flag. No
  `CLONE_NEWUSER`, no `--user`, no uid_map/gid_map/setgroups handling anywhere in
  the repository.
- `GetRootlessUIDMappings` (`rootless.go:240`) returns `0:<uid>:1` for UID and
  GID and is unused. Even if wired, a single mapping only supports container
  UID 0; images that drop to a non-root user would fail with EOVERFLOW/EINVAL
  on `setuid`/file creation.
- `CheckRootlessPrereqs` (`rootless.go:23-88`) checks `fuse-overlayfs`,
  network backend, `newuidmap`, `newgidmap`, and text lines in
  `/etc/subuid`/`/etc/subgid`. It does not check that the ranges are usable,
  do not overlap, or are writable.
- `internal/builder/run_linux.go:48` is the only code that uses
  `unshare --user --map-root-user`. Builder execution still assumes mounting
  and `chroot`; rootless build needs the same foundation.
- Actual behavior for an ordinary user: `unshare` fails with `Operation not
  permitted` before `cardinal init` starts. No partial container is created
  beyond state/overlay setup; `abortStart` cleans the overlay, cgroup and
  network state.

### 2.3 Workstream B — namespace init

`InitContainer` (`internal/container/init.go:322`) is written for rootful
execution. Operations that change meaning inside an unprivileged user namespace:

| Operation | Current code | Rootless constraint |
|---|---|---|
| `bindExecHelper` | bind mount of the binary | works inside userns if the source is readable by mapped UID |
| `pivot_root` | `syscall.PivotRoot` | works only when the process owns the mount namespace in its userns |
| `proc` mount | required | works in a PID namespace owned by the new userns |
| `devtmpfs` mount | non-required, warns | **not mountable in a non-initial userns**; current code would fall through to pruning the image `/dev` |
| `sysfs` mount | required | mounting sysfs in a userns depends on kernel ownership rules; must be verified per kernel; failing closed must not be relaxed silently |
| `devpts` mount | non-required | needs a new `devpts` instance (`newinstance,ptmxmode=0666`) |
| `/proc/sys` and `/sys` read-only remounts | `syscall.Mount` | bind/remount allowed for mounts owned by the userns; verify |
| `PruneDevtmpfs` | removes host device nodes | must not run against a devtmpfs that could not be mounted |
| sysctls (`net.*`) | write `/proc/sys/net/...` | allowed only in the netns owned by the userns; works if netns is created together with userns |
| `ApplyDeviceRestrictions` | shells out to `mount(8)` | `mount(8)` is not aware of the userns context; rootless should use `syscall.Mount` directly. `/dev/shm` tmpfs and `/dev/mqueue` may be mountable in userns (verify); fail-closed policy must be preserved |
| named volume chown | `os.Lchown` to container uid/gid | works inside the userns only when both the source host UID and target mapped ID are mapped; otherwise EPERM |
| capabilities | `capset` + `PR_CAPBSET_DROP` | valid inside userns; caps are scoped to the userns and cannot affect host-owned resources |
| `setuid`/`setgid` | `syscall.Setuid/Setgid` | requires the target UID/GID to exist in the uid_map/gid_map |
| `no_new_privs`, seccomp, readonly rootfs | as now | unchanged; keep last, fail-closed |
| `/etc/resolv.conf` write | writes inside merged rootfs | works if rootfs/overlay is writable by mapped UID; slirp DNS address must replace 8.8.8.8 |
| `/cardinal` scripts | write in rootfs | fine if rootfs writable; readonly rootfs keeps existing failure behavior |

Remaining shared-kernel limitations (unchanged, must be documented): the kernel
is shared; a kernel bug can still escape; seccomp is a deny-list; no device
cgroup allowlist; AppArmor/SELinux not applied.

### 2.4 Workstream C — cgroups v2

`internal/container/cgroup.go`:

- `cgroupRoot = "/sys/fs/cgroup"`, `cardinalCgroup = "cardinal"`.
- `setupContainerCgroup` calls `os.MkdirAll("/sys/fs/cgroup/cardinal")`,
  enables controllers in `/sys/fs/cgroup/cgroup.subtree_control`, then creates
  `/sys/fs/cgroup/cardinal/<id>` and writes `memory.max`, `cpu.max`,
  `pids.max`, `cgroup.procs`; it verifies every write.
- Start is fail-closed: a failure aborts the start (`start.go`
  `setupContainerResources`). This contradicts the older sentence in
  `docs/architecture/runtime.md` that called controller failures warnings
  (fixed in R0, see `D-12`).
- For a non-root user the first `MkdirAll` fails with EACCES. There is no
  discovery of a delegated subtree, no `systemd-run --user` support, no
  fallback such as "no limits requested and no delegation needed": currently
  even a container with zero limits requires a writable `/sys/fs/cgroup/cardinal`
  and a `pids` controller.
- `cmd/doctor.go` only checks that `/sys/fs/cgroup/cgroup.controllers` exists;
  it does not test writability or usable controllers.

### 2.5 Workstream D — rootless storage

`DetectStorageDriver` (`storage.go:41`):

1. Rootful → `native`.
2. Rootless + `fuse-overlayfs` in PATH → `fuse`.
3. Rootless + `sudo` in PATH (and `cp`) → `helper`, even when passwordless
   sudo is not configured; `doctor` then reports "helper mount OK: sudo
   available".
4. Else → `vfs`.

`MountOverlayWithFallback` (`storage.go:60`):

1. `overlayutil.MountOverlay` → `mount -t overlay overlay -o ...,userxattr`
   via `mount(8)`. As an unprivileged user this fails without a user namespace.
2. `MountRootlessOverlay` (`rootless.go:118`) → `fuse-overlayfs -o opts merged`
   with `CombinedOutput()`. If fuse-overlayfs runs in the foreground, the call
   blocks; whether it daemonizes depends on build/flags — must be verified on
   Linux and supervised explicitly in R3.
3. `MountViaHelper` (`helper.go:76`) → `sudo -n <cardinal> helper-mount ...`.
   This runs Cardinal as host root and mounts the overlay with host-root
   ownership. It silently breaks rootless isolation: the user asked for
   rootless, the runtime obtained host root. Path validation inside
   `HelperMountDirect` restricts paths to the state dir, but the privilege
   escalation itself is the problem.
4. `mountVFS` → `cp -a lower/. merged`. No CoW; copies the full image per
   container; large disk use and long start; ownership of copied files is host
   user (mapped to container UID 0 inside a userns). `abortStart` removes the
   merged dir on failures.

`driverMarkerPath` records the chosen driver; `StorageDriver` is persisted in
container JSON. `UnmountOverlayWithFallback` skips unmount for VFS. FUSE mounts
are not tracked as processes; cleanup relies on `umount`. Recovery after a host
crash or interrupted start is not verified; mounts may remain and `isMounted`
checks `/proc/self/mounts` (host view).

### 2.6 Workstream E — rootless networking

`RootlessNetworkBackend` returns `slirp4netns` first, then `pasta`.
`SetupRootlessNetwork`:

- detects `pasta` and returns an error (not wired, `T-10`);
- runs `slirp4netns --configure --mtu 65520 -c <pid> tap0` with
  `CombinedOutput()` — blocks until the helper exits;
- ignores slirp's network layout: `network.AllocateIP()` allocates from the
  rootful `10.0.2.0/24` pool, and `sd` fallback returns `10.0.2.100` on pool
  error. It does not parse slirp's address information.
- does not pass a netns path or API socket, does not set DNS in the container
  (init writes 8.8.8.8/8.8.4.4), does not configure `eth0` (slirp names the tap
  `tap0`), and does not detect/stop the helper process.
- start.go calls it only after the network handshake; failures abort the
  start, which is correct fail-closed behavior for network setup, but port
  forwarding failures are only `log.Warn` (`start.go:625-630`) — a requested
  port can silently not work.

`RootlessPortForward` (`rootless.go`): tries `rootlessctl add-ports` when
`rootlesskit` exists (requires a running rootlesskit instance that Cardinal
never starts), hardcodes `127.0.0.1`, and returns no PID. Else `socat`
`<PROTO>-LISTEN:<port>,reuseaddr,fork` to `<containerIP>:<port>`: binds all
host interfaces (public exposure), uses `fork` for UDP (not supported by
socat UDP-LISTEN), returns the PID; no readiness or bind-conflict check.
`CleanupRootlessPorts` kills PIDs whose `/proc/<pid>/cmdline` contains
`socat`/`rootlesskit` and the port numbers — heuristic, no start-time identity
check.

Rootless user-defined networks are rejected in `start.go:122` and in
`setupContainerResources`.

### 2.7 Workstream F — lifecycle

Rootful lifecycle has extensive rollback (`abortStart`, `finalizeStopped`,
`Remove`, supervisor adoption). Rootless-specific gaps:

- `SetupRootlessNetwork` can hang the start and leaves `slirp4netns` untracked;
  no state field stores its PID.
- `PortForwardPIDs` stores only socat PIDs; rootlesskit path stores none.
- FUSE process (if any) is not tracked; unmount-only cleanup.
- `abortStart` removes the overlay dir with `os.RemoveAll` after
  `unmountOverlay`; if fuse mount is still active (e.g. hung helper), removal
  fails or removes a mount point. cgroup cleanup uses the persisted path.
- Supervisor `adoptEligibleContainers` re-attaches only container processes;
  orphan rootless helpers (slirp, socat, fuse) are not reconciled after host
  reboot (`cmd/supervisor.go:149` says "port forwarders need no action", which
  is wrong for rootless helpers that may still hold ports or mounts).
- IP allocation release (`cleanupNetwork`) uses rootful state even when
  rootless slirp did not allocate from that pool.

### 2.8 Workstream G — diagnostics and UX

- `cmd/doctor.go:201` `checkRootless` → `CheckRootlessPrereqs`:
  - FAIL only when `newuidmap` or `newgidmap` is missing.
  - WARN when `fuse-overlayfs`, network backend, or `/etc/subuid`/`subgid`
    entry is missing.
  - Reports OK ("required helpers and UID/GID mappings are present") when
    binaries and a text line exist, without testing a real mapping, cgroup
    write, overlay mount, or network helper. It never marks anything
    `UNSUPPORTED`; it has no `UNSUPPORTED` state at all (`diagnosticOK`,
    `diagnosticWarn`, `diagnosticFail` only).
- `cardinal info` prints `Rootless: yes ✓` for any non-root user
  (`cmd/info.go:57`), implying support that does not exist.
- `docs/en/usage.md:1190-1193` and `docs/ru/usage.md:1213-1216` claim rootless
  support with `newuidmap`/`newgidmap` and userspace networking.
- `docs/architecture/runtime.md` claims user namespaces are used by the
  rootless path and that cgroup failures are warnings.
- `README.md` does not advertise rootless (good).

### 2.9 Workstream H — testing and CI

- No test matches `Rootless` (`code_search` returned 0 matches in `*_test.go`).
- `TestContainerLifecycleE2E` skips unless `os.Geteuid() == 0`
  (`lifecycle_e2e_test.go:11`), and needs `unshare`, `mount`,
  `CARDINAL_E2E_IMAGE`.
- `TestDriverMarkerRoundtrip`, `TestMountVFSCopiesLower`,
  `TestDetectStorageDriverReturnsKnown` test only helpers; they do not run
  container starts.
- `.github/workflows/e2e.yml` runs everything through `sudo -E` as root.
  There is no non-root job, no `newuidmap`/subuid setup, no slirp/fuse
  installation, no assertion that host root was not acquired.
- Static audit gates do not cover rootless claims.

---

## 3. Actual rootless architecture today

```text
cardinal run (unprivileged user)
  └─ Start() → startInternal()
       ├─ ValidateRuntimePolicy
       ├─ reject user-defined bridge networks
       ├─ setupFilesystem()
       │    ├─ SetupOverlay()
       │    │    ├─ mount -t overlay (fails: no CAP_SYS_ADMIN)
       │    │    ├─ fuse-overlayfs ... CombinedOutput()  (may block)
       │    │    ├─ sudo -n cardinal helper-mount ...    (host root!)
       │    │    └─ cp -a lower merged                   (VFS)
       │    ├─ MountVolume() → mount --bind / tmpfs / nfs
       │    └─ InjectSecrets()
       ├─ buildUnshareCmd(): unshare --fork --pid --mount --uts --ipc --kill-child [--net]
       │    └─ NO user namespace → fails EPERM for unprivileged user
       ├─ cmd.Start()
       ├─ awaitInitNetworkReady()
       ├─ setupContainerResources()
       │    ├─ /sys/fs/cgroup/cardinal/<id>  → fails EACCES
       │    └─ SetupRootlessNetwork() → slirp4netns CombinedOutput (blocks)
       ├─ Save() Running
       └─ monitor / foreground wait
```

The intended path never reaches `cardinal init`. Even bypassing `unshare`,
cgroups fail before networking. Rootless helpers are not supervised.

---

## 4. Confirmed blockers

| ID | Blocker | Evidence | Severity |
|---|---|---|---|
| B1 | No user namespace/UID/GID mapping is created | `start.go:438`, `rootless.go:240` (unused) | Critical |
| B2 | Rootless start writes rootful cgroup paths | `cgroup.go`, `start.go` `setupContainerResources` | Critical |
| B3 | `SetupRootlessNetwork` blocks and does not configure the container | `rootless.go:131` | Critical |
| B4 | Rootless storage can silently escalate via `sudo helper-mount` | `storage.go:93`, `helper.go:76` | High (security) |
| B5 | No rootless init sequence for userns (devtmpfs, sysfs, device restrictions via `mount(8)`, DNS, tap name) | `init.go:322` and below | High |
| B6 | Port forwarding failures are warnings; socat binds publicly with no UDP handling | `start.go:625`, `rootless.go` `RootlessPortForward` | High |
| B7 | Rootless helpers/subprocesses are not tracked or reconciled | `rootless.go`, `start.go`, `stop.go`, `cmd/supervisor.go` | High |
| B8 | Preflight/doctor report OK without validating operations | `cmd/doctor.go:201`, `rootless.go:23` | Medium |
| B9 | No rootless tests or CI | tests/workflow scan | Medium |
| B10 | Docs overstate rootless support | `docs/en/usage.md`, `docs/ru/usage.md`, `docs/architecture/runtime.md` | Medium |

---

## 5. Proposed architecture

**Selected: option D — hybrid, cardinal-managed, daemonless.**

Components:

1. **User namespace manager (R1):** Cardinal creates one user namespace per
   container together with PID/mount/UTS/IPC/net via `Cloneflags` or a
   pre-exec child, writes multi-range UID/GID maps using `newuidmap`/
   `newgidmap`, and gates container init until maps are in place.
2. **ID mapping and ownership model (R2):** subordinate ranges from
   `/etc/subuid`/`/etc/subgid`; identity translation helpers used by init,
   volumes, backups, exec, stats and cp.
3. **Storage selection (R3):** explicit driver selection with capability probe:
   kernel OverlayFS inside the userns (`userxattr`) if supported, else
   `fuse-overlayfs` supervised, else VFS only with explicit operator consent.
   Privileged helper is **never** used in rootless mode.
4. **Delegated cgroup v2 (R4):** discover the process's cgroup, use systemd
   delegation (`Delegate=yes` service or `systemd-run --user --scope -p
   Delegate=yes`) to obtain a writable subtree; fail closed when limits are
   requested and no delegation exists.
5. **Userspace networking (R5):** supervised `slirp4netns` per container with
   API socket for readiness and hostfwd; fail start when a requested port cannot
   be published; pasta detection only when implemented. User-defined rootless
   networks remain rejected until a model with isolation and DNS exists.
6. **Lifecycle transaction and reconciliation (R6):** every helper (unshare,
   init, slirp4netns, fuse-overlayfs, console-serve, port forward) is a tracked
   resource with identity and a reverse-order rollback; reconciliation on
   start, stop, remove, supervisor adoption and host reboot.
7. **Security verification (R7):** no weakening of seccomp, capabilities,
   `no_new_privs`, protected paths, device denial; verify rootless boundary
   tests and that host root is never acquired.
8. **Rootless CI and release readiness (R8):** non-root Linux job with
   `uidmap`, subuid/subgid, `fuse-overlayfs`, `slirp4netns`; explicit skip
   reporting; keep existing rootful E2E.

Why not the alternatives, see §16.

---

## 6. Namespace initialization sequence (proposed)

Host side (unprivileged Cardinal):

1. Validate policy, resolve image user and storage driver.
2. Prepare storage under the user-owned state directory. All mounts are created
   by the unprivileged process after it enters its user namespace, or by the
   child init before pivot_root. Host-side `mount(8)` calls are replaced by
   direct syscalls where a userns is active.
3. Create pipes for network readiness and map-completion gating.
4. Spawn the child with `Cloneflags`: `CLONE_NEWUSER | CLONE_NEWNS |
   CLONE_NEWPID | CLONE_NEWUTS | CLONE_NEWIPC` plus `CLONE_NEWNET` unless
   `--network host`. Child blocks on a gate pipe before `exec` (or stops after
   `unshare` setup).
5. Parent writes maps:
   - `uid_map`: `0 <euid> 1` plus `<subuid_start> <subuid_start> <len>` style
     entries translated to container IDs: `0 euid 1`, `1 subuid_start len`.
   - `gid_map`: same with `<egid>` and `/etc/subgid`.
   - Use `newuidmap <child> 0 <euid> 1 1 <substart> <len>` and
     `newgidmap`. Do not write a map without `newuidmap`/`newgidmap` for
     multi-ID operation. Order: write `deny` to `/proc/<pid>/setgroups` only
     when bypassing `newgidmap`; with `newgidmap`, verify `setgroups` policy in
     R1 and document it. Fail start with an actionable error if maps cannot be
     written; never fall back to a single-ID map when the image runs a
     non-root user.
6. Release the gate; child init runs inside the new namespaces.

Inside `InitContainer` (rootless mode):

1. Load state, wait for network readiness handshake as now.
2. `sethostname`, `chdir` merged, provision exec helper, `pivot_root`, unmount
   and remove `.old_root` (works with CAP_SYS_ADMIN in the userns).
3. Mount `/proc` (required, PID ns owned by userns). Mount `/sys` if the kernel
   permits it in this userns; otherwise fail closed with a clear error rather
   than silently skipping (confirm kernel support in R1/R7). Mount devpts with
   `newinstance,ptmxmode=0666,mode=0620`; mount `/dev` as tmpfs (not devtmpfs),
   then bind-mount host `/dev/null`, `/dev/zero`, `/dev/full`, `/dev/random`,
   `/dev/urandom`, `/dev/tty` read-only context as needed and create the
   standard symlinks. Create `/dev/shm` (64 MiB tmpfs, `noexec,nosuid,nodev`)
   and `/dev/mqueue` with existing hardening flags; use syscalls, not
   `mount(8)`.
4. Apply allowlisted `net.*` sysctls in the owned netns.
5. Remount `/proc/sys` and `/sys` read-only when mounted; keep fail-closed
   behavior. If `/sys` is not mountable in the userns, fail with an explicit
   message (do not weaken) — verify the exact kernel rules in R1.
6. Resolve user; chown named volumes (mapped IDs, inside userns); keep bind
   mounts host-backed and never chown them.
7. Apply capabilities (scoped to userns), switch UID/GID, set `no_new_privs`,
   optional read-only rootfs, ulimits, env, helper scripts.
8. Install default seccomp filter last, then exec startup script or image
   command.

Ordering invariants preserved: seccomp last; `no_new_privs` unconditional;
capability bounding drops; device restrictions fail-closed; protected host
paths enforced on host side before mounts.

---

## 7. UID/GID mapping model

### Mapping

For each container:

- Parse `/etc/subuid` and `/etc/subgid` for the invoking user (username, then
  numeric UID fallback as today). Require a range of at least `N` IDs; default
  policy: reserve a per-container-or-per-user slice, minimum 65536 IDs for
  full image compatibility.
- Mapping written by parent:
  - container `0` → host `<euid>` (1 ID)
  - container `1..L` → host `<subuid_start>..<subuid_start+L-1>`
  - Same for GIDs using `<egid>` and `/etc/subgid`.
- `newuidmap` and `newgidmap` are mandatory for any container that needs IDs
  beyond 0. If they are missing or the ranges are invalid, rootless start fails
  with an actionable message. Do not create a single-ID map and hope.
- Collision check: ranges of different containers must not overlap; if
  allocation is per-container slices, persist the slice with container state;
  if per-user full range, concurrent containers share the same mapping (UID
  translation is many-to-one across containers, which is acceptable inside a
  user namespace because each container has its own userns; document this) or
  slice it. Recommendation: per-user full range mapping, same as Podman,
  because mapping is per-userns and does not collide.
- Nested user namespaces: a container may create its own nested userns; kernel
  limits (`max_user_namespaces`) and nested mapping are outside Cardinal's
  control; verify in R7 and document.

### Translation

- Container ID `0` ↔ host UID `euid`.
- Container ID `x > 0` ↔ host UID `subuid_start + x - 1`.
- Reverse function used by: backups (store container IDs or translate), restore
  (apply ownership inside the userns where possible), `cp`, `fs`, stats, exec
  validation, volume ownership checks.

### Ownership implications

| Object | Host ownership | Container view | Notes |
|---|---|---|---|
| Image files (lower) | invoking user | root (0) | lower is read-only; never chown it |
| Writable layer files | user for UID 0; subuids for non-root container IDs | original container ID | host tools see subuids; `ls` on host shows numeric IDs |
| Bind mounts | host owner unchanged | host-owned files appear as UID 0 | container non-root UID cannot write unless host permissions allow; never chown bind mounts |
| Named volumes | created by user; files created by container UID 0 are user-owned, other IDs become subuids | mapped IDs | init chown inside userns works only for mapped IDs |
| Container-created files | translated IDs | container IDs | backups must preserve translation |
| Backups/restore | archive contains numeric IDs | translated on restore | restore must run mapping-aware; verify in R2 |

---

## 8. cgroups v2 delegation model

### Discovery

1. Read `/proc/self/cgroup` (cgroup v2 line `0::/path`). The current cgroup path
   is `/sys/fs/cgroup<path>`.
2. Check whether this directory is writable by the current user and whether
   `cgroup.controllers` lists the controllers we need (`pids` required,
   `memory` for memory limits, `cpu` for CPU limits).
3. Check `cgroup.subtree_control`; enable required controllers in **the
   delegated directory only**.

### Delegation sources

| Execution context | Expected delegation | Behavior |
|---|---|---|
| Root-owned systemd service (`cardinal serve`/supervisor as root) | root path; full access | unchanged rootful path |
| systemd service with `Delegate=yes` (root service) | `/sys/fs/cgroup/system.slice/<unit>` writable by root; for rootless service, user unit path | create `<delegated>/cardinal/<id>` and write limits |
| User systemd service (`systemctl --user`, `Delegate=yes`) | `/sys/fs/cgroup/user.slice/user-<uid>.slice/user@<uid>.service/app.slice/<unit>` | use delegated dir; never touch parent systemd cgroups |
| SSH session without delegation | typically `.../session-N.scope`, not writable for controllers | if limits requested → FAIL with actionable message; if no limits requested → allow without cgroup (documented) or require `systemd-run --user --scope -p Delegate=yes`; never fake limits |
| No delegation / no systemd | fail closed when limits requested; report UNSUPPORTED |

### Requirements

- Never assume `/sys/fs/cgroup` is writable.
- Never modify unrelated systemd/administrator cgroups or controllers above the
  delegated directory.
- Create per-container cgroup `<delegated>/cardinal/<id>`; write and verify
  `memory.max`, `cpu.max`, `pids.max`; attach PID to `cgroup.procs`; verify
  membership.
- Handle unavailable controllers explicitly: if a requested limit's controller
  is absent, start fails with an error naming the controller; if `pids` is
  always enforced (current behavior), either require `pids` delegation or
  define a documented no-limit mode only when no limits were requested.
- Cleanup: kill processes, move survivors back to delegated parent, remove
  directory; record the delegated base path in state (new optional persisted
  field, backward compatible, e.g. `cgroup_base` or reuse `cgroup_path` with
  absolute path validation).

---

## 9. Storage architecture

### Drivers

| Driver | When selected | Pros | Cons |
|---|---|---|---|
| `native` (kernel overlay, rootful or inside userns with `userxattr`) | rootful; rootless if probe succeeds inside userns | fast, CoW | rootless needs kernel support (≈5.11+) and userns; probe failure must be explicit |
| `fuse` (`fuse-overlayfs`) | rootless when fuse-overlayfs present and kernel overlay not usable | CoW, widely available | extra process; must supervise; slower; FUSE/`/dev/fuse` access required |
| `vfs` (copy) | only with explicit operator opt-in (`CARDINAL_ROOTLESS_STORAGE=vfs` or config) | no extra tools, no FUSE | no CoW, full image copy per container, disk/time cost, high disk usage; never silent |
| `helper` (`sudo helper-mount`) | rootful helper only, or never in rootless | privileged mount | acquires host root; **must be disabled in rootless mode by default**; if kept at all, require explicit opt-in and a loud warning and never label it rootless |

### Selection rules

- Rootless: probe native overlay inside a test userns; if not supported, use
  fuse-overlayfs when the binary exists and `/dev/fuse` is usable; else fail
  with an actionable error unless the operator explicitly opts into VFS.
- Report the active driver in `cardinal info` / `doctor` / container JSON
  (`storage_driver` already exists) and in start logs.
- Unmount lifecycle: track the mount and helper process, verify mount
  presence, unmount before kill, clean stale mounts on reconciliation.

### FUSE lifecycle

- Start fuse-overlayfs as a supervised child; capture its PID and start time;
  wait for the mount to appear (not just process start); on failure kill the
  child and remove the merged dir.
- On stop/remove/abort: `umount` (lazy fallback) then verify `/proc/self/mounts`;
  if still mounted, report and retry; never delete the directory under a live
  mount.
- On host reboot: mounts disappear; merged/upper/work directories persist;
  reconciliation detects missing mounts and remounts on next start.

### VFS behavior

- Copies lower into merged; ownership becomes invoking user; each container
  duplicates the image; cleanup removes merged only. Document disk and time
  budget. Do not default to VFS silently.

---

## 10. Network backend architecture

### Recommended: slirp4netns (primary)

- Start after the container netns exists and init is gated.
- Invocation model: `slirp4netns --configure --mtu 1500 --api-socket <path>
  --netns-type=path /proc/<pid>/ns/net <tapname>` (exact flags verified in R5).
  Run as a supervised background process (`cmd.Start()` + readiness check via
  API socket, not `CombinedOutput()`).
- Address: slirp default `10.0.2.100/24`, gateway `10.0.2.2`, DNS `10.0.2.3`.
  Cardinal must read the actual address from slirp (API `/info` or
  configuration) and write container `/etc/resolv.conf` with `10.0.2.3`, not
  8.8.8.8. Init must not wait for `eth0` if the tap name differs; configure the
  tap name consistently (prefer `eth0` when slirp allows).
- Outbound connectivity and DNS are provided by slirp; loopback inside the
  netns is brought up by init.
- Port forwarding: use slirp API `add_hostfwd` (TCP and UDP), bind
  `127.0.0.1` by default, allow public bind only with explicit host-IP syntax
  in the port mapping (design in R5). Verify forwarding is active; any requested
  port that fails to publish **fails the start** (rollback), not a warning.
  Remove hostfwds on stop/remove; track the slirp process.
- Lifecycle: if slirp exits unexpectedly, container has no network; mark and
  supervise/fail accordingly.
- Cleanup after failures: kill slirp, delete socket, remove port forwards,
  release any state.

### pasta (secondary, later)

`pasta` is detected but not attached (`T-10`). Evaluate in R5 as an optional
backend: pasta can configure the netns directly and handle ports, but its
interface differs; do not advertise it until wired and tested. Until then,
either keep detection with an explicit "not implemented" error (current) or
remove it from detection — recommendation: keep detection only for diagnostics
with an `UNSUPPORTED (detected, not implemented)` status, and never treat it as
supported in doctor/README.

### Port forwarding guarantees

- TCP and UDP both supported.
- Bind address: default loopback (`127.0.0.1`/`::1`), public interface bind
  only on explicit request; never silently bind all interfaces.
- Ownership: every forward is tied to a container ID and process; cleanup
  verifies the process identity (PID + start time) before killing; no generic
  PID-only kill; no PID-reuse kill.
- No `rootlessctl` path unless Cardinal itself launches and tracks a
  rootlesskit instance (not recommended); remove the dead `rootlessctl` branch
  or gate it behind explicit runtime integration.
- `socat` fallback: allowed only as an explicit, supervised, tracked forwarder
  with correct UDP syntax and bind address; not a silent fallback.
- Requested port that cannot be bound/failed → start fails and rolls back.

### User-defined networks

Keep the current fail-closed rejection in rootless mode. Design for a later
stage only:

- isolated userspace network per cardinal network (one slirp instance per
  network or per container with ACLs), subnet allocation inside the slirp
  range, DNS forwarding with container-name records, explicit opt-in for
  container-to-container communication;
- egress restrictions and metadata endpoint protection (169.254.169.254 and
  host loopback never reachable; slirp's default host-loopback forwarding must
  not be enabled);
- network policies per container (equivalent of rootful iptables policy) are
  not enforceable without host privileges in the same way; document the
  difference.

---

## 11. Lifecycle and cleanup model

Every resource is created as part of a transaction and recorded in container
state (backward-compatible optional fields):

| Resource | Created in | Tracked identity | Rollback/cleanup | Reconciliation |
|---|---|---|---|---|
| Overlay mount | setupFilesystem | driver + merged path (+ fuse PID) | unmount, remove dir | remount or clean stale on next start |
| Bind/tmpfs/NFS mounts | setupFilesystem (inside userns/mount ns) | merged tree | unmounted when netns/mountns dies; remove merged | verify not mounted before removal |
| User namespace + maps | launch | child PID + map file contents/state | child killed; namespace dies | no persistent userns |
| Container init/unshare | launch | PID, UnsharePID, namespaces | SIGTERM/SIGKILL, --kill-child | supervisor adoption as now |
| slirp4netns | network setup | PID + start time + socket path + netns | kill verified PID, remove socket, remove hostfwds | supervisor stops orphan helpers on adoption/reboot |
| Port forwards | network setup | owned by slirp (or tracked socat PID + start time) | remove hostfwd / kill verified PID | remove orphans by container ID |
| Console serve | setupIO | ConsoleServePID | wait/kill | existing |
| cgroup | setupContainerResources | delegated base + container cgroup path | kill procs, move survivors, rmdir | remove cgroup on stop/remove; fail if not removable |
| DNS record | start | name/IP | unregister | existing |
| IP allocation | network setup | container IP in state | release | **rootless**: do not use rootful pool; slirp address is per-netns and needs no host pool |

Rules:

- Any failure in startup after allocation triggers reverse-order rollback
  (`abortStart` extended to rootless helpers).
- A failed start must leave no orphan process, mount, port or cgroup.
- Stop/remove must clean rootless helpers using verified identities.
- Host reboot: namespaces and slirp/fuse processes die; mounts disappear; state
  must be reconciled on next start and by the supervisor.
- Rootless helpers must never require host root; any privileged helper path is
  forbidden in rootless mode.
- Record the result in tests specified below.

---

## 12. Security model

Preserved controls (no weakening):

- Default seccomp applied last before exec; custom profiles and AppArmor remain
  rejected fail-closed.
- `no_new_privs` always set.
- Capability drop + bounding-set drops; dangerous capabilities still gated.
- Protected host paths and symlink checks; `CARDINAL_ALLOWED_HOST_PATHS` is the
  only override.
- API token on every bind; cluster mTLS/token; archive path checks.
- Device restrictions fail-closed; `/dev` pruned or minimal in rootless mode.

Rootless-specific security:

- User namespace gives an extra kernel boundary: capabilities inside the userns
  do not grant host privileges outside mapped IDs.
- File system outside mapped IDs is inaccessible; host root is never acquired.
- Remove privileged `helper-mount` from rootless mode; if an operator wants it,
  it must be an explicit non-rootless action.
- Port forwards default to loopback; never expose ports publicly without
  explicit request.
- Metadata and host loopback protection: slirp must not delegate host
  loopback; document that rootless networking does not provide the same
  iptables isolation as rootful bridge mode.
- Shared kernel limitations remain: kernel bugs, side channels, deny-list
  seccomp, no device cgroup, no MAC confinement. Rootless is not a VM.

Pending verification: `setgroups` policy with `newgidmap`; safe `/sys` mount
inside userns; sysctls writable in owned netns; whether `CAP_NET_RAW` works in
owned netns.

---

## 13. Compatibility model

- Rootful mode is unchanged: native overlay, bridge networking with iptables,
  rootful cgroups, existing CLI/API/state.
- Persisted JSON: existing field names unchanged. Proposed optional additions
  only, e.g. `rootless` (bool, omitempty), `uid_map`/`gid_map` (strings or
  structured), `network_backend`, `network_helper_pid` (int, omitempty),
  `cgroup_base`, `storage_driver` (already exists), helper start times. Old
  binaries ignore unknown fields; new binaries default missing fields to
  rootful behavior.
- Docker-compatible API response fields unchanged.
- CLI flags unchanged; rootless is selected by euid, not a new required flag.
  Optional diagnostic flag later if needed.
- Backups: archive format compatible; ownership translation must not break
  existing rootful backups; rootless restore maps IDs or restores numeric
  ownership with documented mapping.
- Existing rootful users keep configuration; no new mandatory dependencies.
- Clear modes:
  - **Rootful** (euid 0): current behavior.
  - **Rootless** (euid != 0): works only after R1–R8; until then a clear
    fail-closed error rather than partial start.
  - **Unsupported host configurations:** no userns kernel support, no
    newuidmap/newgidmap or subid ranges (for non-root images), no delegated
    cgroup when limits requested, no slirp/fuse when needed → explicit
    diagnostic and error.

---

## 14. Testing strategy (rootless Linux matrix)

Run as a non-root user with subordinate IDs and tools installed. No `sudo` for
container launch.

| # | Scenario | Assertion | Stage |
|---|---|---|---|
| 1 | `alpine` simple command as ordinary user | exit 0, output matches | R1 |
| 2 | Image with non-root internal user (`USER 1000` or `--user 1000:1000`) | runs as mapped UID | R2 |
| 3 | UID/GID mappings | `/proc/<pid>/uid_map`/`gid_map` inside host view contain expected ranges; `id` inside container matches | R2 |
| 4 | File ownership | files created as container root map to host user; files created as uid 1000 map to subuid | R2 |
| 5 | Bind mount permissions | container root can read/write host-user-owned bind; non-root behaves per host permissions; no chown of host files | R2 |
| 6 | Named volume permissions | container root-owned files created and seen correctly; non-root user with `--user` works; ownership preserved after restart | R2 |
| 7 | `--network none` | runs with no network; no ports | R1/R5 |
| 8 | `--network host` where supported | uses host netns | R5 |
| 9 | Rootless bridge (slirp) | outbound connectivity works | R5 |
| 10 | Outbound + DNS | `wget`/`ping` to allowlisted host and DNS resolution via slirp DNS | R5 |
| 11 | TCP published port | host `127.0.0.1:<port>` reaches container service | R5 |
| 12 | UDP published port | UDP echo reaches container | R5 |
| 13 | Container-to-container | supported only per design (rejected until isolated network implemented) | R5/later |
| 14 | Memory limit | `memory.max` enforced/verified; request fails if unavailable | R4 |
| 15 | CPU limit | `cpu.max` enforced/verified | R4 |
| 16 | PID limit | `pids.max` enforced; fork bomb blocked | R4 |
| 17 | Stop and restart | resources cleaned and recreated | R6 |
| 18 | Failed startup cleanup | no orphan process/mount/cgroup/port after induced failures | R6 |
| 19 | No orphaned helpers | no slirp/fuse/socat after stop/remove | R6 |
| 20 | No host root acquired | test checks no `sudo`, no setuid helper invoked, no root-owned files; euid remains non-root; `helper-mount` unavailable/rejected in rootless | R7 |

Also keep existing rootful E2E; add regressions for rootful paths. Skips must be
explicit and not counted as passes. If the CI kernel lacks a feature (e.g.
unprivileged overlay), the job fails or reports the blocker explicitly.

---

## 15. CI strategy

- Add a `rootless` job to `.github/workflows/e2e.yml` (or a sibling workflow)
  on `ubuntu-latest` running steps as a non-root user (`runner` exists; use
  `su`/`runuser` only to create the user and install packages, then run
  Cardinal directly as that user).
- Install: `uidmap`, `fuse-overlayfs`, `slirp4netns`, `passt` (optional),
  `util-linux`, `iproute2`, `fuse3` (as needed), `curl`.
- Configure `/etc/subuid` and `/etc/subgid` for the user (root action in setup
  only), e.g. `usermod --add-subuids 100000-165535 --add-subgids
  100000-165535 user`.
- Build Cardinal, run as the user with `CARDINAL_DATA_DIR` in the user's home.
- Run tests 1–20 progressively as stages land; mark feature-specific tests with
  build tags / env guards; a skipped test must print the blocker and not be
  reported as passed.
- Verify no host root in the launch path: run with a wrapper that fails if
  `sudo`/setuid `newuidmap` other than allowed mapping is invoked unexpectedly,
  and check process euid/files.
- Keep the existing privileged `smoke` job unchanged; add regression job for
  rootful CLI/API/lifecycle.
- Long-term: rootless matrix on a Debian/Ubuntu runner with kernel supporting
  user namespaces; record kernel version and feature results in the log.

---

## 16. Architectural decisions

### Option A — direct user namespaces managed by Cardinal

- **Advantages:** no new runtime dependency beyond `newuidmap`/`newgidmap`;
  matches Cardinal's daemonless design; tight control; minimal code.
- **Disadvantages:** Cardinal must implement map writing, gating, init changes,
  cgroup delegation, helper supervision.
- **Security:** strong boundary if maps are correct and no privileged fallback.
- **Maintenance:** moderate, all in-repo Go/Linux code.
- **Compatibility:** best fit with existing runtime.
- **Performance:** near-native for kernel overlay; FUSE overhead if used.
- **Complexity:** moderate.

### Option B — rootless networking via slirp4netns or pasta

- **Advantages:** unprivileged networking without host firewall changes; slirp
  is widely packaged and supports port forwarding via API.
- **Disadvantages:** per-container helper process; performance overhead;
  pasta needs separate wiring and newer kernels; no true L2 bridge/isolation.
- **Security:** host loopback/metadata exposure must be avoided; user-defined
  network isolation weak.
- **Maintenance:** helper supervision and cleanup code.
- **Compatibility:** slirp4netns present on common distros; pasta not.
- **Recommendation:** slirp4netns primary; pasta optional later.

### Option C — rootlesskit-based architecture

- **Advantages:** proven rootless container stack (Podman uses it); handles
  userns, port forwarding, cgroup, slirp integration.
- **Disadvantages:** new external runtime dependency and daemon/manager;
  changes Cardinal's lifecycle, state and cleanup model; larger operational
  surface; conflicts with "one static binary, no mandatory daemon".
- **Security:** good if maintained upstream.
- **Maintenance:** depends on upstream and distro packages; integration code.
- **Performance:** extra process/namespace layer.
- **Recommendation:** reject for 3.0; keep as an optional external wrapper
  only if maintainers later choose to delegate.

### Option D — hybrid: direct userns + fuse-overlayfs + systemd-delegated cgroups

- **Advantages:** keeps daemonless design; direct control of mapping and
  lifecycle; uses existing systemd delegation; supports both kernel overlay
  (inside userns where available) and fuse-overlayfs; no new Go dependencies.
- **Disadvantages:** needs `newuidmap`/`newgidmap`, `fuse-overlayfs`,
  `slirp4netns` installed; requires careful supervision of helpers and
  kernel/kernel-version probes.
- **Security:** high if privileged helper is removed and port binds are
  explicit; no host root.
- **Maintenance:** all in-repo; staged and testable.
- **Compatibility:** rootful path untouched.
- **Performance:** kernel overlay fast; fuse slower; VFS explicit and costly.
- **Recommendation:** **select D.**

**Dependency decisions:** no new Go module; use existing `golang.org/x/sys/unix`
and standard library. External binaries required in rootless mode:
`newuidmap`/`newgidmap` (uidmap), `fuse-overlayfs` (unless kernel overlay works
in userns), `slirp4netns`. `systemd` is optional (only for delegated cgroups;
without it limits are unsupported/fail closed). No `rootlesskit`, no
`podman`, no new daemon. `socat` and `sudo helper-mount` are not part of the
rootless path.

---

## 17. Risks and limitations

- Kernel version differences for unprivileged OverlayFS, sysfs mount, devpts,
  mqueue, sysctl writes — must be probed and reported; behavior `Unknown`
  until R1/R7.
- `newuidmap`/`newgidmap` are setuid helpers; if misconfigured or absent,
  rootless start must fail with a clear error, not degrade.
- `setgroups` semantics can break images that rely on supplementary groups.
- FUSE dependency (`/dev/fuse`, kernel module) and performance; FUSE helper
  supervision complexity.
- VFS fallback disk/time explosion; explicit opt-in only.
- Slirp4netns performance and feature limits; no L2 isolation; user-defined
  networks remain unsupported until a separate design.
- cgroup delegation is environment-dependent; SSH sessions without systemd
  delegation cannot enforce limits and must report that clearly.
- Backup/restore ownership translation may surprise users; needs explicit
  tests and docs.
- Shared kernel: rootless is not VM isolation; seccomp deny-list, no device
  cgroup, no MAC.
- No rootless runtime verification was possible in R0 (Windows host); every
  runtime claim above is `Unknown` until tested on Linux.

---

## Implementation roadmap (R1–R8)

Each stage is independently verifiable on Linux and must keep rootful behavior
and all existing tests passing.

### R1 — User Namespace Foundation

- **Implementation status (2026-12-29):** `Partial` — namespace flag, mapping
  plan/validation, `newuidmap`/`newgidmap` application, setgroups policy,
  init gate, real mapping probe and tests were implemented on
  `work/rootless-runtime-r1-userns`; Linux kernel integration tests were NOT
  RUN in the Windows workspace. See
  `docs/work/active/rootless-runtime-r1-userns-handoff.md`. R2–R8 remain open.
- **Files:** `internal/container/start.go` (`buildUnshareCmd`,
  `setupContainerResources`, `abortStart`), `internal/container/rootless.go`,
  `internal/container/init.go`, `internal/container/namespace.go`,
  `cmd/doctor.go`.
- **Depends on:** none.
- **Goal:** an unprivileged user starts `alpine --network none` in a real
  user namespace (single or multi-ID map) with container init running inside
  it; rootful path untouched.
- **Acceptance criteria:** user namespace created atomically with
  PID/mount/UTS/IPC/net; init is gated until uid_map/gid_map are written;
  container init runs; start fails closed with an actionable error if userns
  or required tools are unavailable; no host root acquired.
- **Required tests:** matrix #1, #7; kernel/userns probe; rootful lifecycle
  regression.
- **Risks:** `unshare`/`Cloneflags` ordering; userns creation failure during
  unshare must roll back overlay and state; `setgroups` behavior.

### R2 — UID/GID Mapping and Filesystem Ownership

- **Implementation status (2026-12-29):** `Partial` — pure forward/reverse
  ownership translation and single-ID refusal (`internal/userns/ownership.go`),
  image `USER` handling, start/init mapping validation, rootless named-volume
  and secret ownership inside the user namespace, and backup/restore ownership
  translation with a mapped restore ownership helper were implemented on
  `work/rootless-runtime-r2-ownership`. Bind mounts are never chowned. Linux
  kernel execution and the full #2–#6/backup round-trip matrix were NOT RUN on
  the Windows host; R3 storage and R5 networking still block full rootless
  start. See `docs/work/active/rootless-runtime-r2-ownership-handoff.md`.
- **Files:** `internal/container/rootless.go` (`GetRootlessUIDMappings`),
  `internal/container/start.go`, `internal/container/init.go`,
  `internal/container/volumes.go`, backup/restore code, `internal/container/cp.go`,
  `internal/container/fs*`, `internal/container/stats.go`.
- **Depends on:** R1.
- **Goal:** images that switch to a non-root user run correctly; ownership of
  writable layers, named volumes, bind mounts, created files, backups and
  restores is translated correctly.
- **Acceptance criteria:** maps contain `0 -> euid` and subordinate range;
  `newuidmap`/`newgidmap` invoked and verified; missing/overlapping/invalid
  ranges fail the start with an actionable message; single-ID map is refused
  when the image user is non-root; bind mounts are never chowned; named-volume
  ownership works inside the userns; backup/restore preserves ownership per
  the defined translation.
- **Required tests:** #2, #3, #4, #5, #6; backup/restore ownership round trip.
- **Risks:** host tools see subuid-owned files; `setgroups` restrictions break
  supplementary-group images; restore of rootful backups into rootless and
  vice versa must be documented and tested.

### R3 — Rootless Storage

- **Files:** `internal/container/storage.go`, `internal/container/rootless.go`,
  `internal/container/helper.go`, `internal/container/overlay.go`,
  `internal/overlayutil/util.go`, `cmd/doctor.go`, `cmd/info.go`.
- **Depends on:** R1.
- **Goal:** deterministic rootless driver selection with explicit reporting
  and no privileged fallback.
- **Acceptance criteria:** probe kernel overlay in userns (`userxattr`), else
  supervised `fuse-overlayfs`, else fail unless VFS explicitly configured;
  `sudo helper-mount` is rejected in rootless mode; FUSE process is tracked,
  readiness-checked and cleaned; active driver is reported and persisted;
  interrupted start/reboot leaves no stale mounts; VFS warning is explicit.
- **Required tests:** driver selection matrix; fuse mount/unmount/cleanup;
  start failure rollback; rootful native path regression.
- **Risks:** kernel overlay support varies; `/dev/fuse` absent; fuse helper
  hangs; stale mounts after crash.

### R4 — Delegated cgroups v2

- **Implementation status (2026-12-29):** `Partial` — delegated base discovery,
  controller enabling with manager-child migration, per-container leaves,
  fail-closed validation, diagnostics, pure unit tests and Linux tests were
  implemented on `work/rootless-runtime-r4-cgroups`; Linux delegated-kernel
  execution was NOT RUN in the Windows workspace. Rootful setup is unchanged.
  See `docs/work/active/rootless-runtime-r4-cgroups-handoff.md`. R2/R3/R5
  still block full rootless start; T-17 mount handling is implemented
  separately (partial).
- **Files:** `internal/container/cgroup.go`, `internal/container/start.go`,
  `internal/container/types.go` (optional `cgroup_base`),
  `cmd/doctor.go`.
- **Depends on:** R1.
- **Goal:** per-container cgroups in a discovered delegated subtree; limits
  enforced and verified; no root-owned path assumptions.
- **Acceptance criteria:** discover current cgroup and delegated base; support
  rootful, root systemd `Delegate=yes`, user systemd service, and explicit
  `systemd-run --user --scope -p Delegate=yes`; never modify unrelated
  cgroups; requested limits fail closed when a controller is unavailable;
  `pids`/memory/CPU verified; cleanup removes per-container cgroup; SSH
  session without delegation reports explicit limitation.
- **Required tests:** #14, #15, #16; cleanup; no-limits start behavior;
  rootful cgroup regression.
- **Risks:** environment-dependent delegation; controller propagation order;
  systemd unit changes outside Cardinal.

### R5 — Rootless Networking

- **Files:** `internal/container/rootless.go`, `internal/container/start.go`,
  `internal/container/init.go`, `internal/container/port_mgr.go`,
  `internal/container/stop.go`, `internal/network/network.go`,
  `cmd/doctor.go`.
- **Depends on:** R1, R4 (start ordering), R6 partially for supervision.
- **Goal:** supervised rootless userspace networking with working outbound,
  DNS, and verified TCP/UDP port publishing; no silent degradation.
- **Acceptance criteria:** slirp4netns started as a supervised background
  process with API socket and netns path; container address and DNS configured
  from slirp; loopback up; requested host ports published via hostfwd on
  loopback by default, TCP and UDP supported; any requested port failure
  aborts start and rolls back; stop/remove tears down helper and forwards;
  `pasta` is not advertised as supported; user-defined bridge networks remain
  rejected; `--network none` and `--network host` work.
- **Required tests:** #7, #8, #9, #10, #11, #12, #13 (documented rejection or
  isolated model), #19.
- **Risks:** slirp version/flags; performance; host loopback/metadata
  exposure; port conflicts; helper crashes.

### R6 — Lifecycle and Cleanup

- **Files:** `internal/container/start.go` (`abortStart`),
  `internal/container/stop.go`, `internal/container/remove.go`,
  `internal/container/types.go`, `cmd/supervisor.go`,
  `internal/container/rootless.go`.
- **Depends on:** R1–R5 (wires the new helpers).
- **Goal:** every rootless resource has a tracked identity, rollback path, and
  reconciliation after failure/reboot.
- **Acceptance criteria:** startup failure leaves no orphan process, mount,
  port or cgroup; helpers (slirp, fuse, socat if any) killed only after
  identity verification; supervisor cleans orphan rootless helpers on adoption
  and reboot; stale state reconciled without resurrecting removed containers;
  rootless helpers never invoke host root.
- **Required tests:** #17, #18, #19, #20; host-reboot simulation via forced
  kill and stale state.
- **Risks:** PID reuse, races with supervisor removal tombstone, FUSE unmount
  ordering, partial state compatibility with old JSON.

### R7 — Security Verification

- **Implementation status (2026-12-29):** `Partial` — T-17 rootless init mounts
  (`devtmpfs`→minimal tmpfs `/dev` with host device binds, `devpts`
  newinstance, required `sysfs`, fail-closed `/proc/sys`/`/sys`, direct
  syscalls for `/dev/shm`/`/dev/mqueue`) implemented on
  `work/rootless-runtime-t17-init-mounts`; rootful mount sequence unchanged;
  Linux kernel execution NOT RUN on the Windows host. Remaining: R2 ownership,
  R3/R5/R6 and full R7 verification matrix. See
  `docs/work/active/rootless-runtime-t17-init-mounts-handoff.md`.
- **Files:** `internal/container/init.go`, `internal/container/dev_restrictions.go`,
  `internal/container/seccomp.go`, `internal/container/hostpath.go`,
  `internal/container/security_policy.go`, `internal/container/rootless.go`,
  `internal/container/cgroup.go`; tests and docs.
- **Depends on:** R1–R6.
- **Goal:** prove rootless path preserves the fail-closed security model and
  never acquires host root.
- **Acceptance criteria:** default seccomp applied last; `no_new_privs` always;
  capability/bounding drops effective inside userns; dangerous caps gated;
  protected host paths blocked; `/dev` minimal with no host devices; `/sys`
  and `/proc/sys` protected or fail closed; device restrictions fail closed;
  port binds default loopback; `CARDINAL_SECCOMP=0` and
  `CARDINAL_ALLOWED_HOST_PATHS` remain documented operator downgrades only;
  no `sudo`/setuid helper path in rootless start; docs state shared-kernel
  limits.
- **Required tests:** security-focused unit tests plus non-root runtime
  checks for each control; assertion that host root is not acquired (#20).
- **Risks:** kernel differences in userns mount/sysctl rules; relaxing a
  control to make a test pass is forbidden.

### R8 — Rootless CI and Release Readiness

- **Files:** `.github/workflows/e2e.yml` (or new workflow),
  `cmd/doctor.go`, `internal/container/rootless.go`, docs `en`/`ru`
  (`commands.md`, `usage.md`, `running.md`), `docs/status/known-issues.md`,
  `README.md` only after validation, `scripts/*` if needed.
- **Depends on:** R1–R7.
- **Goal:** a repeatable non-root Linux test job, accurate diagnostics and
  user documentation, and release criteria for labeling rootless `Implemented`.
- **Acceptance criteria:** CI runs as non-root with `uidmap`, subuid/subgid,
  `fuse-overlayfs`, `slirp4netns`; tests #1–#20 execute or report a concrete
  blocker (never silent skip); rootful E2E kept; `doctor` uses
  OK/WARN/FAIL/UNSUPPORTED with actionable text and runtime probes; `info`
  reports actual capability/backends; both language mirrors match code;
  known-issues items closed with evidence.
- **Required tests:** full matrix on Linux CI; rootful regression; docs gates
  (`sync-docs-version.sh --check`, `check-docs-links.py`, `audit.sh`).
- **Risks:** CI kernel/runner differences; setuid `newuidmap` availability;
  skipped tests reported as passes; release overclaiming.
