<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Known issues and documentation drift

This file records places where documentation and code disagree, plus known
technical gaps. It is a register, not a roadmap. Label each item with the fact
status from the root `AGENTS.md` and point to evidence.

Last reviewed: 2026-12-29 (R2 ownership update on `work/rootless-runtime-r2-ownership`; baseline review 2026-12-17, branch `arena/6b17a562-cardinal`, baseline `763f1ebc`). Items marked
"Resolved" are historical findings retained for traceability; their old descriptions and actions are not current instructions. The technical gaps below remain a register to re-verify against source before acting.

## Documentation drift

### D-01 — `system prune` and volumes

- **Status:** Resolved (2.4.14 remediation).
- **Documents:** `docs/COMMANDS.md` says `system prune` removes stopped
  containers, unused images, and orphan overlays/logs, "never volumes".
- **Code:** `internal/container/prune.go` calls `pruneUnusedVolumes()` and
  reports removed volumes.
- **Impact:** an operator may run prune expecting volumes to survive.
- **Action:** update the command table in `docs/COMMANDS.md` and both language
  mirrors.

### D-02 — `serve` token requirement

- **Status:** Resolved (2.4.14 remediation).
- **Documents:** `docs/COMMANDS.md`, `docs/en/commands.md`, and
  `docs/ru/commands.md` say a token is required only for external binds.
- **Code:** `internal/api/server.go` refuses to serve without a token on every
  bind, including loopback. `docs/en/commands.md` and `docs/ru/commands.md`
  still say "external binds require a token" and "the API still requires a
  Bearer token for external binds".
- **Impact:** a user may start `cardinal serve` without a token and get an
  unexpected startup failure, or assume loopback is unauthenticated.
- **Action:** state that a token is mandatory on every bind and loopback is
  included.

### D-03 — `SECURITY.md` seccomp/AppArmor status

- **Status:** Resolved (2.4.14 remediation).
- **Document:** `SECURITY.md` says JSON profiles ship and overrides are
  accepted, but the filters are "not yet applied".
- **Code:** the default seccomp profile **is** applied in
  `internal/container/init.go`; custom seccomp and AppArmor profiles are
  rejected fail-closed in `internal/container/start.go`; AppArmor is not
  applied.
- **Impact:** readers underestimate current hardening and misunderstand why a
  custom profile fails.
- **Action:** describe the default seccomp filter, the `CARDINAL_SECCOMP=0`
  escape hatch, and the fail-closed custom-profile behavior.

### D-04 — Usage guide seccomp status

- **Status:** Resolved (2.4.14 remediation).
- **Documents:** `docs/en/usage.md` and `docs/ru/usage.md` say the BPF compiler
  is unimplemented and the filter is not applied.
- **Code:** `internal/container/seccomp.go` implements the cBPF compiler;
  `ApplyDefaultSeccompProfile()` runs before `execve`.
- **Impact:** users may disable or distrust a working control.
- **Action:** update both language mirrors.

### D-05 — `TODO-SECURITY.md` item 2 checkbox

- **Status:** Resolved (2.4.14 remediation).
- **Document:** item 2 is unchecked but its own text says the default seccomp
  filter is wired in `InitContainer`, with tests.
- **Code:** the implementation and tests exist.
- **Impact:** the checklist understates completed work.
- **Action:** check the box or rewrite the item; do not leave a contradictory
  checkbox.

### D-06 — `docs/AUDIT.md` runtime snapshot

- **Status:** Resolved (2.4.14 remediation).
- **Document:** says the default seccomp profile is "accepted but fails closed
  until the BPF compiler lands".
- **Code:** the default profile is applied; only custom profiles fail closed.
- **Impact:** audit readers get the wrong runtime posture.
- **Action:** refresh the snapshot or mark it historical with a date.

### D-07 — Build documentation toolchain and workflow names

- **Status:** Resolved on 2026-10-26.
- **Document:** `docs/build.md` previously said Go 1.25, module `go 1.25.0`,
  toolchain 1.26.6, and referenced `.github/workflows/ci.yml` and
  `release.yml`.
- **Fix:** updated to `go 1.26.0` / toolchain `1.26.10` and the actual workflows
  `build.yml`, `e2e.yml`, `scheduled.yml`, and `branch-guard.yml`.
