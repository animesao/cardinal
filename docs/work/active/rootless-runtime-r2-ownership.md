<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

# Task: Cardinal Runtime 3.0 — Stage R2 UID/GID and filesystem ownership

- **Status:** `In progress` (implementation and cross-build complete; Linux
  kernel execution NOT RUN on this Windows host)
- **Owner:** Buffy
- **Started:** 2026-12-29
- **Branch / commit:** `work/rootless-runtime-r2-ownership` (based on `81d0495`
  on the T-17 branch; fast-forwarded into `main` and pushed to `origin/main`)
- **Related issue / plan:** [`docs/plans/rootless-runtime-3.0.md`](../../plans/rootless-runtime-3.0.md)
  stage R2; [`known-issues.md`](../../status/known-issues.md) `T-12`, `T-17`,
  `T-18`, `T-20`

## Goal

Rootless containers translate ownership between container IDs and host IDs in
both directions: container `0` maps to the invoking euid/egid and container IDs
above `0` map to subordinate ranges. Images that switch to a non-root user run
with mapped IDs; writable data, named volumes, secrets and backup/restore
preserve ownership according to the mapping. Bind mounts are never chowned.
Rootful behavior stays compatible.

## Scope

- Add pure translation helpers (`internal/userns/ownership.go`) with
  container-to-host and host-to-container lookups, unmapped-ID errors, archive
  ownership translation and refusal of a single-ID map when the image or
  `--user` identity is non-root; add platform-neutral unit tests.
- Copy image `USER` into container state when no explicit container user is
  set; keep an init fallback for older container state.
- Validate the resolved container user against the rootless mapping plan at
  start and inside rootless init via `/proc/self/uid_map`/`gid_map`.
- Rootless init applies named-volume and secret/config ownership inside the
  mapped user namespace and fails closed; bind and NFS mounts are never
  chowned; rootful warnings and mount handling stay unchanged.
- Rootless backups store container-relative ownership for writable data and
  named volumes; bind mounts keep host metadata and never produce ownership
  changes. Restore records archive ownership in a staging manifest, validates
  it against the plan, and applies it directly rootful or through a mapped
  user namespace helper rootless.
- Validate running-container exec profile IDs against the container maps.
- Document Linux kernel verification as NOT RUN and keep R3/R5 as blockers for
  full rootless start.

## Non-goals

- Rootless storage selection (R3), rootless networking (R5), lifecycle
  reconciliation (R6), or non-root CI (R8).
- Changing rootful container ownership behavior or weaking any security
  control.
- Rewriting `fs`/`stats` output (they expose no numeric owner fields) or
  full rootless `exec` namespace entry.

## Current behavior and evidence

| Claim | Evidence (file, test, command) | Fact label |
|---|---|---|
| Container/host translation and unmapped-ID failures are pure and tested | `internal/userns/ownership.go`, `internal/userns/ownership_test.go`; `go test ./internal/userns -count=1` passed | `Implemented` |
| Single-ID map is refused for non-root image/`--user` IDs | `internal/userns/ownership.go` `ValidateContainerIDs`; `validateRootlessContainerUser`; unit tests passed | `Implemented` |
| Image `USER` is applied when no explicit user is set | `internal/container/create.go`; `internal/container/init.go` config fallback | `Implemented` (cross-built only) |
| Rootless start/init and exec validate mapped user IDs | `internal/container/start.go`; `init.go` `validateRootlessInitUser`; `execprofile.go` `validateRunningExecMapping`; Linux tests compile | `Implemented` (Linux runtime NOT RUN) |
| Rootless named-volume and secret ownership is applied inside the user namespace; binds never chowned | `internal/container/init.go`; `secrets.go`; `rootless_ownership.go` `applyRootlessSecretOwnership` | `Implemented` (Linux runtime NOT RUN) |
| Backups translate data/volume ownership to container IDs; restore applies ownership per translation | `cmd/backup.go`; `internal/container/rootless_ownership.go` `ApplyRestoreOwnership`; `cmd/backup_ownership_test.go`; `internal/container/ownership_linux_test.go` | `Implemented` (Linux runtime NOT RUN) |
| Full rootless start still needs R3/R5 | Storage and networking stages remain open | `Blocked` |

## Constraints

- Security controls from the root [`AGENTS.md`](../../../AGENTS.md) must not be
  weakened.
- Rootful ownership and mount behavior must remain compatible.
- No new external Go dependency; Linux runtime code stays in
  `internal/container`; pure translation logic stays platform-neutral.
- No privileged `sudo helper-mount` or new setuid helper; restore ownership
  uses `unshare --user` with `newuidmap`/`newgidmap` and verifies the mapping.
- Never chown bind or NFS mounts; fail closed on unmapped IDs.

## Plan

1. Add pure ownership translation helpers and unit tests — verify with
   `go test ./internal/userns -count=1`.
2. Integrate image user resolution, start/init/exec validation, rootless
   named-volume/secret ownership, and restore ownership helper — verify with
   `GOOS=linux GOARCH=amd64 go build ./...` and `go vet ./...`.
3. Extend backup/restore ownership translation with Linux tests — verify with
   Linux test compilation.
4. Update architecture, security, usage mirrors, known issues, plan, task record
   and handoff — verify with docs gates and audit.

## Verification

| Check | Command | Expected | Actual |
|---|---|---|---|
| Format | `gofmt -l <changed Go files>` | no output | see handoff |
| Unit tests | `go test ./internal/userns ./internal/initmount ./internal/cgroupv2 ./internal/network/... -count=1` | pass | see handoff |
| Cross-build (Windows host) | `GOOS=linux GOARCH=amd64 go build ./...` | pass | see handoff |
| Cross-vet | `GOOS=linux GOARCH=amd64 go vet ./...` | pass | see handoff |
| Linux container tests compile | `GOOS=linux GOARCH=amd64 go test -c ./internal/container -o <tmp>` | exit 0 | see handoff |
| Linux cmd tests compile | `GOOS=linux GOARCH=amd64 go test -c ./cmd -o <tmp>` | exit 0 | see handoff |
| Linux container/cmd tests run | `go test ./internal/container/... ./cmd/... -count=1` | pass | NOT RUN: Windows host, Linux-only packages |
| Docs version | `sh scripts/sync-docs-version.sh --check` | synchronized | see handoff |
| Docs links | `python3 scripts/check-docs-links.py` | all resolve | see handoff |
| Audit | `sh scripts/audit.sh` | `FAIL: 0` | see handoff |

## Open questions

- Linux kernel verification of rootless named-volume chown, secret chown,
  backup/restore ownership round trip, image non-root user mapping and tests
  #2–#6 — needed before calling R2 runtime verified.
- Rootless restore from a rootful backup with archive IDs outside the
  subordinate range fails closed by design; document/verify user-facing error
  on Linux.
- Rootless `exec` namespace entry and host-side `fs`/`stats` access to
  subuid-owned files remain follow-up areas beyond ownership translation.

## Done criteria

- [x] Behavior matches the goal in code and cross-builds (Linux runtime not yet
      executed).
- [x] Pure ownership tests pass on Windows; Linux ownership/backup tests compile
      (NOT RUN on Windows).
- [x] Documentation and both language mirrors are updated.
- [x] `known-issues.md` is updated (`T-12`, `T-17`, `T-18`, `T-20`).
- [x] Handoff records exact results, including checks not run.
