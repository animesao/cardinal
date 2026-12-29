<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Runtime architecture

This document covers image handling, container creation and start, namespaces,
storage, cgroups, networking, lifecycle, rootless mode, and compose-style
`up`/`down`. Security policy is summarized here and detailed in
[`security.md`](security.md).

## Entry points

- `main.go` calls `cmd.Execute()`; both are Linux-only.
- `cmd.NewRoot()` builds the cobra tree and registers commands from
  `cmd/cobra_commands.go`.
- Most commands forward raw arguments to a legacy `func Command(args []string)`
  handler that parses flags with the standard library `flag` package.
- `cardinal init <id> <merged>` is the in-namespace init process. It is an
  implementation command, not a user interface.

## Images

### Pull and store

`internal/image/pull.go` implements an OCI/Docker Registry v2 client:

1. Parse `name[:tag]` (`parseRef` defaults the tag to `latest`).
2. Run the registry allowlist gate and the internal-host/SSRF check before any
   network contact.
3. Obtain a Bearer token. `allowedTokenHosts` restricts which `realm` hosts may
   issue tokens for a given registry.
4. Resolve a manifest or manifest list for the requested platform
   (`linux/amd64` by default, `--platform` supported).
5. Download the config blob and each layer, verifying the digest of every blob.
6. Cache layers under the state directory and extract them into the image
   rootfs.

Images are considered present when `image.json` exists in
`<data-dir>/images/<name>/<tag>/`. `internal/image/store.go` also reads legacy
`manifest.json` metadata for older installations. Removing an image removes its
directory tree.

`internal/image/verify.go` re-checks stored image metadata and layer digests for
`cardinal verify`. `push.go` performs the upload path and also enforces the
registry allowlist.

### Build

`internal/builder` parses a Dockerfile and applies supported instructions. The
parser handles continuations, shell-word splitting, exec-form JSON arrays,
`ARG`, `ENV`, `COPY`, `RUN`, `WORKDIR`, `USER`, `EXPOSE`, `VOLUME`, `LABEL`,
`HEALTHCHECK`, `ENTRYPOINT`, `CMD`, `SHELL`, `STOPSIGNAL`, and multi-stage
`FROM`. Build sources and destinations pass through
`internal/builder/security.go`, which rejects symlink escapes and paths outside
the build context/rootfs. Build `RUN` steps execute in the build environment,
not in the host environment (`buildEnvironment`).

## Container create and start

The authoritative path is `internal/container/start.go`
(`Start` → `startInternal`) plus `internal/container/init.go`
(`InitContainer`).

### Host-side sequence

1. Serialize lifecycle operations with `lifecycleMu`.
2. Reject a container that is already running.
3. Reject custom `SeccompProfile` and `AppArmorProfile` values. They are not
   enforced yet, so accepting them would be a silent security downgrade.
4. Release a stale IP allocation left by a host crash.
5. Ensure the state directory layout exists.
6. Reject user-defined bridge networks in rootless mode.
7. Prepare the filesystem:
   - image rootfs is the lower layer;
   - `<data-dir>/overlay/<id>/upper` and `work` are the writable layers;
   - `<data-dir>/overlay/<id>/merged` is the mount point;
   - if `--disk` is set, a loop-backed ext4 image is created/mounted at
     `<data-dir>/overlay/<id>/data` and the overlay upper/work live inside it;
   - bind mounts, named volumes, tmpfs, and NFS specs are mounted into the
     merged tree.
8. Build the `unshare` command:
   `unshare --fork --pid --mount --uts --ipc --kill-child [--net] <binary> init <id> <merged>`.
   `--net` is omitted for `--network host`. In rootless mode `--user` is added
   and the parent loads a validated mapping plan from `/etc/subuid` and
   `/etc/subgid` before filesystem setup; rootful arguments are unchanged.