- **Evidence:** `go.mod`, `.github/workflows/`, `docs/build.md`.

### D-08 — README version blocks were outside the marker check

- **Status:** Resolved (2026-12-17).
- **Evidence:** `scripts/sync-docs-version.sh` now synchronizes and checks README files that contain a `cardinal-version` marker, in addition to the root README badge/release blocks. `sh scripts/sync-docs-version.sh --check` passes at version `2.5.1`.
- **Impact:** a future version bump is checked for the root and contrib/documentation README marker blocks.
- **Action:** none; retain this entry as historical context.

### D-09 — Root help says "read-only remote mode"

- **Status:** Resolved (2.4.14 remediation).
- **Document:** `cmd/cobra.go` root help says `--host` is for "read-only remote
  mode".
- **Code:** remote support includes `start`, `stop`, `restart`, `exec`, `stats`,
  `top`, `inspect`, `events`, and `logs -f`.
- **Impact:** users may not realize remote mode is writable.
- **Action:** update the help string; keep the flag description accurate.

### D-10 — `cmd/serve.go` token comment

- **Status:** Resolved (2.4.14 remediation).
- **Code comment:** "Token: flag > env var > disabled".
- **Actual behavior:** `api.StartServerWithTLS` refuses to serve with an empty
  token.
- **Impact:** a maintainer may reintroduce a tokenless path believing it is
  supported.
- **Action:** change the comment to "token is mandatory".

### D-11 — `internal/client` package comment

- **Status:** Resolved (2.4.14 remediation).
- **Comment:** describes the client as powering "read-only remote mode".
- **Actual behavior:** the client has mutating methods (`Start`, `Stop`,
  `Restart`, `Exec`) and the CLI uses them.
- **Impact:** low; misleading for contributors.
- **Action:** update the package comment.

### D-12 — Runtime doc said cgroup failures are warnings

- **Status:** Resolved (2026-12-29 R0 audit).
- **Document:** `docs/architecture/runtime.md` said failures enabling
  controllers or writing limits are warnings, not fatal, and that the container
  may run without limits.
- **Code:** `setupContainerCgroup` (`internal/container/cgroup.go`) returns an
  error for missing cgroup v2, controller enablement, limit writes and PID
  attach; `setupContainerResources` (`internal/container/start.go`) aborts the
  start. `T-05` also records that device restrictions, cgroup setup and disk
  limits fail the start.
- **Impact:** readers could assume limits silently degrade.
- **Action:** corrected the cgroup and rootless paragraphs in
  `docs/architecture/runtime.md` during R0. Rootless delegation is still not
  implemented (`T-13`).

### D-13 — User guides claimed working rootless support

- **Status:** Resolved (2026-12-29 R0 audit).
- **Documents:** `docs/en/usage.md` and `docs/ru/usage.md` said cardinal
  supports rootless execution with `newuidmap`/`newgidmap` and userspace
  networking.
- **Code:** no user namespace is created (`internal/container/start.go`
  `buildUnshareCmd`), `GetRootlessUIDMappings` is unused, `newuidmap`/
  `newgidmap` are only checked for presence, rootless cgroups target
  `/sys/fs/cgroup/cardinal`, and the slirp4netns call blocks
  (`internal/container/rootless.go`). Rootless mode is `Partial` and a
  non-root `cardinal run` cannot complete.
- **Impact:** users were told an unusable feature was supported.
- **Action:** corrected both language mirrors in R0 and linked to the R0
  architecture plan. Update again when R1–R8 land.

## Technical gaps and risks

### T-01 — Concurrent container-state mutations

- **Status:** Partial (2026-12-17).
- **Evidence:** `Save` and `DeleteState` now serialize through an advisory per-container `flock`; `Load` records a canonical JSON hash and stale saves/deletes are rejected instead of overwriting newer persisted state. `Remove` checks/deletes persisted state before destructive resource cleanup. Regression tests cover stale save, delete, and removal.
- **Residual risk:** the lock protects state-file compare/write/delete, not the entire lifecycle transaction. Start/pull/stop side effects may still race before a stale save is rejected. A source scan found container JSON writes currently flow through `Container.Save`; keep that invariant enforced.
- **Action:** run Go tests; review every caller's handling of conflict errors; design transaction-wide locking/rollback or reconciliation before claiming concurrent lifecycle operations are safe.

