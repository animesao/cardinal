<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Handoff: Cardinal Runtime 3.0 — R2 UID/GID and filesystem ownership

- **Task:** [`rootless-runtime-r2-ownership.md`](rootless-runtime-r2-ownership.md)
- **Status:** `Partial` (ownership translation implemented and cross-built;
  Linux kernel behavior NOT RUN on this Windows host)
- **Date:** 2026-12-29
- **Branch:** `work/rootless-runtime-r2-ownership` (based on `81d0495` on the
  T-17 branch; fast-forwarded into `main` and pushed to `origin/main`)
- **Commit:** final R2 commit on this branch (see `git log` for
  `runtime: add rootless ownership translation (R2)`)
- **Agent / author:** Buffy

## What changed

| File | Change |
|---|---|
| `internal/userns/ownership.go` | Pure container/host ID translation in both directions, `HasSubordinateIDs`, actionable unmapped-ID errors, single-ID refusal for non-root IDs, archive host-to-container ownership translation |
| `internal/userns/ownership_test.go` | Platform-neutral tests for round trips, multiple extents, unmapped IDs, single-ID refusal and archive ownership translation |
| `internal/container/rootless_ownership.go` | Rootless user validation helpers, init map validation, exec map validation, rootless secret ownership, restore ownership direct/rootless helper, internal helper entry point |
| `internal/container/create.go` | Copies image `USER` into container state when no explicit user is set |
| `internal/container/init.go` | Image `USER` fallback for older containers; validates mapped user and applies secret ownership in rootless init; named-volume chown fails closed in rootless mode while rootful warnings stay unchanged |
| `internal/container/secrets.go` | Skips host-side secret chown in rootless mode; rootless init applies ownership inside the mapped user namespace |
| `internal/container/start.go` | Validates resolved rootless container user after filesystem setup, aborts cleanly on error; `abortStart` tolerates nil command |
| `internal/container/execprofile.go` | Validates exec profile UID/GID against the running container's user namespace maps in rootless mode |
| `main.go` | Dispatches the internal userns ownership helper before the CLI; normal CLI path unchanged |
| `cmd/backup.go` | Rootless backups translate host ownership to container IDs for writable data and named volumes (bind mounts keep host metadata and are never chowned); extraction records ownership in a staging manifest; restore validates and applies ownership, with bind data excluded |
| `cmd/backup_ownership_test.go` | Linux tests for ownership manifest extraction, invalid ownership rejection, rootless archive translation and bind no-chown collection (compiled, NOT RUN) |
| `internal/container/ownership_linux_test.go` | Linux tests for rootless user/restore validation and a real rootless ownership round-trip helper test (compiled, NOT RUN); `TestMain` dispatches the internal helper in the test binary |
| `internal/container/AGENTS.md` | Adds `rootless_ownership.go` and ownership invariants |
| `cmd/doctor.go` | Rootless detail now lists R2 ownership translation and R3/R5 blockers |
| Docs | `runtime.md`, `security.md`, `en/ru usage.md`, `known-issues.md` (`T-12`, `T-17`, `T-18`, `T-20`), `plans/rootless-runtime-3.0.md` R2 status |

## Ownership translation implemented

1. Mapping: container `0` maps to host euid/egid; container `x > 0` maps to
   `subuid_start + x - 1` (and likewise for GIDs, including multiple ranges).
   Reverse lookup translates host ownership back to container IDs.
2. Validation: unresolved or long IDs fail; a map containing only container 0
   is refused with an explicit "single-ID ... subordinate ..." error when the
   image `USER` or `--user` identity is non-root.
3. Start/init: image `USER` is honored when `--user` is empty; start validates
   the resolved user against the plan before spawning; rootless init validates
   against `/proc/self/uid_map`/`gid_map` before chown/setuid.
4. Rootless init: named volumes are chowned to the configured user inside the
   user namespace with fatal errors; bind/NFS mounts are never touched. Secret
   and config files with configured UID/GID are chowned by rootless init inside
   the user namespace.
5. Backups: rootless archive entries for writable data and named volumes carry
   container-relative UID/GID. Bind mount trees keep host metadata and are never
   translated or chowned. Unmapped host owners fail archive creation with an
   actionable error.
6. Restore: extraction records archive UID/GID per path in a private staging
   manifest. Rootful restore applies archive IDs directly (`Lchown` then
   `Chmod` to preserve mode bits). Rootless restore validates archive IDs
   against the current plan and runs an internal helper in a mapped user
   namespace (via `newuidmap`/`newgidmap`, no host root) to apply ownership.
   Bind data produces no ownership changes. Rootless -> rootful and rootful ->
   rootless restores work when archive IDs fit the target mapping; unmapped
   IDs fail closed.
