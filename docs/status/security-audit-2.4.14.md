<!-- cardinal-version:start -->
**Documentation version:** `2.4.14`
**Project release:** `v2.4.14`
<!-- cardinal-version:end -->

# Cardinal v2.4.14 security audit

**Audit date:** 2026-12-07  
**Audited revision:** `2d5efb1cf7cc59beac10982c4011c855064793d2`  
**Version:** `2.4.14`  
**Branch:** `arena/cc091a94-cardinal`  
**Assessment type:** source-level security review; no remediation code changes

## 1. Scope and method

The review covered the checked-out Cardinal container runtime, including:

- container namespace, capability, seccomp, device, cgroup, volume, exec, copy, healthcheck, backup, and state paths;
- Docker-compatible API authentication, validation, resource handling, logging, and cluster routes;
- image pull/push/import/export, registry authentication, archive extraction, and local image verification;
- Compose, builder, service, cluster, scheduler, and FaaS orchestration;
- bridge/user-network firewall policy and port publication;
- updater, installers, release workflow, CI/supply-chain configuration, and security documentation.

Evidence was collected by reading source and configuration at the audited commit and by running the repository's static audit script. Findings below distinguish:

- **Source-confirmed behavior:** directly visible in the audited source.
- **Runtime-unverified exploitability:** a plausible security impact that was not demonstrated on a live Linux host.
- **Accepted risk:** a documented or architectural limitation rather than a newly discovered defect.

### Environment limitations

The following checks could not be run in this environment because the Go toolchain and security scanners were unavailable:

- `go test ./...`, race-detector tests, and `go vet`;
- `govulncheck`, `gosec`, `golangci-lint`, `semgrep`, `shellcheck`, and `gitleaks`;
- privileged namespace, mount, cgroup, firewall, seccomp, and container-escape runtime tests;
- vendored dependency vulnerability-database analysis.

`bash scripts/audit.sh` was run and exited `0` with **6 WARNs and 0 FAILs**. Its checks are keyword/regex heuristics, not proof that a control is correctly wired or effective. Git history is shallow, so historical conclusions are limited to the current tree and explicitly referenced historical commits.

## 2. Executive summary

Cardinal has meaningful hardening in place, but the audited revision should **not** be treated as a safe boundary for hostile multi-tenant workloads or hostile Dockerfiles. The most serious issues are source-confirmed design or implementation failures that can plausibly cross the container-to-host or release-to-host trust boundary. Their exploitability was not runtime-verified.

The highest-priority issues are:

1. the updater verifies a signature over a different checksum manifest than the one used to authenticate the installed archive;
2. exec security policy is staged inside the container rootfs and is therefore controllable by default container root;
3. `top` executes a container-resolved `ps` directly under `nsenter` with daemon authority;
4. `CAP_MKNOD` is not classified as dangerous even though Cardinal has no device cgroup;
5. Dockerfile `RUN` shares host networking and retains daemon capabilities without a user namespace, capability drop, or seccomp filter.

Additional high-impact problems include policy bypasses through Compose/blueprints, fail-open copy/healthcheck execution, registry credential disclosure on push, destructive API prune behavior, plaintext cluster RPC, ineffective network isolation, dropped API security/resource fields, unbounded API output handling, world-writable recursive volume permissions, and weak installer/CI supply-chain verification.

| Severity | Count | Finding IDs |
|---|---:|---|
| Critical candidate | 5 | CRIT-01 through CRIT-05 |
| High | 16 | HIGH-01 through HIGH-16 |
| Medium | 4 | MED-01 through MED-04 |

“Critical candidate” means the source path is sufficient to plausibly defeat a core host or supply-chain boundary, but no live exploit was executed.

## 3. Threat model and prerequisites

Cardinal normally runs as root. The review therefore treated the following as relevant trust boundaries:

- untrusted image content or container workload versus the host and daemon;
- untrusted Dockerfile/build context versus the build host;
- authenticated API client versus the root-equivalent daemon API;
- cluster peer versus other nodes and the shared cluster token;
- registry or release asset server versus the daemon/install host;
- backup archive versus the host filesystem and restored container.

An authenticated Cardinal API token is effectively root-equivalent: it can create and start containers, execute commands, and mutate images. Several API findings are therefore defense-in-depth or delegated-token issues rather than unauthenticated vulnerabilities. Local CLI findings similarly assume the operator or automation already has root-equivalent access unless stated otherwise.

## 4. Critical candidates