### T-02 — `system prune` race with concurrent creates

- **Status:** Resolved (2.4.14 remediation).
- **Evidence:** `SystemPrune` captures the container list, then removes images
  not referenced by that snapshot.
- **Impact:** an image used by a container created during prune can be removed.
- **Action:** done: prune serializes with container start and re-checks references
  before each removal (`internal/container/prune.go`, `start.go`).

### T-03 — Default containers run as host uid 0

- **Status:** Implemented limitation.
- **Evidence:** `ValidateRuntimePolicy` only rejects explicit root users; an
  unset `--user` also runs as uid 0. There is no user namespace by default.
- **Impact:** uid 0 in the container is uid 0 on the host; capability drops and
  seccomp limit but do not eliminate the risk.
- **Action:** the root UID risk is now called out in `docs/en/running.md`, `docs/ru/running.md`, `docs/en/commands.md`, `docs/ru/commands.md`, `README.md`, and `SECURITY.md`; `cardinal doctor` and `cardinal security check` now emit a warning. Still open: evaluate user namespaces as a separate design change.

### T-04 — AppArmor and custom seccomp are not applied

- **Status:** Planned.
- **Evidence:** `startInternal` rejects `SeccompProfile` and `AppArmorProfile`;
  `apparmor.go` contains a template and loader helpers, but the start path does
  not call them.
- **Impact:** operators cannot use custom profiles yet.
- **Action:** implement and test profile application, or keep the fail-closed
  rejection and label the feature planned.

### T-05 — Device restrictions are best effort

- **Status:** Resolved (2.4.14 remediation).
- **Evidence:** `ApplyDeviceRestrictions`, cgroup setup, and disk limits now fail the
  start (`internal/container/start.go`, `cgroup.go`, `dev_restrictions.go`).
  Covered by unit tests; not run on a privileged host.
- **Impact:** on a kernel that rejects the mounts, `/dev/shm` or `/dev/mqueue`
  may be less restricted than documented.
- **Action:** decide whether these should be fatal on supported kernels; at
  minimum, surface the warning in `doctor`/`security check`.

### T-06 — Layer cache is not reference-counted

- **Status:** Partial (atomic cache writes added 2026-12-17; GC remains open).
- **Evidence:** `internal/image.EnsureLayer` now serializes cache population per digest, writes to a same-directory temporary file, verifies the bytes did not change while copying, and atomically publishes the completed file. Tests cover concurrent population, repair from an intact source, and fallback to the durable per-image copy when the cache entry is corrupt. The cache still has no reference index and `SystemPrune` does not garbage-collect it.
- **Impact:** concurrent pulls no longer expose a partially copied cache file, but disk usage can still grow beyond accounting/reclamation metrics.
- **Action:** verify the new tests on Go/Linux; implement safe reachability-based GC and accounting before reclaiming cached layers.

### T-07 — API advertises Docker 1.44 but routes are unversioned

- **Status:** Implemented compatibility choice.
- **Evidence:** `DockerAPIVersion = "1.44"`, but no `/v1.44/...` handler exists.
- **Impact:** a Docker client that prefixes paths with the negotiated version
  will get 404.
- **Action:** document the unversioned contract; add a version-prefix shim only
  if a real client requires it.

### T-08 — Cluster and service reconciliation are not transactional

- **Status:** Partial.
- **Evidence:** cluster state has a `.bak`; service and function state do not.
  Replica start and record persistence are separate operations.
- **Impact:** a crash can leave an untracked container or an orphan record.
- **Action:** add reconciliation that treats the container list as the source
  of truth for orphan detection.

### T-09 — DNS server is minimal

- **Status:** Partial.
- **Evidence:** `internal/orchestrator/dns.go` answers A records over UDP.
- **Impact:** no DNSSEC, recursion, caching semantics, or TCP fallback.
- **Action:** document the limits; use an external DNS server for production
  service discovery.

### T-10 — Rootless `pasta` backend is detected but not wired

- **Status:** Partial (re-confirmed in the 2026-12-29 R0 audit; see `T-15`
  for the blocking slirp4netns defects).
- **Evidence:** `RootlessNetworkBackend` returns `pasta`, but
  `SetupRootlessNetwork` returns an error for it and asks for `slirp4netns`.
