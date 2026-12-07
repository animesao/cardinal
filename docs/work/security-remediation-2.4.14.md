<!-- cardinal-version:start -->
**Documentation version:** `2.4.14`
**Project release:** `v2.4.14`
<!-- cardinal-version:end -->

# Security remediation for v2.4.14

## Goal

Remediate all 25 findings in `docs/status/security-audit-2.4.14.md` without weakening existing security controls or changing persisted field names and Docker-compatible response contracts.

## Scope

- Updater artifact/signature binding and release/install verification.
- Container exec/cp/top policy, user resolution, capabilities, volumes, cgroups, seccomp/device handling.
- Builder isolation and path/exec-form handling.
- API validation, pruning, output bounds, rate limiting, auditing, and cluster routes.
- Registry endpoint selection, SSRF/DNS/redirect defenses, and response limits.
- Cluster transport/trust, network policy wiring, metadata egress guards.
- Scheduler/service/FaaS/DNS correctness and concurrency.
- Backup verification/resource bounds.
- Documentation and static-audit accuracy.

## Non-goals

- Turning Cardinal into a VM-grade boundary or claiming runtime exploitability without privileged tests.
- Renaming persisted JSON fields or changing established Docker API status semantics.
- Committing secrets, credentials, private keys, or generated binaries.

## Finding checklist

Legend: `[x]` source remediation complete with unit tests where feasible;
`[~]` partial, or complete in source but missing tests or runtime verification;
`[ ]` open. Runtime exploitability and firewall/namespace behaviour were not
verified on a privileged Linux host in this environment.

- [x] CRIT-01 updater signature binding (exact signed manifest bytes)
- [x] CRIT-02 container-controlled exec policy (host-owned memfd, fail-closed)
- [x] CRIT-03 direct `top` execution (hardened helper path)
- [x] CRIT-04 `MKNOD`/device policy (seccomp deny, dangerous-cap gate)
- [~] CRIT-05 builder isolation (namespaces, capability-drop ordering; no privileged runtime test)
- [x] HIGH-01 nonnumeric users (resolved against container rootfs; fail closed)
- [x] HIGH-02 central runtime policy and UFW (automatic UFW mutation removed)
- [x] HIGH-03 fail-open cp/healthcheck (fail closed through hardened exec)
- [x] HIGH-04 registry push endpoint/credentials (selected registry, registry-specific auth)
- [x] HIGH-05 registry SSRF/resource controls (dial-time DNS validation, bounded bodies)
- [x] HIGH-06 safe API prune (serialized with start, reference-protected)
- [x] HIGH-07 cluster TLS/trust/router (mTLS, dual-EKU identity, persisted IP trust, TLS-required `--serve`, cluster routes refuse plaintext; mTLS handshake and plaintext-rejection tests; no multi-node runtime test)
- [~] HIGH-08 network policy wiring (per-container chain on veth wired into create/start/stop via `--network-policy`; veth-name mismatch fixed; global FORWARD-DROP path removed; iptables behaviour untested)
- [x] HIGH-09 metadata egress guards (link-local/loopback guards on user bridges)
- [x] HIGH-10 API field/validation propagation (strict decoding and validation before pull on create and replica paths; `validation_test.go`; runtime effect not verified)
- [x] HIGH-11 API output/rate limiting (bounded exec/log output and serialized limiter; `validation_test.go`)
- [x] HIGH-12 scheduler/service propagation (replica validation before pull, restart whitelist; `validation_test.go`)
- [x] HIGH-13 FaaS forwarding/concurrency (serialized scaling, redirect rejection, bounded responses)
- [x] HIGH-14 volume permissions (ownership changes limited to named volumes with explicit users)
- [~] HIGH-15 installer/CI authenticity (SHA-pinned actions, keyless signing, verified installers; workflow and installers not executed)
- [x] HIGH-16 runtime resource controls (cgroup, PID, and disk failures are fatal)
- [~] MED-01 backup integrity/resource bounds (required HMAC, bounded extraction, authenticated V3 encryption, V2 read path; multichunk and legacy-V2 tests added; encrypted-restore end-to-end through the CLI pending)
- [x] MED-02 audit coverage (login, logout, exec, start, stop, remove, restart, create, volume, pull, rmi, network, prune, backup/restore, acknowledgement, API middleware; concurrency test; Pause/Unpause reserved as unimplemented)
- [x] MED-03 DNS/background concurrency (copied packets, bounded workers, validated parsing, A/AAAA responses; tests added; background entry points remain unwired)
- [x] MED-04 documentation/audit drift (SECURITY.md, architecture, usage, commands, known-issues, TODO-SECURITY and docs/AUDIT.md corrected; seccomp, token, prune-volume and DNS claims fixed; the static audit is WARN 3 with the reasons recorded)

## Verification

Commands and results will be recorded in `docs/work/security-remediation-2.4.14-handoff.md` when the change set is complete. Runtime-only checks that cannot run in this environment will be marked explicitly rather than inferred.