### CRIT-01 — Updater signature does not authenticate the installed archive

**Status:** source-confirmed; release-host compromise exploitability not runtime-verified.

**Source behavior**

- `cmd/update.go:75-97` downloads `cardinal_<version>_checksums.txt` and verifies the downloaded archive against that file.
- `cmd/update.go:117-129` separately verifies a cosign signature over `SHA256SUMS.txt`.
- `cmd/update.go:476-511` fetches and verifies the signed `SHA256SUMS.txt`, but never compares the archive's digest against the corresponding entry in that verified manifest.
- The release workflow creates and signs `SHA256SUMS.txt` (`.github/workflows/build.yml:301-315`, `345-359`, `468-477`).

**Impact**

A compromised release host or release-asset channel can replace the archive and the per-version checksum file with a matching malicious pair while leaving the signed `SHA256SUMS.txt` and its valid signature untouched. The updater will report both “Checksum verified” and “Signature verified” before installing an archive that the signature never authenticated.

**Prerequisites**

- attacker control over release assets or the release host;
- an operator runs `cardinal update` with default signature enforcement;
- the update runs with permission to replace the installed root-owned binary.

**Remediation**

Parse the successfully verified `SHA256SUMS.txt` and compare the exact archive filename/digest against the downloaded archive. Prefer signing the archive directly as well. Fail closed if the signed manifest is missing, ambiguous, or does not contain the selected artifact.

---

### CRIT-02 — Container root can control the exec helper security profile

**Status:** source-confirmed; privilege escalation not runtime-verified.

**Source behavior**

- The helper is bind-mounted at `/cardinal/.cardinal`, and its policy is staged at `/cardinal/.exec-profile.json` inside the container rootfs (`internal/container/execprofile.go:28-37`).
- The profile is an ordinary `0600` file created in the container rootfs (`internal/container/execprofile.go:103-119`, `122-162`).
- The helper reads that profile after entering the container namespaces and applies its capability, UID/GID, `no_new_privs`, working-directory, environment, and seccomp settings (`internal/container/exec_helper.go:44-83`, `132-175`).
- `ensureExecHelper` only stats the helper path; it does not verify the helper inode, hash, mount flags, or profile integrity (`internal/container/execprofile.go:223-235`).
- Helper/profile provisioning failures are warnings rather than fatal start errors (`internal/container/init.go:348-363`).

Default containers run as host UID 0 and retain `DAC_OVERRIDE`; a `0600` root-owned file inside that container is therefore writable by container root. A malicious container can rewrite the profile to request a broader capability set, a custom seccomp path, or a different user/environment before a later `exec`, `cp`, or healthcheck invokes the helper.

**Impact**

A container workload may be able to turn a later privileged daemon operation into code execution with daemon-retained capabilities, potentially including `SYS_ADMIN`/`MKNOD`, and with an attacker-selected seccomp profile. This is a plausible container-to-host escalation path.

**Prerequisites**

- container root or equivalent control of the container rootfs;
- default UID 0 or another identity able to modify the staged profile;
- a later helper-mediated exec/copy/healthcheck operation.

**Remediation**

Keep exec policy outside the container-controlled filesystem. Pass it through an inherited file descriptor or other host-owned channel, bind the helper read-only, verify its identity, and fail container start if helper provisioning is unavailable. Do not allow the container to select capabilities or seccomp policy for a privileged `nsenter` child.

---

### CRIT-03 — `top` executes container-controlled code with daemon authority

**Status:** source-confirmed; exploitability not runtime-verified.

**Source behavior**

- `internal/container/top.go:20-36` validates namespace identities, then runs `nsenter -t <pid> -m -p -r -- ps <args>` directly.
- It does not use `exec-helper`, drop capabilities, apply seccomp, scrub the environment, or enter the network namespace.
- The API exposes this path through `/containers/{id}/top` and passes the caller's `ps_args` value as a single argument (`internal/api/containers.go:913-928`).
- Because no explicit environment is set, the child inherits the daemon environment, unlike the hardened exec path (`internal/container/exec.go:62-73`).

**Impact**

A malicious image or container root can place a malicious `ps` where the daemon's `PATH` resolves it. When an operator or API client invokes `top`, that program runs after namespace entry with daemon credentials, capabilities, and environment. This can expose `CARDINAL_TOKEN`, backup keys, registry credentials, and host-level authority.

**Prerequisites**