- **Impact:** a host with only `pasta` cannot use rootless bridge networking.
- **Action:** wire `pasta` in R5 or keep it diagnostics-only and never report
  it as supported. The R0 plan recommends `slirp4netns` as the primary backend
  with `pasta` as a later optional backend.

### T-11 — Plain HTTP is the API default

- **Status:** Implemented default.
- **Evidence:** TLS requires both `--tls-cert` and `--tls-key`.
- **Impact:** a Bearer token sent over plain HTTP is visible on the network.
- **Action:** document TLS for any non-loopback deployment; consider requiring
  TLS for external binds.

### T-12 — Rootless path never creates a user namespace or ID mappings

- **Status:** Partial (critical; R1 user namespace and mapping and R2 ownership translation implemented 2026-12-29; full rootless start still blocked by T-13, T-14, T-15 and T-17).
- **R2 update (2026-12-29):** `internal/userns/ownership.go` adds bidirectional container/host ID translation, unmapped-ID failures and refusal of single-ID maps for non-root image/`--user` identities (unit tests pass on Windows). Image `USER` is copied into container state; rootless start and rootless init validate the resolved user against the mapping before chown/setuid. Rootless init chowns named volumes and configured secrets inside the user namespace and fails closed; bind/NFS mounts are never chowned. Backups translate ownership to container IDs for writable data and named volumes; restore records archive ownership and applies it directly rootful or through a mapped userns helper rootless. Linux kernel verification of tests #2–#6 and the backup/restore round trip is NOT RUN on this Windows host; R3/R5 still block full rootless start.
- **R1 update (2026-12-29):** `buildUnshareCmd` adds `--user` in rootless mode; `internal/container/userns.go` load/validates a multi-range plan from `/etc/subuid`/`/etc/subgid`, invokes `newuidmap`/`newgidmap` against the namespaced child, writes `setgroups=deny` before `gid_map`, verifies readback, and gates init through inherited pipes with inside verification. `internal/userns` holds pure mapping validation with unit tests; `internal/container/userns_linux_test.go` holds Linux integration tests. Rootless launch is still not functional because cgroup, storage, networking and init blockers remain, and R1 kernel behavior was not verified on this Windows host.
- **Evidence:** `buildUnshareCmd` (`internal/container/start.go`) passes
  `--fork --pid --mount --uts --ipc --kill-child [--net]` and no `--user`.
  No `CLONE_NEWUSER`, `uid_map`, `gid_map` or `setgroups` handling exists in
  non-vendor code. `GetRootlessUIDMappings`
  (`internal/container/rootless.go:240`) returns a single `0:<uid>:1` mapping
  and has no call sites. `newuidmap`/`newgidmap` and `/etc/subuid`/`subgid` are
  only checked for presence (`rootless.go:41-88`). The only userns use is
  `internal/builder/run_linux.go:48` (`unshare --user --map-root-user`) for
  build steps.
- **Impact:** an unprivileged `unshare --mount --pid` fails with EPERM; no
  rootless container can start. Even a single-ID map would not support images
  that run a non-root user.
- **Action:** complete rootless execution with R3 storage, R5 networking and
  Linux kernel verification of R2 ownership translation; keep the mapping and
  ownership paths fail-closed when subordinate IDs are unavailable.

### T-13 — Rootless cgroup setup targets root-owned paths

- **Status:** Partial (R4 delegated cgroup v2 implemented 2026-12-29; full rootless start still blocked by T-14, T-15 and T-17; R4 kernel execution not verified on the Windows host).
- **R4 update (2026-12-29):** `internal/container/cgroup_delegation.go` discovers the current cgroup v2 path from `/proc/self/cgroup`, requires a writable delegated base with the required controllers, moves the Cardinal process to `<base>/cardinal-manager` only when it is the sole member, enables controllers fail-closed, and creates per-container leaves under `<base>/cardinal/<id>`. A shared base is rejected even when controllers are already enabled. Rootful setup (`/sys/fs/cgroup/cardinal/<id>`) is unchanged. `internal/cgroupv2` holds pure parsing/planning with unit tests; `internal/container/cgroup_delegation_linux_test.go` adds fake-filesystem tests plus a delegated-kernel integration test (NOT RUN on this Windows host). `cardinal doctor` now probes delegated readiness. Review fix: rootless init is released only after the container cgroup leaf is configured, closing the `--network none/host` startup race.
- **Evidence:** `internal/container/cgroup.go` uses
  `/sys/fs/cgroup/cardinal`, writes `/sys/fs/cgroup/cgroup.subtree_control`,
  and requires `pids` even when no limits were requested;
  `setupContainerResources` fails the start on any error. `cmd/doctor.go`
  checks only that `/sys/fs/cgroup/cgroup.controllers` exists.
