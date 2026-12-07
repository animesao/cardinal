<!-- cardinal-version:start -->
**Documentation version:** `2.4.15`
**Project release:** `v2.4.15`
<!-- cardinal-version:end -->

# Security remediation handoff (v2.4.14)

Companion to `security-remediation-2.4.14.md`. Records verification actually
run in this environment and what was not run.

## Toolchain

- Go 1.26.10 built from source (bootstrapped with Go 1.26.6 from the PyPI
  `go-bin` wheel, SHA-256 verified). Installed outside the repository at
  `/home/user/.cardinal-toolchain/toolchain/go-go1.26.10/bin`.
- Race builds need `CGO_ENABLED=1 CC=/usr/bin/gcc`.

## Commands run and results

Final pass on branch `arena/cc091a94-cardinal`, after the last source edits:

| Command | Result |
|---|---|
| `gofmt -l cmd internal` | clean |
| `go vet ./...` | clean |
| `go test ./... -count=1` | all 13 packages pass |
| `go test -race` on `cmd`, `internal/api`, `internal/network`, `internal/orchestrator`, `internal/image`, `internal/state` | pass |
| `go test -race ./internal/container -run 'Audit\|Volume\|Prune\|Remove\|Stop\|Start'` | pass |
| `go test -race ./internal/container` (full, final tree) | pass, `RACE_EXIT=0` |
| `bash -n install.sh install-appimage.sh update-vps.sh scripts/verify-release.sh`; `sh -n scripts/install-apt.sh` | pass |
| `sh scripts/sync-docs-version.sh --check` | pass |
| `python3 scripts/check-docs-links.py` | 257 local links resolve |
| `bash scripts/audit.sh` | WARN 3, FAIL 0 with `go` on `PATH` (baseline was WARN 6) |

## Tests added

- `internal/orchestrator/cluster_tls_test.go`: IP and DNS trust separation,
  trust surviving flag reconfiguration and restart, dual-EKU identity
  requirement, and a real mutual-TLS handshake that rejects a client without a
  certificate.
- `internal/orchestrator/dns_test.go`: query parsing (valid and malformed),
  compression-pointer rejection, A/AAAA response selection, cache copy
  isolation, and an end-to-end UDP answer.
- `internal/network/veth_name_test.go`: setup and isolation derive identical
  interface names within the IFNAMSIZ limit.
- `internal/network/container_policy_test.go`: rule validation before any
  firewall mutation and chain-name length.
- `internal/api/validation_test.go`: invalid create requests return 400/403
  before any image pull; strict single-object decoding; invalid replica
  requests rejected before pull; rate limiter; bounded exec output and log
  tail; plaintext `/cluster/*` requests rejected with 403 while TLS requests
  pass.
- `internal/container/audit_lifecycle_test.go`: volume create and remove
  audited (including a failed remove); audit disabled writes nothing.
- `internal/container/audit_concurrency_test.go`: 16 writers × 50 events leave
  every record decodable and present exactly once.
- `cmd/backup_integrity_test.go`, `cmd/backup_extract_test.go`: missing HMAC
  fails closed, tampering and wrong key are rejected, extraction byte and entry
  caps.
- `internal/container/backup_encryption_test.go`: streaming V3 round trip over
  three chunks plus a remainder, truncation and tampering rejection, legacy V2
  decrypt, file round trip with 0600 permissions.
- `cmd/run_policy_test.go`: `--network-policy` rejects unknown keys.

## Not run (environment limits)

- `govulncheck`, `gosec`, `golangci-lint`, `semgrep`, `gitleaks`: not installed,
  and the Go module proxy is not on the sandbox's allowed hosts, so dependency
  vulnerability scanning was not performed. `vendor/modules.txt` has not been
  reviewed for known-vulnerable versions.
- Privileged runtime tests (namespaces, overlay, cgroups, iptables/nftables
  behaviour, the veth/isolation chain on a live bridge) require root on a Linux
  host with those tools. Not available here. The per-container policy chain is
  source-reviewed and unit-tested only.
- Multi-node cluster runtime, `cardinal update` against a live signed release,
  installer execution, and the GitHub Actions workflow were not executed.
- Encrypted-backup end-to-end restore through the CLI was not exercised.

## Changes in the final pass

- Removed the global `ApplyNetworkPolicy` / `RemoveNetworkPolicy` /
  `SetupNetworkSegmentation` / `TeardownNetworkSegmentation` /
  `DefaultIsolationPolicy` path. It had no production callers and attached a
  DROP-tail chain to FORWARD. Per-container policy (`ApplyContainerPolicy`) is
  the only policy path.
- Cluster routes (`/cluster/`, `/cluster/containers`) refuse plaintext requests.
- Audit events added for container create (API and cluster replica), restart
  (API and CLI), API image pull and remove. Pause and Unpause event types are
  reserved, since no such operation exists.
- Docs corrected: seccomp status, `system prune` and volumes, serve token
  requirement, DNS responder status, `docs/AUDIT.md` marked as a historical
  snapshot, `known-issues.md` refreshed.

## Known remaining work

- Privileged runtime verification of network policy, isolation, and cgroup
  behaviour.
- Dependency vulnerability review of `vendor/modules.txt`.
- Encrypted-backup end-to-end restore through the CLI.
- DNS background entry points (`StartDNSServer`, auto-healer, GC, heartbeat)
  have no production call sites; daemon-wide impact is conditional on wiring.
- Open drift entry D-08 in `docs/status/known-issues.md`: README version blocks
  sit outside the generic version-marker check. The values currently match.