- attacker control of the image/rootfs or container `PATH`;
- an authenticated API `top` call or local `cardinal top`.

**Remediation**

Implement process listing by reading `/proc` directly. If a helper must execute inside the container, route it through the same host-owned policy, scrubbed environment, capability drop, and seccomp application as `exec`; enter all intended namespaces explicitly.

---

### CRIT-04 — `CAP_MKNOD` is permitted without a device cgroup

**Status:** source-confirmed; host-device access not runtime-verified.

**Source behavior**

- `MKNOD` is absent from the default capability set (`internal/container/init.go:86-110`).
- It is also absent from `DangerousCaps`, so `--cap-add MKNOD` and API `CapAdd: ["MKNOD"]` do not require explicit dangerous-capability acknowledgement (`internal/container/security_policy.go:16-27`, `72-79`).
- Cardinal does not apply a device cgroup. The source explicitly notes that a workload with `MKNOD` can create device nodes because host devices are not confined (`internal/container/dev_restrictions.go:123-154`).
- The default seccomp deny-list does not deny `mknod`, `open`, `read`, or `write` (`internal/container/seccomp.go:52-89`).

**Impact**

A root container granted `MKNOD` can create block or character device nodes and open host devices. Default seccomp may prevent a mount-based escape, but it does not prevent raw device I/O; host disks or other sensitive devices can be read or modified without a device-cgroup allowlist.

**Prerequisites**

- operator or automation grants `CAP_MKNOD`, including through Compose/blueprint paths;
- container root or equivalent device-node creation privilege;
- knowledge of usable host device major/minor numbers.

**Remediation**

Until a device cgroup is implemented and tested, classify `MKNOD` as dangerous and require explicit acknowledgement on every creation path. Prefer a default-deny device cgroup and expose only explicitly approved devices.

---

### CRIT-05 — Dockerfile `RUN` is not isolated from host networking or daemon capabilities

**Status:** source-confirmed; escape not runtime-verified.

**Source behavior**

- `internal/builder/builder.go:342-406` runs untrusted `RUN` commands through `unshare --fork --pid --mount --mount-proc --ipc --uts` followed by `chroot`.
- The command does **not** create a network namespace or user namespace, does not drop capabilities, and does not apply seccomp.
- JSON exec-form `RUN` arguments are joined with spaces and re-parsed by a shell (`internal/builder/builder.go:345-353`, `400-403`).
- `WORKDIR` is joined to the host-side rootfs without traversal validation and passed to `os.MkdirAll` (`internal/builder/builder.go:583-595`).

**Impact**

A hostile Dockerfile can directly attack host network services and executes with the daemon's capability authority inside a chroot rather than a complete sandbox. A traversal-bearing `WORKDIR` can also create directories outside the build rootfs. JSON exec-form semantics are not preserved, creating shell-injection surprises for generated Dockerfiles.

**Prerequisites**

- an operator builds an untrusted or attacker-controlled Dockerfile on a production host.

**Remediation**

Run build steps in a separately designed sandbox: network namespace with controlled egress, user namespace where possible, explicit capability drop, seccomp, resource limits, and no host credentials. Validate `WORKDIR` with the same rootfs-bound checks used for `COPY`. Execute JSON exec form directly instead of reparsing it through a shell.

## 5. High-severity findings

### HIGH-01 — Nonnumeric users silently run as root

**Evidence:** `internal/container/init.go:648-665`; `internal/container/execprofile.go:83-99`; `internal/container/security_policy.go:48-60`.

The init path ignores `strconv.Atoi` errors when applying `c.User`. A value such as `--user app` or `--user 1000:app` therefore leaves the process UID unchanged, normally host UID 0. The exec-profile builder rejects the same value later, but that does not protect the main container process. The root-user gate only recognizes explicit `0`/`root` forms, so it does not catch this fallback.

**Impact:** automation can request a named or malformed user and receive a root container.  
**Remediation:** resolve names against the container `/etc/passwd` before start, reject unresolved/nonnumeric values, and fail closed on any UID/GID parse error.

---

### HIGH-02 — Compose and blueprints bypass the runtime security policy and can weaken UFW globally

**Evidence:** `cmd/up.go:357-365`; `cmd/blueprint.go:681-717`, `818-890`; `internal/container/security_policy.go:72-79`; enforcement call sites at `cmd/run.go:183-192` and `internal/api/containers.go:444-460`.

