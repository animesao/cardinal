<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Security architecture

This document describes the controls that exist in the code today, where they
are enforced, and what remains a residual risk. It is a map of the current
implementation, not a claim that `cardinal` is a security boundary equivalent
to a virtual machine.

## Threat model in one paragraph

A container is assumed to run untrusted code. The runtime tries to prevent that
code from reaching host files, host devices, kernel interfaces, sibling
containers, or the control API without an explicit operator decision.
`cardinal` usually runs as root, so a kernel or runtime bug can still be a host
compromise. The design reduces reachable attack surface; it does not eliminate
the shared-kernel risk.

## Enforcement points

| Layer | Enforced in | Main effect |
|---|---|---|
| CLI/API input policy | `internal/container/security_policy.go` | Dangerous capabilities and explicit root users need acknowledgement |
| Start-time validation | `internal/container/start.go` | Unsupported security profiles fail closed |
| Mount/path policy | `internal/container/hostpath.go`, `volumes.go` | Protected host paths are refused |
| Namespace init | `internal/container/init.go` | Capability, sysctl, mount, `no_new_privs`, seccomp ordering |
| Seccomp | `internal/container/seccomp.go` | cBPF deny-list installed before `execve` |
| Image/archive intake | `internal/image`, `cmd/backup.go` | Traversal, symlink, device, size limits |
| API gate | `internal/api/server.go` | Bearer token required on every bind |
| Cluster RPC | `internal/orchestrator/cluster.go` | Peer calls require `CARDINAL_TOKEN` |
| Registry egress | `internal/image/allowlist.go` | Strict allowlist and internal-address refusal |

## Runtime policy shared by CLI and API

`ValidateRuntimePolicy` is called by both surfaces so the API cannot bypass a
CLI-only check.

- **Dangerous capabilities.** The blocklist is `SYS_ADMIN`, `SYS_MODULE`,
  `SYS_RAWIO`, `SYS_PTRACE`, `SYS_BOOT`, `NET_ADMIN`, `NET_RAW`, `BPF`,
  `PERFMON`, `WAKE_ALARM`, plus the literal `ALL`. A request is rejected unless
  `--allow-dangerous-caps` (CLI) or `AllowDangerousCaps` (API) is set.
- **Explicit root user.** `--user 0`, `--user root`, and `--user 0:N` are
  rejected unless `--allow-root`/`AllowRoot` is set.
  **Partial:** an unset `--user` also runs as uid 0 because there is no user
  namespace by default. The gate catches explicit requests, not the default.
- **Privileged mode.** Docker's `Privileged: true` is refused by the API;
  callers must request explicit capabilities.

## Capabilities

`internal/container/init.go` starts from a Docker-like default set:

`CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `FSETID`, `KILL`, `SETGID`, `SETUID`,
`SETPCAP`, `NET_BIND_SERVICE`, `NET_RAW`, `SYS_CHROOT`, `AUDIT_WRITE`,
`SETFCAP`.

- `MKNOD` is intentionally absent. Grant it explicitly when an image must create
  device nodes.
- `--cap-add ALL` expands to every known capability, but the pre-start
  dangerous-capability gate rejects `ALL` unless acknowledged.
- `--cap-drop ALL` produces an empty set.
- Effective and permitted sets are applied with `capset`; every capability not
  in the keep set is also removed from the bounding set with
  `PR_CAPBSET_DROP`, so descendants cannot regain it.
- `SETUID`/`SETGID` are kept automatically when `--user` is set.

**Residual risk:** uid 0 inside the container is uid 0 on the host unless a
user namespace is used. Capability dropping limits what uid 0 can do, but it is
not a substitute for rootless mode.

## Rootless user namespace mapping (R1)

**Partial:** implemented in the rootless start path, but rootless execution is
still blocked by storage and networking prerequisites (see
[`runtime.md`](runtime.md) and `T-13`–`T-17`). Ownership translation (R2) is
implemented with Linux kernel verification pending. The rootful path still
creates no user namespace.

- The parent validates a mapping plan from `/etc/subuid` and `/etc/subgid`
  before spawning the namespaced child. Container ID 0 maps only to the
  invoking unprivileged host UID/GID; additional IDs use the configured
  subordinate ranges. The plan rejects a root invoking identity, host ID 0 in
  any range, empty/duplicate/overlapping ranges, 32-bit overflow, ranges that
  include the invoking ID, mismatched UID/GID sizes, and more entries than the
  kernel map limit.
- `newuidmap` and `newgidmap` are invoked with argument arrays (no shell),
  resolved absolute paths, a bounded timeout and a reduced `PATH` environment.
  The helpers are only asked to grant ranges authorized by system
  configuration. Missing helpers fail the start; there is no single-ID
  fallback.
- The parent verifies the child is in a different user namespace, invokes the
  helpers against that child PID, writes `deny` to `/proc/<pid>/setgroups`
  before `gid_map`, reads back `uid_map`, `gid_map` and `setgroups`, and
  compares every extent. The child blocks on a pipe until this succeeds, then
  verifies from inside the namespace that its UID/GID are 0, that container 0
  maps to the expected non-root host ID, that no mapping uses host ID 0, and
  that setgroups is denied. Any failure aborts and kills/reaps the `unshare`
  process tree; the workload is never launched.
- Rootless storage no longer auto-falls back to `sudo cardinal helper-mount`
  (`DetectStorageDriver`, `MountOverlayWithFallback`).

**Consequence of `setgroups=deny`:** inside a rootless namespace
`setgroups(2)` returns `EPERM` permanently. Processes cannot change
supplementary groups, so images or tools that depend on `setgroups`/`newgrp`
can fail. This is required for the unprivileged mapping path and is recorded as
`T-20`. A user namespace does not eliminate shared-kernel risk: a kernel,
namespace or helper bug can still compromise the host. R1 behavior is not yet
verified on a Linux kernel in this workspace.

## Rootless ownership translation (R2)

**Partial:** implemented in the rootless ownership, init and backup/restore
paths; Linux kernel execution is NOT RUN on the Windows workspace and R3/R5
still block full rootless start.

- Pure translation helpers in `internal/userns/ownership.go` map container IDs
  to host IDs (`0` to the invoking euid, `x > 0` to the subordinate range) and
  back. Unmapped IDs fail closed. A single-ID map is refused when the image or
  `--user` identity is non-root; there is no implicit fallback.
- Rootless start validates the resolved image/`--user` identity against the
  mapping plan before spawning init. Rootless init repeats the check from
  `/proc/self/uid_map`/`gid_map` before chown or setuid.
- Named volumes receive ownership changes only inside the rootless user
  namespace and fail closed on chown errors. Bind and NFS mounts are never
  chowned. Secret/config files with configured UID/GID are chowned by rootless
  init inside the user namespace instead of the unprivileged host parent.
- Rootless backups translate host ownership to container-relative IDs for
  writable data and named volumes. Bind mounts never produce ownership
  changes. Rootless restore validates archive IDs against the plan and applies
  them through a mapped user namespace helper (`newuidmap`/`newgidmap`, no host
  root); rootful restore applies archive IDs directly. Restoring a rootful
  backup with IDs outside the rootless subordinate range fails closed.
- Mapping validation is used for running-container exec profiles; rootless
  `exec` namespace entry remains a lifecycle follow-up. Rootful containers
  keep direct ownership behavior and do not create a user namespace.

## Rootless delegated cgroups (R4)

**Partial:** implemented for the rootless start path; rootless execution is
still blocked by ownership, storage and networking prerequisites (`T-14`,
`T-15`). Rootful cgroup setup is unchanged.

- Cardinal reads `/proc/self/cgroup`, requires the cgroup v2 unified entry and
  checks that the delegated base directory, `cgroup.procs` and
  `cgroup.subtree_control` are writable before changing anything.
- It never enables controllers in a cgroup that contains unrelated processes
  and rejects a shared base even when controllers are already enabled. If the
  delegated base has only the Cardinal process, Cardinal first moves itself to
  a `cardinal-manager` child, verifies the move, enables only the required
  controllers (`pids` always; `memory`/`cpu` only for requested limits), and
  creates per-container leaves under `<base>/cardinal/<id>`. Missing
  controllers, shared cgroups, failed writes or failed verification abort the
  start. The container leaf is configured before init is released from the
  user namespace gate, so a child cannot fork outside the configured cgroup.
- Limits (`memory.max`, `cpu.max`, `pids.max`) and PID attachment are
  verified; cleanup kills remaining processes and removes only the container
  leaf. The manager cgroup stays for the Cardinal process lifetime.
- R4 behavior on a real delegated Linux cgroup was not executed in the R4
  Windows workspace; only pure planning/parsing tests ran and Linux targets
  were cross-compiled.

## `no_new_privs`

`PR_SET_NO_NEW_PRIVS` is always set in `InitContainer`. The persisted/API flag
is accepted for compatibility but cannot turn the protection off. Seccomp
application also sets it before `PR_SET_SECCOMP`, as the kernel requires.

## Seccomp

**Implemented:** a default seccomp profile is applied to every container start.

- `DefaultSeccompProfile()` is allow-by-default. Only the deny-list in
  `deniedSyscalls` returns `EPERM`.
- The deny-list covers mount/namespace escape primitives, kernel module and
  reboot calls, cross-process memory/trace calls, keyring calls, BPF/perf/
  userfaultfd, clock/hostname changes, swap/log/raw I/O, and
  `open_by_handle_at`/`name_to_handle_at`.
- `buildSeccompProgram` resolves names per architecture, rejects a native-arch
  mismatch, and blocks the x32 syscall range on amd64.
- A deny-by-default profile that resolves zero rules is refused rather than
  installed.
- The filter is installed last, immediately before `execve`, because the
  read-only rootfs remount before it needs `mount(2)`.
- Failure to install the filter aborts container start.
- `CARDINAL_SECCOMP=0` is the explicit escape hatch. It logs a warning and
  starts the container without syscall confinement.

**Not supported:** custom `--seccomp-profile` files. `startInternal` refuses
them with an "not enforced yet" error instead of silently ignoring the request.
Shipping and applying arbitrary profiles remains **planned**.

**Residual risk:** the default profile is a deny-list, not a complete
allow-list. It reduces known escape primitives but does not restrict every
syscall a compromised workload can reach.

## AppArmor and SELinux

**Planned / not applied.** `--apparmor-profile` is rejected at start for the
same fail-closed reason as custom seccomp profiles. An AppArmor template exists
in `internal/container/apparmor.go`, but no profile is loaded or attached.
SELinux labeling is not implemented.

## Mount and host-path policy

`validateBindSource` requires an absolute host path, resolves symlinks, and
calls `IsProtectedHostPath`. The default blocklist includes:

- `/`, `/bin`, `/boot`, `/dev`, `/etc`, `/home`, `/lib`, `/lib64`, `/media`,
  `/mnt`, `/opt`, `/proc`, `/root`, `/run`, `/sbin`, `/sys`, `/usr`, `/var`;
- `/var/lib/cardinal`, `/var/run/cardinal`;
- Docker, Podman, and containerd runtime sockets;
- credential directories such as `/.ssh`, `/.aws`, `/.kube`, `/.docker`,
  `/.gnupg`, `/.netrc`.

Container mount targets are cleaned and rejected if they are `/`, `.`, or
escape the container root.

`CARDINAL_ALLOWED_HOST_PATHS` is a colon-separated operator override. It is an
escape hatch, not a security improvement: every path added there becomes
mountable by any container the operator can start.

## Namespace init hardening

`InitContainer` performs, in order:

1. hostname, chdir to the merged rootfs, exec-helper preparation;
2. `pivot_root`, unmount and delete `.old_root`;
3. rootful: mount `proc`, `devtmpfs`, `sysfs`, `devpts`; rootless: prepare a
   minimal `/dev` tmpfs with bind-mounted host pseudo-devices before
   `pivot_root`, never mount `devtmpfs`, then mount `proc`, required `sysfs`
   (fail closed) and a `devpts` new instance (`newinstance,ptmxmode=0666,mode=0620`);
4. rootful: `PruneDevtmpfs` to a pseudo-device allowlist; rootless `/dev`
   contains only the bind-mounted pseudo-devices and standard symlinks;
5. reject sysctls outside the `net.*` namespace-scoped allowlist;
6. remount `/proc/sys` and `/sys` read-only fail-closed (a failure aborts
   container start in both modes);
7. rootful: `ApplyDeviceRestrictions` through `mount(8)` (`/dev/shm` 64 MiB
   `noexec,nosuid,nodev`, `/dev/mqueue` `noexec,nosuid,nodev`); rootless:
   `ApplyRootlessDeviceRestrictions` uses direct syscalls for `/dev/shm` and
   `/dev/mqueue` (`noexec,nosuid,nodev`; `/dev/shm` hardening failure aborts);
8. apply capabilities, switch user, set `no_new_privs`;
9. optional read-only rootfs, ulimits, environment injection;
10. apply seccomp, then `execve`.

Device restrictions, cgroup setup, and disk limits are **fail-closed**: a
failure aborts the start. Device-node creation is denied by seccomp
(`mknod`/`mknodat`) and `MKNOD` is refused by the dangerous-capability gate.

## Filesystem and image intake

- Image extraction rejects path traversal, unsafe links, block/char devices,
  hardlinks, NUL bytes, self-referencing symlinks, duplicate metadata, and
  exceeds entry/size caps (100k entries, 4 GiB per entry, 16 GiB total).
- Dockerfile `COPY` stays inside the build context and rejects source links,
  special files, and symlink destinations.
- Backup restore uses `SafeBackupPath` and `RejectBackupSymlinkAncestors` to
  keep archive entries inside the staging directory and to reject symlinked
  ancestors.
- Backup archives get a `.sha256` checksum sidecar and a required `.hmac`
  HMAC-SHA256 sidecar. Restore refuses unauthenticated archives unless
  `--allow-unverified` is passed. `--encrypt` produces authenticated, chunked
  AES-256-GCM output using `CARDINAL_BACKUP_KEY`.

## API security

`StartServerWithTLS` refuses to serve without a Bearer token on **every** bind,
including loopback. The middleware order is:

`host guard → CORS → per-IP rate limiter → Bearer auth → JSON content type → routes`

- Tokens are compared with `crypto/subtle.ConstantTimeCompare`.
- `Authorization` must be exactly `Bearer <token>`; a query parameter or raw
  token is rejected.
- CORS allows localhost origins plus `CARDINAL_CORS_ORIGINS`.
- Request bodies are capped at 8 MiB; the server sets read, write, idle, and
  header timeouts.
- `/metrics` is behind auth unless `CARDINAL_METRICS_REQUIRES_AUTH=0`.
- TLS is opt-in with `--tls-cert`/`--tls-key`.

**Residual risk:** plain HTTP is the default; a token sent over plain HTTP is
visible to anyone who can observe the network.

## Cluster security

Cluster peer RPCs use HTTPS with mutual TLS. The node certificate must carry
both `serverAuth` and `clientAuth` and chain to the membership CA. Join is the
only operation that may introduce a new identity; every other membership
change requires an active member certificate. Peer addresses must match
persisted members or `--trusted-peer` entries. `cluster init --serve` and
`cluster join --serve` refuse to start without TLS. Peer RPC also still
requires the API bearer token (`requireClusterToken`).

## Registry and egress policy

- The registry allowlist is **strict by default**. The built-in list is Docker
  Hub, `ghcr.io`, `quay.io`, and `gcr.io`; operators extend it through
  `CARDINAL_REGISTRY_ALLOWLIST`, the on-disk allowlist, or
  `CARDINAL_REGISTRY_BLOCKLIST`.
- `CARDINAL_REGISTRY_STRICT=0` disables the gate and is a deliberate downgrade.
- `checkRegistryHostNotInternal` refuses loopback, private, link-local,
  unspecified, and `.localhost` registry hosts unless
  `CARDINAL_ALLOW_INSECURE_REGISTRY=1`.
- Plain-HTTP registries require the same opt-in.
- Bridge networks drop egress to `169.254.0.0/16` in FORWARD and to
  `127.0.0.0/8` in INPUT.
- `--network-policy <file.json>` installs a per-container firewall chain on the
  container's veth (`CARDINAL-C-<id>`): rules are validated before any
  mutation, established return traffic is accepted, and the chain ends in a
  default DROP. The chain is removed on stop. Iptables behaviour has not yet
  been exercised on a live host.
- Host `127.0.0.1:<published-port>` connections are source-NATed to the bridge
  gateway in POSTROUTING, and `route_localnet` is enabled only on cardinal
  bridge interfaces so the de-NATed reply is delivered. Two INPUT guards keep
  the relaxation safe: bridge traffic with a loopback source is dropped, and
  bridge traffic to `127.0.0.0/8` is dropped unless conntrack reports
  `ESTABLISHED,RELATED`. Both exempt tracked flows because reverse NAT restores
  a published-port reply to `127.0.0.1 -> 127.0.0.1`. If a guard cannot be
  installed, `route_localnet` stays off for that bridge.
- `CARDINAL_ROUTE_LOCALNET=1` is a broader opt-in that sets
  `net.ipv4.conf.all.route_localnet=1`. It is not needed for published ports
  and widens loopback routing outside the guarded bridge path.

## Auditing and diagnostics

- `--audit-log` initializes a JSON-lines audit log under
  `<data-dir>/audit/audit-YYYY-MM-DD.log`.
- `cardinal doctor` and `cardinal security check` are read-only diagnostics;
  `--strict` turns warnings into a non-zero exit.

## What is not protected

- A kernel, namespace, overlay, cgroup, or runtime bug can still compromise the
  host.
- Rootful containers still have no user namespace by default and run as host
  uid 0. Rootless containers map container ID 0 to the invoking non-root host
  ID, but the full rootless path is not functional yet.
- No device cgroup allowlist, hence the deliberate `MKNOD` exclusion.
- No custom seccomp profiles, AppArmor enforcement, or SELinux labeling.
- `CARDINAL_SECCOMP=0`, `CARDINAL_REGISTRY_STRICT=0`, and
  `CARDINAL_ALLOWED_HOST_PATHS` are operator-controlled downgrades.
- Secret management is environment-based; there is no vault integration.

## Verification

| Check | Command |
|---|---|
| Capability/policy unit tests | `go test ./internal/container/ -run 'Policy|Dangerous|Cap' -count=1` on Linux |
| Seccomp unit tests | `go test ./internal/container/ -run Seccomp -count=1` on Linux |
| API auth/TLS tests | `go test ./internal/api/ -count=1` on Linux |
| Host-path tests | `go test ./internal/container/ -run HostPath -count=1` on Linux |
| Static audit | `sh scripts/audit.sh` |

Cross-compilation on Windows proves the code builds; it does not prove these
controls work on a Linux kernel.