9. Set up stdio/log pipes and handshake pipes. Rootless starts a user-namespace
   gate: init signals readiness, blocks before any privileged setup, the parent
   applies and verifies UID/GID maps via `newuidmap`/`newgidmap`, verifies them
   from inside the namespace, then releases init. For bridge networking a
   network readiness handshake keeps the workload from running before the veth
   is moved into its namespace.
10. Start the init process, resolve the namespaced child PID, map and verify
    its IDs (rootless), then record namespace inode identities. Mapping or
    handshake failures abort the start and kill/reap the `unshare` tree.
11. Create the cgroup, move the init PID into it, apply memory/CPU limits, and
    save the cgroup path.
12. Attach the container to a bridge, allocate an IP, move the veth, and install
    port forwarding.
13. Persist the container JSON and start monitoring.

### In-namespace sequence (`InitContainer`)

1. In rootless mode, run the user-namespace gate before loading state: announce
   readiness, block until the parent releases it after verified mapping, then
   verify container UID/GID 0 maps to the invoking host ID, no mapping uses
   host ID 0, and `/proc/self/setgroups` is `deny`. Then load container state
   and wait for the network handshake.
2. Read the image config if present.
3. Set the hostname, `chdir` into the merged root, provision the exec helper.
   In rootless mode, prepare the minimal `/dev` before `pivot_root` while host
   `/dev` is still visible: a small tmpfs plus bind mounts of host
   `/dev/{null,zero,full,random,urandom,tty}` and standard symlinks. Then
   `pivot_root` into the merged tree.
4. Mount filesystems. Rootful: `proc`, `devtmpfs`, `sysfs`, and `devpts`;
   create `/dev`, `/sys`, `/dev/pts`, and `/tmp` with expected modes. Rootless:
   `proc`, required `sysfs` (explicit error if the kernel or network namespace
   ownership does not allow it), and a required `devpts` new instance
   (`newinstance,ptmxmode=0666,mode=0620`); `devtmpfs` is never mounted.
5. Prune `devtmpfs` to pseudo-devices in rootful mode so a container does not
   inherit host disks, KVM, or other device nodes. Rootless `/dev` is already
   minimal and is not pruned.
6. Apply only allowlisted namespaced sysctls (`allowedContainerSysctl`).
7. Remount `/proc/sys` and `/sys` read-only fail-closed in both modes.
8. Rootful: apply device restrictions through `mount(8)` (`/dev/shm` tmpfs
   `size=64M,noexec,nosuid,nodev`, `/dev/mqueue` `noexec,nosuid,nodev`,
   best-effort read-only `/proc/sys` and `/sys`). Rootless: apply `/dev/shm`
   and `/dev/mqueue` with direct syscalls; both mounts are mandatory and a
   hardening remount failure on `/dev/shm` aborts the start.
9. Apply the capability set and bounding-set drops.
10. Switch UID/GID when `--user` is set.
11. Set `no_new_privs` unconditionally.
12. Remount `/` read-only when requested.
13. Apply ulimits, inject `CARDINAL_*` environment variables, and write
    `/cardinal/{info,env,help}` helper scripts.
14. Apply the default seccomp filter immediately before `exec` (fail-closed).
15. Exec the startup script if supplied; otherwise exec the image entrypoint/CMD.

Ordering matters: seccomp is last because the read-only remount and `/proc`
setup themselves need syscalls that the default profile denies.

## Namespaces and cgroups

- Namespaces: PID, mount, UTS, IPC, and (unless `--network host`) network.
  Rootful containers still create no user namespace. The rootless path adds a
  user namespace with subordinate UID/GID mappings and a verified init gate
  (`buildUnshareCmd`, `internal/container/userns.go`; R1, see `T-12`).
- Namespace inode numbers are recorded in container JSON for later `exec`,
  `attach`, and validation.
- cgroups use v2 when `/sys/fs/cgroup/cgroup.controllers` exists:
  - memory: `memory.max`
  - CPU: `cpu.max` with a 100 ms period
  - PID and I/O controllers are enabled for accounting
  - the init PID is written to `cgroup.procs`