`cmd/up.go` copies Compose `CapAdd`, `CapDrop`, and `User` directly into `CreateOpts`. Blueprint installation does the same for remotely fetched `cap_add`. Neither path calls `ValidateRuntimePolicy`; container start does not revalidate it.

Blueprint `NET_ADMIN` also triggers `enableIPForward` and `enableUFWForward`. The latter rewrites `/etc/default/ufw` from `DROP` to `ACCEPT`, reloads UFW, and adds broad forwarding/NAT rules. It does not restore the prior policy after success.

**Impact:** Compose or blueprint content can grant `SYS_ADMIN`, `MKNOD`, explicit root, or other dangerous settings without acknowledgement. A blueprint can persistently weaken the host firewall beyond the container's needs.  
**Remediation:** centralize policy enforcement in the container creation/start layer so every caller is covered. Remove automatic global UFW weakening; use narrow, container-specific rules with explicit operator consent and rollback.

---

### HIGH-03 — Copy and healthcheck paths fail open to direct privileged execution

**Evidence:** `internal/container/cp.go:20-40`, `66-88`; `internal/container/start.go:946-973`; compare `internal/container/exec.go:45-49`.

If `ensureExecHelper` fails, `cp` runs `tar`/`sh` directly under `nsenter`, and healthchecks run `sh -c` directly. These fallbacks bypass the helper's capability, UID, `no_new_privs`, and seccomp policy. Copy also omits the network namespace (`-n`), so the fallback process remains in the daemon's network namespace.

**Impact:** helper provisioning failure or tampering can turn routine copy/healthcheck operations into privileged execution of container-controlled binaries.  
**Remediation:** fail closed exactly as `ExecOptsIO` does. Do not retain direct fallback paths; enter all required namespaces and use host-owned policy for every in-container command.

---

### HIGH-04 — Registry push sends credentials and image data to Docker Hub regardless of registry

**Evidence:** `internal/image/push.go:24-44`, `88-113`, `119-225`; `internal/image/auth.go:118-136`; `internal/image/pull.go:21-25`.

`Push` parses foreign references such as `ghcr.io/team/image`, but `getPushToken` always uses Docker Hub's `auth.docker.io` endpoint and all upload functions always use `registry-1.docker.io`. `GetCredentials(repo)` may return credentials stored for the foreign registry, and `DOCKER_USERNAME`/`DOCKER_PASSWORD` override credentials globally.

**Impact:** GHCR/Quay/GCR or self-hosted-registry credentials can be transmitted to Docker Hub, and image data is uploaded or attempted to be uploaded to Docker Hub under a foreign-registry-qualified repository path.  
**Remediation:** derive auth and upload endpoints from the reference's registry host. Never forward credentials across registries. Add tests asserting the exact host for token and blob/manifest requests.

---

### HIGH-05 — Registry SSRF controls are incomplete and intake is unbounded

**Evidence:** `internal/image/allowlist.go:237-270`; `internal/image/pull.go:45-100`, `162`, `354-386`, `448-472`, `475-551`, `644-677`, `692-749`.

Confirmed gaps:

- DNS lookup errors fail open.
- The preflight DNS check and the HTTP client's later dial are separate, allowing DNS rebinding.
- The shared HTTP client has no redirect policy; redirects are not revalidated.
- Token realms accept `http://` and arbitrary ports on the same hostname, and receive registry credentials.
- Manifest, config, token-error, registry-error, and layer bodies are read without size caps; layers are fully written before digest verification.
- Manifest-list resolution recurses without a depth/cycle limit.

The strict default registry allowlist reduces exposure but does not fix behavior for an added, compromised, or rebinding allowed registry.

**Impact:** SSRF to internal/metadata services, credential disclosure, memory/disk exhaustion, and recursive manifest denial of service.  
**Remediation:** use a dialer that validates resolved addresses at connection time, reject unsafe redirects, require HTTPS for token realms, restrict ports, cap all bodies and layer sizes, enforce manifest depth/cycle limits, and stream digest verification with bounded storage.

---

### HIGH-06 — API system prune deletes live container state and all images

**Evidence:** `internal/api/system.go:14-82`.

`handleSystemPrune` collects running IDs only to protect their overlay directories. It then deletes every container `.json` file, including running containers, and deletes every image directory without checking references.

**Impact:** a normal prune request can orphan live processes, lose container metadata, and remove images still in use.  
**Remediation:** prune only stopped containers and unreferenced images; recheck references under a lock immediately before deletion; never delete state for a running container.

---