- **Impact:** a regular user cannot create the cgroup; every rootless start
  fails at the cgroup step. Delegated user slices and `Delegate=yes` services
  are not discovered.
- **Action:** implement R4 delegation discovery and fail-closed behavior for
  unavailable controllers; keep the rootful path unchanged.

### T-14 — Rootless storage can escalate through `sudo helper-mount` and is silent

- **Status:** Partial (high risk; 2026-12-29 R0 audit).
- **R1 update (2026-12-29):** the automatic privileged fallback was removed from the rootless path: `DetectStorageDriver` no longer selects `helper` and `MountOverlayWithFallback` skips `MountViaHelper` when `IsRootless()`; `cardinal doctor` warns that the sudo helper is never invoked in rootless mode. VFS fallback remains silent (not opt-in) and `fuse-overlayfs` is still unsupervised; R3 remains open.
- **Evidence:** `DetectStorageDriver` (`internal/container/storage.go`)
  selects `helper` whenever `sudo` exists; `MountOverlayWithFallback` then runs
  `sudo -n cardinal helper-mount ...` (`internal/container/helper.go`).
  `MountRootlessOverlay` and the helper path use hardcoded fallbacks; VFS
  (`cp -a`) runs without explicit consent. `fuse-overlayfs` is launched with
  `CombinedOutput()` and its process is not tracked. `cmd/doctor.go` reports
  "helper mount OK: sudo available".
- **Impact:** a rootless user can unknowingly obtain host root for the overlay
  mount, breaking the rootless security model; VFS can consume large disk;
  FUSE lifecycle is not supervised.
- **Action:** implement R3: explicit driver selection and probe, remove the
  privileged helper from rootless mode, supervise FUSE, make VFS opt-in, and
  report the active driver.

### T-15 — Rootless networking blocks, misconfigures the container and can silently drop ports

- **Status:** Partial (critical; 2026-12-29 R0 audit).
- **Evidence:** `SetupRootlessNetwork` (`internal/container/rootless.go:131`)
  runs `slirp4netns ... CombinedOutput()`, which waits for a long-running
  helper; it returns an IP from the rootful `10.0.2.0/24` pool and ignores the
  slirp address/tap name, while `InitContainer` waits for `eth0` and writes
  `8.8.8.8`/`8.8.4.4`. `RootlessPortForward` calls `rootlessctl` without a
  rootlesskit instance, or starts `socat` on all interfaces with UDP `fork`
  unsupported and no readiness check; `start.go` only logs port-forward
  failures as warnings and records socat PIDs without process identity.
- **Impact:** rootless bridge start hangs; DNS and port forwarding are not
  reliable; requested ports can silently not work.
- **Action:** implement R5: supervised slirp4netns with API socket, correct
  DNS/interface configuration, verified hostfwd (TCP/UDP, loopback default),
  fail the start when a requested port cannot be published, and track helper
  identities.

### T-16 — Rootless preflight and `doctor` validate presence, not behavior

- **Status:** Partial (mapping probe implemented in R1 and delegated cgroup probe in R4 2026-12-29; overlay/network probes remain).
- **R1 update (2026-12-29):** `CheckRootlessPrereqs` now uses `ProbeRootlessMapping()`, which spawns a short-lived `unshare --user` child and applies/verifies the real mapping plan. `cardinal doctor` reports separate outcomes for unsupported user namespaces, system policy, missing mapping helpers, missing subordinate IDs, rejected mappings and verified mappings. Overlay, cgroup and network probes and a separate UNSUPPORTED status in `doctor` remain for R8.
- **R4 update (2026-12-29):** `ProbeRootlessCgroupDelegation()` reports delegated cgroup readiness without mutating cgroups; `cardinal doctor` adds a `rootless cgroup delegation` row that distinguishes unsupported cgroup v2, missing delegation, missing controllers, blocked shared cgroups and available delegation. `CheckRootlessPrereqs` also includes non-available delegated cgroup status. Overlay and network probes remain for R8.
- **Evidence:** `CheckRootlessPrereqs` (`internal/container/rootless.go:23`)
  only checks binaries and text lines in `/etc/subuid`/`subgid`;
  `cmd/doctor.go:201` maps missing `newuidmap`/`newgidmap` to FAIL and other
  gaps to WARN, and reports OK when binaries and a text entry exist. There is
  no `UNSUPPORTED` diagnostic state and no actual mapping, cgroup write,
  overlay or network probe.