- Rootful setup is unchanged: it uses `/sys/fs/cgroup/cardinal/<id>`.
- Rootless setup (R4) discovers the current cgroup v2 path from
  `/proc/self/cgroup` and requires a delegated cgroup where `cgroup.procs`,
  `cgroup.subtree_control` and the directory are writable
  (`internal/container/cgroup_delegation.go`). It never writes to unrelated
  cgroups. If required controllers are not enabled in the delegated base and
  Cardinal is its only member, Cardinal moves itself into a
  `cardinal-manager` child before enabling controllers. If any other process
  shares the cgroup, the start fails closed even when controllers are already
  enabled; the error includes a `systemd-run --user --scope -p Delegate=yes` /
  service `Delegate=yes` hint. Container leaves live under
  `<delegated-base>/cardinal/<id>`; `pids` is always required, `memory`/`cpu`
  are required only when limits are requested.
- Cgroup setup is fail-closed: a missing cgroup v2, a missing controller, a
  controller that cannot be enabled, a failed limit write, or a PID that does
  not attach aborts the start (`setupContainerCgroup` /
  `setupContainerResources`). Delegated controllers and the manager child are
  prepared before `unshare` is spawned, so `unshare` and helper processes
  inherit the manager cgroup and the delegated base stays empty. For rootless
  starts, the container leaf is configured while init is still blocked on the
  user namespace gate; init is released only after limits and PID attachment
  are verified, so children cannot start outside the container cgroup.
- Cleanup kills remaining cgroup processes before removing the per-container
  cgroup leaf; the delegated base and manager cgroup are not removed.

## Networking

Default bridge:

- bridge `cardinal0`, CIDR `10.0.2.0/24`, gateway `10.0.2.1`;
- `EnsureBridge` creates the bridge, the container-egress MASQUERADE rule, the
  loopback MASQUERADE (`127.0.0.0/8` → bridge subnet), FORWARD accepts, and the
  link-local egress drop for `169.254.0.0/16`;
- a host `127.0.0.1:<published-port>` connection is source-NATed to the
  gateway, so the container replies to the gateway instead of routing its
  SYN-ACK to its own loopback;
- `route_localnet` is enabled per bridge interface
  (`net.ipv4.conf.<bridge>.route_localnet`), not globally, so the de-NATed
  reply whose destination is `127.0.0.1` is delivered. Two guards are
  installed first: bridge traffic with a loopback source is dropped (spoof
  protection), and bridge traffic to `127.0.0.0/8` is dropped unless conntrack
  reports `ESTABLISHED,RELATED`. Both exempt tracked flows because reverse NAT
  restores a published-port reply to `127.0.0.1 -> 127.0.0.1`. If a guard
  cannot be installed, `route_localnet` stays off for that bridge;
- IP allocations are tracked in `<data-dir>/networks/ips.json`;
- each container gets a veth pair (`ve<id>` / `vc<id>`), moved into its netns;
- published ports use iptables DNAT, with a `socat` fallback when the firewall
  path is unavailable.

User-defined networks (`cardinal network create`) get their own bridge, subnet,
allocation state, and firewall rules. `--isolated` applies a default-deny
policy between containers using dedicated iptables chains. Rootless mode
supports bridge/host/none but rejects user-defined bridge networks at start.

DNS records for container/service names are maintained in
`internal/orchestrator/dns.go`; a lightweight UDP DNS server answers service
lookups. Normal container `/etc/resolv.conf` generation is handled in
`internal/container/dns.go`.

## Lifecycle, restart, health, logs

- `start.go` owns start, monitoring, restart policy (`no`, `always`,
  `on-failure`, `unless-stopped`), restart delay, max attempts, and crash-loop
  window.