### HIGH-07 — Cluster RPC is plaintext and trusts peer-provided addresses

**Evidence:** `internal/orchestrator/cluster.go:46-78`, `142-216`, `317-381`, `432-502`; `internal/orchestrator/scheduler.go:142-168`, `213-223`; `internal/api/server.go:83-85`; `internal/api/cluster.go:16-32`.

Cluster join, leave, heartbeat, and scheduling URLs use `http://`. The root-equivalent bearer token is sent to the peer address. Join responses populate node address/port fields that are later trusted for authenticated outbound requests, enabling token forwarding and SSRF if a peer is malicious or compromised.

`orchestrator.ClusterHandler` is not wired into the API router. The API's `/cluster/` handler only supports `replicas` and `health`, so `/cluster/join` returns 404 even though the orchestrator implements it.

**Impact:** network attackers can observe cluster secrets and workload environment data; a malicious peer can redirect later authenticated requests. Cluster joining is also functionally broken through the real API.  
**Remediation:** require TLS with mutual certificate verification, validate node addresses against a trusted membership policy, bind certificates to node identity, and wire a single authenticated cluster router with explicit route tests.

---

### HIGH-08 — Network policies and `--isolated` are not effectively enforced

**Evidence:** `internal/network/segmentation.go:46-86`, `107-180`, `273-305`; `internal/container/start.go:216-227`.

`ApplyNetworkPolicy` creates custom chains but never attaches them to `INPUT`, `OUTPUT`, or `FORWARD`; the `table` argument passed to `applyRule` is unused. `applyContainerIsolation`, `AllowContainerCommunication`, and `DenyContainerCommunication` pass multiple iptables commands in one invocation, which is not a valid single iptables command. Container start logs isolation failures and continues.

**Impact:** operators are told isolation is active while inter-container traffic remains allowed.  
**Remediation:** attach policy chains to the correct built-in chains, issue one iptables command per rule, verify installed rules, and fail closed when an isolation guarantee was requested.

---

### HIGH-09 — User-defined bridge networks lack metadata/link-local egress guards

**Evidence:** `internal/network/user_network.go:242-280`; compare built-in bridge guards at `internal/network/network.go:245-257`.

The built-in bridge installs FORWARD drops for `127.0.0.0/8` and `169.254.0.0/16`. User-defined networks add NAT, loopback routing guards, and broad FORWARD accepts, but do not add the metadata/link-local drop.

**Impact:** containers on user-defined networks can reach link-local/cloud metadata services that the default bridge attempts to block.  
**Remediation:** apply the same egress guard set to every Cardinal-created bridge and test metadata reachability from each network type.

---

### HIGH-10 — API creation drops security/resource fields and omits validation

**Evidence:** `internal/api/types.go:233-249`; `internal/api/containers.go:292-327`, `372-382`, `444-510`; `internal/api/cluster.go:35-47`, `66-165`.

Confirmed omissions:

- `HostConfig.ReadonlyRootfs` is decoded but never copied into `CreateOpts`.
- Replica requests accept `Memory` and `CPUs` but ignore them.
- Replica creation omits the host-port conflict check used by normal creation.
- Container creation uses `Hostname` as the name without calling `validContainerName`.
- Replica/service-derived names are not consistently validated before use.

**Impact:** callers can believe a root filesystem is read-only or a replica is resource-limited when it is not; malformed names and port conflicts can reach lower layers.  
**Remediation:** map every accepted field explicitly, reject unknown/unsupported security fields instead of silently ignoring them, and share name/port/resource validation across all creation paths.

---

### HIGH-11 — API output and rate-limiter handling permit daemon memory/CPU exhaustion

**Evidence:** `internal/api/containers.go:826-910`, `1016-1053`; `internal/api/server.go:278-342`.

- Remote exec buffers unlimited stdout/stderr in `bytes.Buffer`.
- Logs are read with whole-file `os.ReadFile` before tailing.
- The rate limiter reads `len(clients)` outside its mutex.
- Once half full, requests can spawn a new prune goroutine each time.
- `maxClients` is not a hard cap: after pruning, a new client is still admitted even if the map remains at capacity.

**Impact:** an authenticated remote client can exhaust daemon memory or CPU despite request-body limits. The map-length read is also a data race under `-race`.  
**Remediation:** stream exec/log output with explicit limits, bound buffered output, keep all limiter state under the mutex, prune synchronously or on a ticker, and reject new clients at a hard cap.

---