- **Impact:** `cardinal doctor` can report rootless ready on a host where
  `cardinal run` fails.
- **Action:** implement R8 diagnostics: distinguish OK/WARN/FAIL/UNSUPPORTED,
  validate mapping and capability probes, and never advertise readiness
  without runtime validation.

### T-17 — Namespace init is not user-namespace aware

- **Status:** Partial (mount handling implemented 2026-12-29 on `work/rootless-runtime-t17-init-mounts`; R2 ownership translation implemented 2026-12-29 on `work/rootless-runtime-r2-ownership`; Linux kernel behavior NOT RUN on the Windows host).
- **T-17 update (2026-12-29):** rootless `InitContainer` now prepares a minimal `/dev` tmpfs before `pivot_root` with bind mounts of host `null`/`zero`/`full`/`random`/`urandom`/`tty` and standard symlinks, and never mounts or prunes `devtmpfs`. It mounts `proc`, required `sysfs` (explicit fail-closed error) and a new `devpts` instance (`newinstance,ptmxmode=0666,mode=0620`). `/proc/sys` and `/sys` read-only remounts remain fail-closed. Rootless `/dev/shm` and `/dev/mqueue` use direct syscalls (`ApplyRootlessDeviceRestrictions`), not `mount(8)`. Rootful init keeps the old mount sequence. The mount plan lives in `internal/initmount` with unit tests; Linux tests cover handshake detection and `/dev` target validation (compiled, NOT RUN on Windows). R2 now applies named-volume and secret ownership from rootless init inside the user namespace (compiled; Linux runtime NOT RUN). Rootless start is still blocked by R3 storage and R5 networking.
- **Evidence:** `InitContainer` (`internal/container/init.go`) previously mounted
  `devtmpfs` (not mountable in a non-initial userns), required `sysfs`,
  mounted `devpts` without `newinstance`, called `PruneDevtmpfs` on `/dev`,
  used `mount(8)` for device restrictions (`internal/container/dev_restrictions.go`),
  and chowned named volumes to container IDs. `buildUnshareCmd` in `start.go`
  earlier had no user namespace; R1 added it and R4 added delegated cgroups.
- **Impact:** after R1/R4, old init steps would fail or behave wrongly inside
  an unprivileged userns; the rootless mount path now fails closed instead of
  silently skipping protections. Named-volume ownership still needs R2.
- **Remaining action:** verify the rootless init mounts and R2 ownership
  behavior on a Linux kernel (host device bind mounts, `sysfs`, `devpts`,
  `/proc/sys` and `/sys` read-only remounts, `/dev/shm`, `/dev/mqueue`,
  named-volume chown and backup/restore ownership).

### T-18 — No rootless tests or CI exist

- **Status:** Partial (R1/R4 added unit and Linux tests 2026-12-29; no Linux execution or CI job yet).
- **R1 update (2026-12-29):** `internal/userns/map_test.go` covers parsing, validation, mapping generation, formatting and readback verification (runs on any OS). `internal/container/userns_linux_test.go` adds non-root Linux flow, abort and no-leak tests. The Linux tests have not been executed (Windows host, no WSL/Docker) and `.github/workflows/e2e.yml` remains rootful only; R8 CI is still open.
- **R4 update (2026-12-29):** `internal/cgroupv2/cgroup_test.go` covers cgroup v2 path parsing, safe children, controller planning and fail-closed decisions (runs on any OS). `internal/container/cgroup_delegation_linux_test.go` covers delegated preparation, shared-cgroup rejection, missing controllers, probe states, leaf limits and a real delegated-kernel integration test. Linux execution remains NOT RUN on this Windows host; R8 CI is still open.
- **R2 update (2026-12-29):** `internal/userns/ownership_test.go` covers bidirectional ID translation, unmapped IDs, single-ID refusal for non-root users and archive ownership translation (runs and passes on any OS). `cmd/backup_ownership_test.go` covers extraction ownership recording, invalid ownership rejection, rootless archive translation and bind-mount no-chown collection; `internal/container/ownership_linux_test.go` covers mapping validation, restore ownership validation and a real rootless ownership round-trip helper test. Linux tests were compiled only and NOT RUN on this Windows host; R8 CI is still open.
- **Evidence:** no test matches `Rootless`; `TestContainerLifecycleE2E`
  (`internal/container/lifecycle_e2e_test.go`) skips unless euid is 0;
  `.github/workflows/e2e.yml` runs every smoke step with `sudo -E` as root.
  `storage_test.go` tests only helpers.