- `finalizeStopped` releases DNS, network, console, and cgroup resources exactly
  once, persists `Stopped`, and decides whether to restart.
- Healthchecks run as goroutines and use `exec` inside the container's
  namespaces; failures affect container status and service dependency checks.
- Logs are files under `<data-dir>/logs/<id>.log`; `logs -f` streams them.
- `exec`, `attach`, `console`, `cp`, and `fs` operations enter the recorded
  namespaces instead of opening a daemon socket.
- The optional `supervisor` re-attaches to containers after a host reboot or
  CLI exit, using persisted state.

## Rootless mode

Rootless mode is `Partial` and **not functional** today. Stage R1 (2026-12-29)
implemented the user namespace foundation:

- a non-root start adds `--user` to the namespace launcher and loads a mapping
  plan from configured `/etc/subuid`/`/etc/subgid` ranges (container ID 0 maps
  to the invoking host UID/GID; container IDs starting at 1 map to the
  subordinate ranges);
- `newuidmap`/`newgidmap` are invoked with argument arrays against the
  namespaced child PID, never the launcher PID, and the parent reads back and
  verifies both maps; `setgroups` is written `deny` before `gid_map`;
- init is gated until mapping is verified and then verifies its own UID/GID 0,
  maps and setgroups policy before any privileged setup;
- validation rejects host ID 0 mappings, non-root identity failures, empty,
  overlapping, duplicate, overflowing or mismatched subordinate ranges;
- the rootless path never invokes `sudo cardinal helper-mount` as a fallback.

Stage R4 (2026-12-29) added delegated cgroup v2 support for rootless starts:

- the current cgroup v2 path is discovered from `/proc/self/cgroup`; the
  delegated base must be writable and expose the required controllers;
- `pids` is always enabled; `memory` and `cpu` are enabled when limits are
  requested; unavailable controllers fail closed;
- if the delegated base has only the Cardinal process, Cardinal moves itself
  to `<base>/cardinal-manager` before enabling controllers, then creates
  `<base>/cardinal/<id>` leaves; shared or unrelated cgroups are never
  modified and fail closed;
- limits and PID attachment are verified like the rootful path, and cleanup
  removes the per-container leaf;
- `cardinal doctor` reports delegated readiness and distinguishes missing
  cgroup v2, missing delegation, missing controllers and a blocked cgroup.

Rootful cgroup setup (`/sys/fs/cgroup/cardinal/<id>`) is unchanged.

T-17 rootless init mount handling (2026-12-29, partial):

- `InitContainer` detects the rootless handshake and sets up a minimal `/dev`
  tmpfs before `pivot_root`, with bind mounts of host pseudo-devices and
  standard symlinks; it never mounts or prunes `devtmpfs` in rootless mode;
- `devpts` is mounted as a new instance in rootless mode; `sysfs` remains
  required and fails closed with an explicit message;
- `/proc/sys` and `/sys` read-only remounts are fail-closed in both modes;
- rootless `/dev/shm` and `/dev/mqueue` restrictions use direct syscalls, not
  `mount(8)`; rootful init keeps its existing mount sequence;
- the mount plan is platform-neutral in `internal/initmount` with unit tests,
  and Linux tests cover rootless init detection and `/dev` target validation.
  Kernel execution was NOT RUN on the Windows host, and rootless start is still
  blocked by R3/R5.

R2 ownership translation (2026-12-29, partial):

- `internal/userns/ownership.go` translates container IDs to host IDs and back
  (`0 <-> euid`, `x > 0 <-> subordinate range`), rejects unmapped IDs, and
  refuses a single-ID map when an image or `--user` identity is non-root; unit
  tests run on any OS and pass on Windows;
- image `USER` is copied into container state when no explicit user is set;
  rootless start validates the resolved user against the mapping plan before
  spawning, and rootless init validates it again against `/proc/self/uid_map`
  and `gid_map` before chown or setuid;