### HIGH-12 — Scheduler/service paths omit limits, healthchecks, and safe name validation

**Evidence:** `internal/orchestrator/types.go:47-64`; `internal/orchestrator/scheduler.go:62-157`, `398-431`; `internal/orchestrator/service.go:24-82`.

Services define memory, CPU, labels, and healthchecks, but local replica creation does not apply memory/CPU/healthcheck. Remote requests omit those fields and labels. Service names are used in filesystem paths without validation before replica state is written or removed.

**Impact:** orchestrated workloads can run without requested resource controls, and malicious service names can traverse replica-state paths when the relevant library/CLI paths are used.  
**Remediation:** propagate the complete service spec to local and remote replicas, apply healthchecks and limits, and validate service/replica names before any state-path operation.

---

### HIGH-13 — FaaS forwarding has SSRF, timeout, truncation, and concurrency defects

**Evidence:** `internal/orchestrator/faas.go:26-27`, `159-198`, `216-238`, `240-365`, `381-451`; `cmd/fn.go:157-184`.

`forwardToFunction` uses a default redirect-following HTTP client toward an untrusted container, ignores HTTP status codes, silently truncates responses at 32 MiB, and uses a fixed 30-second client timeout instead of `fn.Timeout`. `functionContainers` and active-container counters are accessed without consistent locking.

No public HTTP function-invocation route was found; the reachable path is local `cardinal fn call`, which already has root-equivalent authority. The issue is still relevant because the function container is untrusted and can influence redirects and responses.

**Impact:** redirect-based SSRF, incorrect success/error handling, resource exhaustion, and concurrent map races/duplicate scaling.  
**Remediation:** disable or validate redirects, honor status and configured timeout, detect oversized responses explicitly, and protect all function state with a single mutex or actor model.

---

### HIGH-14 — Volume setup recursively makes bind and named-volume contents world-writable

**Evidence:** `internal/container/init.go:570-632`; `internal/container/volumes.go:401-447`.

When no explicit user is configured, init recursively applies `0777` to the mounted target and its contents. For bind mounts, this changes modes on host-backed data; for named volumes, it exposes data to every container/user that can access the volume.

**Impact:** host data integrity and confidentiality are weakened; secrets or configuration mounted into a default-root container can become world-readable/writable.  
**Remediation:** never recursively chmod bind-mounted host data. Use ownership-preserving copy-up for named volumes or require an explicit, narrowly scoped permission policy.

---

### HIGH-15 — Installers and CI do not provide strong artifact authenticity

**Evidence:** `install.sh:224-263`; `scripts/install-apt.sh:61-95`; `install-appimage.sh:8-52`; `install.ps1:1-5`, `75-99`; `update-vps.sh:4-17`; `.github/workflows/build.yml:32-34`, `52-53`, `102-126`, `414-419`, `456-477`, `513`, `594`.

Confirmed weaknesses:

- `install.sh` skips checksum verification when the checksum file/entry is unavailable and can fall back to building moving `main`.
- `scripts/install-apt.sh` installs without verification by default when checksums are unavailable; the checksum manifest itself is not signature-verified.
- AppImage installation verifies no digest by default.
- `install.ps1` builds tag `v2.3.1` and `update-vps.sh` defaults to `v2.4.2`; neither pins a commit or verifies a signature.
- CI executes an unverified `continuous` appimagetool download and an unverified cosign binary.
- Actions are pinned to moving major tags; `govulncheck@latest` is also moving.
- The workflow grants broad `contents: write` at the top level.
- Cosign signing is optional when the private-key secret is absent.

**Impact:** compromised release/CI infrastructure or mutable upstream assets can lead to root-level code installation. Stale installer defaults can also reinstall older vulnerable versions.  
**Remediation:** require signed manifests by default, verify signatures in every installer, pin tags to immutable commits, pin actions to commit SHAs, checksum/pin downloaded tools, scope write permissions to the release job, update stale installer versions, and make release signing mandatory for tagged releases.

---

### HIGH-16 — Runtime resource controls fail open and PID limits are absent

**Evidence:** `internal/container/cgroup.go:51-107`; `internal/container/start.go:364-389`, `567-573`; `internal/container/dev_restrictions.go:101-120`.

Cgroup setup logs and ignores failures to write `memory.max`, `cpu.max`, and even `cgroup.procs`; top-level cgroup setup failure also only warns. No `pids.max` is written. Disk quotas degrade to no quota when loop devices are unavailable unless `CARDINAL_STRICT_DISK_LIMIT=1`. Device-restriction failures are nonfatal.

