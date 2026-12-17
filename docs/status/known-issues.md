<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Known issues and documentation drift

This file records places where documentation and code disagree, plus known
technical gaps. It is a register, not a roadmap. Label each item with the fact
status from the root `AGENTS.md` and point to evidence.

Last reviewed: 2026-12-17, branch `arena/6b17a562-cardinal` (baseline `763f1ebc`). Items marked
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

- **Status:** Partial.
- **Evidence:** `RootlessNetworkBackend` returns `pasta`, but
  `SetupRootlessNetwork` returns an error for it and asks for `slirp4netns`.
- **Impact:** a host with only `pasta` cannot use rootless bridge networking.
- **Action:** wire `pasta` or remove it from the detection list.

### T-11 — Plain HTTP is the API default

- **Status:** Implemented default.
- **Evidence:** TLS requires both `--tls-cert` and `--tls-key`.
- **Impact:** a Bearer token sent over plain HTTP is visible on the network.
- **Action:** document TLS for any non-loopback deployment; consider requiring
  TLS for external binds.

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