- rootless init applies named-volume ownership inside the user namespace and
  fails closed if the configured user is unmapped or chown fails; bind and NFS
  mounts are never chowned; secret/config ownership is also applied inside the
  user namespace;
- backups translate host ownership to container IDs for writable data and
  named volumes; bind mounts keep host metadata and are never chowned. Restore
  records archive ownership in a staging manifest, validates it against the
  plan, and applies it directly in rootful mode or through a mapped user
  namespace helper in rootless mode; cross-mode restores require archive IDs
  to fit the target mapping (rootful -> rootless) or use container IDs
  (rootless -> rootful);
- Linux kernel execution, the #2–#6 matrix and the backup/restore ownership
  round trip were NOT RUN on the Windows host; the Linux ownership tests were
  compiled only. `fs` and `stats` expose no numeric owner fields, and `cp`
  archives are produced/consumed inside the container view; rootless exec
  mapping validation is present, but full rootless `exec` namespace entry is
  still part of lifecycle follow-up.

The following rootless blockers remain (`T-13`–`T-19` in
`docs/status/known-issues.md`):

- R2 Linux verification and remaining host-tool checks remain open (full
  rootless start is blocked by R3/R5);
- rootless storage selection is not implemented (VFS copy replaces the removed
  privileged fallback and still runs without explicit consent; FUSE is not
  supervised);
- rootless networking is not implemented (`SetupRootlessNetwork` still blocks
  on `slirp4netns` with `CombinedOutput`; `pasta` is detected but not wired;
  port-forward failures still warn);
- R4 kernel behavior was not verified on a Linux host in the R4 Windows
  workspace; see `docs/work/active/rootless-runtime-r4-cgroups-handoff.md`.
- T-17 kernel behavior was not verified on a Linux host in the T-17 Windows
  workspace; see `docs/work/active/rootless-runtime-t17-init-mounts-handoff.md`.

User-defined bridge networks are rejected fail-closed and stay rejected until
rootless networking isolation is implemented. The R1 kernel behavior has not
been verified on a Linux host in the R1 Windows workspace; see
`docs/work/active/rootless-runtime-r1-userns-handoff.md`.

## Compose and config

`internal/config` loads either `cardinal.toml` or a compose YAML file
(`LoadConfigOrCompose`). It supports:

- `.env` loading and `${VAR}` interpolation;
- `env_file` as a scalar or list;
- ports, volumes (short and long syntax), networks, healthchecks;
- `depends_on` with `service_started`, `service_healthy`, and
  `service_completed_successfully`;
- deploy resources, restart policy, update config, placement;
- top-level secrets/configs, materialized into container secret/config mounts.

`cmd/up.go` topologically sorts services by `depends_on`, pulls images, creates
or reuses containers, waits for dependencies, and starts them. `cmd/down.go`
stops and removes the selected containers and networks.

## Key source files

| Concern | File |
|---|---|
| Start orchestration | `internal/container/start.go` |
| In-namespace init | `internal/container/init.go` |
| Capabilities and ulimits | `internal/container/init.go` |
| Seccomp | `internal/container/seccomp.go` |
| Overlay and disk limits | `internal/container/overlay.go` |
| cgroups | `internal/container/cgroup.go` |
| Namespace validation | `internal/container/namespace.go` |
| Host-path blocklist | `internal/container/hostpath.go` |
| Networking | `internal/network/*.go` |
| Image pull/store | `internal/image/*.go` |
| Builder | `internal/builder/*.go` |
| Compose/config | `internal/config/*.go` |
| Lifecycle tests | `internal/container/lifecycle_test.go`, `lifecycle_e2e_test.go` |

## Verification

Linux-only:

```sh
go test ./internal/container/... ./internal/network/... ./internal/image/... ./internal/builder/... -count=1
```

Privileged behavior (namespaces, overlay, cgroups, iptables) is covered by
`.github/workflows/e2e.yml`; a compile-only check is not runtime verification.