**Impact:** containers believed to be limited can consume host memory, CPU, PIDs, disk, or less-restricted devices.  
**Remediation:** fail closed when a requested limit cannot be applied, verify the init process is actually in the intended cgroup, add a PID limit, and make unsupported disk/device controls explicit deployment errors rather than silent downgrades.

## 6. Medium-severity findings

### MED-01 — Backup integrity and resource handling are weak

**Evidence:** `cmd/backup.go:692-705`, `790-805`, `846-957`, `1097-1188`; `internal/container/backup_encryption.go:214-297`.

- Restore succeeds without a checksum sidecar and only warns.
- Sidecars are unkeyed hashes and provide no authenticity.
- `backup verify` reports “valid but unverified” without actually parsing the archive when no sidecar exists.
- Restore extraction has no total archive-size or entry-count cap and uses unbounded `io.Copy`.
- Encryption/decryption reads and transforms whole files in memory.

Path, symlink, duplicate-entry, and special-file handling is otherwise substantial.

**Impact:** modified or malicious backups can be restored without authenticity, fill the host disk, or exhaust memory.  
**Remediation:** require verification by default, support signed/authenticated manifests, cap entry count and total extracted bytes, and use streaming encryption/decryption.

---

### MED-02 — Audit logging does not cover the events documentation claims

**Evidence:** `internal/container/audit.go:149-177`; `internal/container/start.go:229-239`; `internal/container/stop.go:192-194`; `SECURITY.md:27`.

`LogAPIRequest` has no call sites. Audit initialization occurs only when an audited container starts. Only start and stop lifecycle calls were found; exec, backup, authentication, API requests, and dangerous-capability acknowledgements are not automatically recorded as documented.

**Impact:** incident response and attribution are incomplete, and operators may overestimate audit coverage.  
**Remediation:** initialize auditing at daemon startup, wire API/auth/exec/backup/policy events, define retention and tamper resistance, and update documentation to match actual coverage.

---

### MED-03 — Latent DNS and background orchestration code has race/DoS defects

**Evidence:** `internal/orchestrator/dns.go:19-47`, `85-153`, `194-255`; unwired entry points at `internal/orchestrator/faas.go:202`, `scheduler.go:290`, `cluster.go:460`, and `dns.go:85`.

`StartDNSServer` reuses one UDP buffer while launching a goroutine per packet, so later reads can overwrite data being parsed. There is no concurrency limit. `ResolveService` returns a shared address slice after releasing its lock. IPv6 entries can reach a nil `To4()` dereference in response construction.

`StartFunctionGC`, `StartAutoHealer`, `StartHeartbeat`, and `StartDNSServer` have no production call sites in `cmd`/`internal`. Daemon-wide impact is therefore conditional on future wiring or direct library use.

**Remediation:** copy packet data before goroutine dispatch, bound concurrency, validate address families, return copies of shared state, and add race tests before wiring these components.

---

### MED-04 — Security documentation and audit tooling overstate current guarantees

**Evidence:** `SECURITY.md:24-36`; `docs/architecture/security.md:38`, `155`, `203`; `docs/status/known-issues.md:12`; `scripts/audit.sh:39-75`, `104-160`, `228-260`.

Confirmed drift includes:

- `SECURITY.md` says default seccomp is not applied; current init applies it, while custom seccomp/AppArmor profiles are rejected.
- `SECURITY.md` says image layers reject hardlinks and special devices; layer extraction permits safe hardlinks and ignores unsupported special entries rather than rejecting them.
- `SECURITY.md` says bridge `route_localnet` stays off unless the global flag is set; current code enables it per Cardinal bridge after installing INPUT guards.
- `SECURITY.md` says all installers verify digests; several do not.
- `SECURITY.md` describes updater signature verification incorrectly.
- `docs/architecture/security.md` implies the runtime policy is shared by all CLI/API surfaces; Compose and blueprints bypass it.
- `docs/status/known-issues.md` was last audited at `2.4.11` / `64bf22f`, not this revision.
- `scripts/audit.sh` reports PASS for the mere presence of keywords such as `sha256sum` or `cosign`, even when verification is optional or authenticates a different object.

**Impact:** operators and contributors can rely on controls that are absent, bypassed, or materially different from the documentation.  
**Remediation:** refresh the security documents and known-issues register against this commit; make the audit script validate call sites and artifact identity, and label heuristic output as non-authoritative.