- **Impact:** rootless behavior is entirely unverified; regressions are
  invisible.
- **Action:** implement the R0 plan test matrix and a non-root Linux CI job
  (R8). A skipped test must not be reported as a pass.

### T-19 — `cardinal info` and architecture doc overstate rootless status

- **Status:** Partial (doctor updated in R1 2026-12-29; `info` still reports generic rootless yes).
- **R1 update (2026-12-29):** `cardinal doctor` now reports the mapping probe outcome and rootless blockers; `docs/architecture/runtime.md` and both usage mirrors describe R1 accurately. `cmd/info.go` was not changed and still prints `Rootless: yes` for any non-root euid.
- **Evidence:** `cmd/info.go:57` prints `Rootless: yes ✓` for any non-root
  euid. `docs/architecture/runtime.md` said user namespaces are used by the
  rootless path (corrected during R0; see `D-13`). `README.md` does not claim
  rootless support.
- **Impact:** users and agents overestimate readiness.
- **Action:** in R1–R8 make `info`/`doctor` report actual capability and
  selected backend/driver; keep the corrected wording until features land.

### T-20 — Rootless user namespaces deny `setgroups(2)`

- **Status:** Implemented limitation (2026-12-29 R1).
- **Evidence:** `applyUserNamespaceMappings` (`internal/container/userns.go`) writes `deny` to `/proc/<pid>/setgroups` before `gid_map` and verifies the policy; `verifyMappedRootIdentity` requires `deny` inside the namespace (see `docs/architecture/security.md`).
- **Impact:** inside a rootless namespace `setgroups(2)` returns `EPERM` permanently. Workloads that change supplementary groups (`newgrp`, some package managers or user-switch tools) can fail; group membership cannot be adjusted from inside the container.
- **Action:** document for users in R7, test representative images, and keep the explicit `deny` policy; do not re-enable setgroups without a reviewed design. The R2 usage mirrors now document this limitation.

## Static audit warnings (last observed locally)

On 2026-12-17, `bash scripts/audit.sh` exited 0 with `FAIL: 0`, `WARN: 3` in
this environment. The warnings were: placeholder-looking password text in
documentation; no `coverage.out` newer than 24 hours; and the Go module tidy
check skipped because Go is not installed. The ambiguous `SYS_MODULE`
string-search warning was replaced by a check of the canonical policy map;
this does not replace Go tests or runtime verification. These are not verified
vulnerabilities. The warning count and wording can change with the environment
and audit script; rerun the script before treating this as current release
evidence.

The AppImage installer warning was previously resolved: `install-appimage.sh`
verifies through `scripts/verify-release.sh`, which runs `cosign verify-blob`
and `sha256sum`.

## Environment limitations of this audit

- The 2.4.14 remediation ran in a Linux sandbox without a privileged kernel
  context: namespace, overlay, cgroup, iptables/nftables, and multi-node cluster
  behaviour were not exercised.
- `go test ./...` and `go test -race` pass on the changed packages. Race tests
  require `CGO_ENABLED=1` with a working C compiler.
- Dependency vulnerability scanning (`govulncheck`) was not run: the Go module
  proxy is not on the sandbox allowlist, and `vendor/modules.txt` has not been
  reviewed.
- See `docs/work/security-remediation-2.4.14-handoff.md` for the full list of
  commands run and not run.

## How to close an item

1. Fix the code or the document.
2. Add or update a test if behavior changed.
3. Update both language mirrors for user-facing docs.
4. Remove the item from this file, or mark it resolved with the commit/PR that
   closed it.
5. Re-run the narrowest verification from the root `AGENTS.md`.