7. Exec profiles validate the resolved UID/GID against the running container's
   user namespace maps in rootless mode. Full rootless `exec` namespace entry
   remains lifecycle follow-up.
8. Rootful paths: rootful mount/init behavior, cgroup layout and ownership
   behavior stay compatible; only restore now actually preserves archive
   ownership, and image `USER` is now applied as intended.

## Verification actually run

| Command | Result |
|---|---|
| `gofmt -l <changed Go files>` | no output (formatted with `gofmt -w`), exit 0 |
| `go test ./internal/userns ./internal/initmount ./internal/cgroupv2 ./internal/network/... -count=1` | all packages `ok`, exit 0 |
| `GOOS=linux GOARCH=amd64 go build ./...` | exit 0 |
| `GOOS=linux GOARCH=amd64 go vet ./...` | exit 0, no output |
| `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 (tests compile; binary not run) |
| `GOOS=linux GOARCH=amd64 go test -c ./cmd -o <tmp>` | exit 0 (tests compile; binary not run) |
| `sh scripts/sync-docs-version.sh --check` | `Documentation version markers are synchronized to 2.5.1`, exit 0 |
| `python3 scripts/check-docs-links.py` | `checked 289 local links, all targets resolve`, exit 0 |
| `sh scripts/audit.sh` | `WARN: 2, FAIL: 0`, exit 0 (pre-existing warnings: docs/compose placeholder password, stale coverage.out) |

## Verification not run

| Check | Reason | How to run it |
|---|---|---|
| `go test ./internal/container/... ./cmd/... -count=1` | Windows host; Linux-only packages | Linux host |
| `go test ./internal/container -run 'TestRootlessRestoreOwnershipRoundTrip|TestValidateRootlessContainerUserMapping|TestValidateRestoreOwnershipChanges' -count=1` | Windows host; tests are Linux-only | Linux host as normal user with uidmap and subordinate IDs |
| `go test ./cmd -run 'TestExtractBackup|TestAddTreeToTar|TestApplyBackupTree' -count=1` | Windows host; cmd tests are Linux-only | Linux host |
| Rootless tests #2–#6 (non-root image user, maps, file ownership, bind permissions, named volume permissions/restart) | No Linux kernel/user namespace host; full rootless start still needs R3/R5 | Linux non-root host after R3/R5 prerequisites |
| Backup/restore ownership round trip in a real container | No Linux kernel/user namespace host | Linux non-root host after R2/R3/R5 |
| Rootful lifecycle regression | No Linux root host; rootful path cross-built only | Existing rootful Linux E2E / smoke |

## Remaining work

- **Linux verification of R2:** execute the rootless tests and #2–#6 matrix on a
  real kernel, including image `USER`, mapped file owners, named-volume chown,
  secret ownership and backup/restore rootless round trip.
- **R3:** rootless storage driver selection and supervised FUSE.
- **R5:** supervised rootless networking.
- **R6/R8:** lifecycle reconciliation and non-root Linux CI.
- **Follow-up:** rootless `exec` namespace entry, and host-side `fs`/`stats`
  access/display of subuid-owned files (current tools show no numeric owner
  fields).

## Risks and drift

- All Linux runtime behavior is compiled only; **no rootless ownership path was
  executed on a Linux kernel** in this workspace.
- Rootless named-volume/restore chown depends on kernel `CAP_CHOWN` behavior
  inside a mapped user namespace on host filesystems; verify on the target
  kernel/superblock.
- Restore applies ownership after copying container data and named volumes. A
  failure during ownership application reports an error and can leave restored
  data partially applied, matching existing non-transactional restore behavior.
- Rootless restore of a rootful archive with UIDs/GIDs outside the subordinate
  range fails closed by design; the error names the archive path and ID.
- Bind mounts are never chowned; restore of bind data preserves contents and
  modes but not arbitrary host ownership.
- Updated known issues: `T-12` (partial R2), `T-17` (partial ownership),
  `T-18` (R2 tests), `T-20` (setgroups documented).

## Next safe action

On a Linux host as a normal user with uidmap and subordinate IDs configured:

```sh
go test ./internal/userns ./internal/container ./cmd -run 'Ownership|Rootless|Backup' -count=1
```

Then run the rootless test matrix #2–#6 and a backup/restore ownership round
trip on a real kernel after the R3/R5 prerequisites and record the exact output
in this handoff before calling R2 complete.