## 7. Verified controls worth preserving

The review found substantive controls that should not be lost while fixing the issues above:

- mandatory bearer authentication on every API bind, including loopback, with constant-time comparison;
- Host-header and CORS guards, an 8 MiB request-body cap, and server timeouts;
- namespace inode identity validation before exec/copy/healthcheck/top operations;
- hardened `exec` path that scrubs daemon environment and applies capability, UID, `no_new_privs`, and seccomp policy when the helper is intact;
- default allow-by-default seccomp installed before workload `execve`, with fail-closed handling for unsupported custom profiles;
- safe default capability set excluding `SYS_ADMIN`, `SYS_MODULE`, and `MKNOD`;
- protected host-path blocklist, symlink resolution, and container mount-target validation;
- image import staging and extensive path/link/size checks; layer extraction path and decompression caps;
- registry strict allowlist enabled by default and an internal-address preflight check, despite the bypasses in HIGH-05;
- substantial backup path, symlink, duplicate-entry, and special-file validation;
- atomic state writes with restrictive directory/file modes;
- metrics endpoint bearer authentication by default.

## 8. Accepted risks and architectural limitations

These are not presented as new vulnerabilities, but they materially affect exploitability and deployment safety:

- Cardinal is a shared-kernel runtime, not a VM boundary.
- Default containers run as host UID 0; there is no user namespace by default.
- Default seccomp is allow-by-default, not a complete syscall allowlist.
- AppArmor, SELinux labeling, and custom seccomp profiles are not enforced.
- There is no device cgroup.
- An API token or local root CLI is root-equivalent.
- Plain HTTP is the default for the API and cluster RPC.
- Local image verification proves internal consistency, not registry provenance or tag immutability.
- Container JSON has no cross-process read-modify-write lock; atomic writes prevent torn files but not lost updates.
- Host-port probing and firewall installation have TOCTOU windows.
- Hostile builds and hostile multi-tenant workloads require an independent sandbox or VM.

## 9. Vendored dependency status

`vendor/modules.txt` records 15 vendored modules, including `BurntSushi/toml v1.6.0`, `prometheus/client_golang v1.25.0`, `cobra v1.10.2`, `golang.org/x/sys v0.49.0`, `protobuf v1.36.12`, and `yaml.v3 v3.0.1`.

No vulnerability database or vendored-source audit was performed because the required tooling was unavailable. This report makes no claim that the dependency set is free of known vulnerabilities.

## 10. Recommended remediation order

### P0 — before relying on Cardinal for untrusted workloads

1. Fix updater artifact/signature binding (CRIT-01).
2. Move exec policy outside the container and fail closed on provisioning errors (CRIT-02).
3. Remove direct container-binary execution from `top` (CRIT-03).
4. Gate or forbid `MKNOD` until device cgroups exist (CRIT-04).
5. Redesign builder isolation and validate `WORKDIR`/exec-form handling (CRIT-05).
6. Remove direct cp/healthcheck fallbacks (HIGH-03).

### P1 — before remote, cluster, or delegated API use

1. Enforce runtime policy centrally for Compose, blueprints, API, scheduler, and FaaS.
2. Fix nonnumeric-user handling and recursive volume permissions.
3. Fix registry push routing and registry SSRF/size controls.
4. Make API prune non-destructive and bound API output/rate-limiter state.
5. Add cluster TLS/mutual identity and validate peer addresses.
6. Repair network-policy wiring and user-network metadata guards.
7. Make cgroup/PID/disk/device controls fail closed when requested.

### P2 — correctness, supply chain, and operational trust

1. Harden installers and CI artifact verification; pin immutable revisions.
2. Add backup authenticity and extraction/resource limits.
3. Complete scheduler/FaaS propagation and concurrency fixes.
4. Wire comprehensive audit logging.
5. Fix or keep dormant the DNS/background components.
6. Refresh security documentation and replace heuristic audit PASS results with evidence-bearing checks.

## 11. Conclusion

The audited revision contains several strong primitives, but multiple source-confirmed paths bypass or undermine them. The most urgent work is to ensure that privileged operations never execute container-controlled policy or binaries, that update signatures authenticate the exact installed artifact, and that dangerous capabilities/build steps cannot silently inherit host authority. Until those issues are fixed and runtime-tested on supported Linux kernels, Cardinal should be used only with trusted workloads and trusted build inputs, or inside an independent VM/sandbox boundary.
