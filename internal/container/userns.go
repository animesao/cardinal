//go:build linux

package container

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"time"

	"cardinal/internal/userns"
)

const (
	usernsReadyEnv   = "CARDINAL_USERNS_READY_FD"
	usernsGoEnv      = "CARDINAL_USERNS_GO_FD"
	usernsHostUIDEnv = "CARDINAL_USERNS_HOST_UID"
	usernsHostGIDEnv = "CARDINAL_USERNS_HOST_GID"

	usernsHandshakeTimeout = 10 * time.Second
	mappingHelperTimeout   = 15 * time.Second
	probeChildTimeout      = 3 * time.Second
)

var (
	rootlessSubUIDPath = "/etc/subuid"
	rootlessSubGIDPath = "/etc/subgid"
)

// RootlessMappingStatus classifies the outcome of a rootless mapping probe so
// diagnostics can distinguish kernel, policy, configuration and runtime
// failures instead of reporting presence-only success.
type RootlessMappingStatus string

const (
	RootlessMappingNotRootless     RootlessMappingStatus = "not-rootless"
	RootlessMappingVerified        RootlessMappingStatus = "verified"
	RootlessMappingUnsupported     RootlessMappingStatus = "unsupported"
	RootlessMappingPolicyDisabled  RootlessMappingStatus = "policy-disabled"
	RootlessMappingHelperMissing   RootlessMappingStatus = "helper-missing"
	RootlessMappingSubordinateMiss RootlessMappingStatus = "subordinate-missing"
	RootlessMappingRejected        RootlessMappingStatus = "rejected"
)

func currentRootlessIdentity() (userns.Identity, error) {
	euid := os.Geteuid()
	egid := os.Getegid()
	if euid == 0 || egid == 0 {
		return userns.Identity{}, fmt.Errorf("rootless mapping requires non-root euid/egid (got %d:%d)", euid, egid)
	}
	username := ""
	if u, err := user.Current(); err == nil {
		username = u.Username
	}
	return userns.Identity{Username: username, UID: uint32(euid), GID: uint32(egid)}, nil
}

// loadRootlessMappingPlan reads /etc/subuid and /etc/subgid for the invoking
// user and converts them into a validated multi-range mapping plan.
func loadRootlessMappingPlan() (userns.Plan, error) {
	return loadMappingPlanFromFiles(rootlessSubUIDPath, rootlessSubGIDPath)
}

func loadMappingPlanFromFiles(uidPath, gidPath string) (userns.Plan, error) {
	identity, err := currentRootlessIdentity()
	if err != nil {
		return userns.Plan{}, err
	}
	uidData, err := os.ReadFile(uidPath)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("read %s: %w (install uidmap and add subordinate IDs with usermod --add-subuids/--add-subgids)", uidPath, err)
	}
	gidData, err := os.ReadFile(gidPath)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("read %s: %w (install uidmap and add subordinate IDs with usermod --add-subuids/--add-subgids)", gidPath, err)
	}
	uidRanges, err := userns.ParseSubID(uidData, identity.Username, identity.UID)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("parse %s: %w", uidPath, err)
	}
	if len(uidRanges) == 0 {
		return userns.Plan{}, fmt.Errorf("no subordinate UID range for user %q (uid %d) in %s; add one with: sudo usermod --add-subuids 100000-165535 %s", identity.Username, identity.UID, uidPath, identity.Username)
	}
	gidRanges, err := userns.ParseSubID(gidData, identity.Username, identity.GID)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("parse %s: %w", gidPath, err)
	}
	if len(gidRanges) == 0 {
		return userns.Plan{}, fmt.Errorf("no subordinate GID range for user %q (gid %d) in %s; add one with: sudo usermod --add-subgids 100000-165535 %s", identity.Username, identity.GID, gidPath, identity.Username)
	}
	plan, err := userns.BuildPlan(identity, uidRanges, gidRanges)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("build subordinate ID mapping: %w", err)
	}
	return plan, nil
}

// applyUserNamespaceMappings applies UID/GID maps to a child that is already
// running in a new user namespace. It writes setgroups=deny explicitly before
// gid_map, reads both maps back and verifies every extent. Any mismatch is an
// error; the caller must abort the child.
func applyUserNamespaceMappings(childPID int, plan userns.Plan) error {
	if childPID <= 0 {
		return fmt.Errorf("invalid container init PID %d", childPID)
	}
	if err := verifyChildUserNamespace(childPID); err != nil {
		return err
	}
	if err := runMappingHelper("newuidmap", userns.HelperArgs(childPID, plan.UID)); err != nil {
		return err
	}
	if err := readbackMap(childPID, "uid_map", plan.UID); err != nil {
		return err
	}
	if err := writeSetgroupsDeny(childPID); err != nil {
		return err
	}
	if err := runMappingHelper("newgidmap", userns.HelperArgs(childPID, plan.GID)); err != nil {
		return err
	}
	if err := readbackMap(childPID, "gid_map", plan.GID); err != nil {
		return err
	}
	if err := verifySetgroupsDeny(childPID); err != nil {
		return err
	}
	return nil
}

func verifyChildUserNamespace(pid int) error {
	if !pidAlive(pid) {
		return fmt.Errorf("container init process %d is not alive before mapping", pid)
	}
	child, err := os.Stat(fmt.Sprintf("/proc/%d/ns/user", pid))
	if err != nil {
		return fmt.Errorf("read child user namespace: %w", err)
	}
	parent, err := os.Stat("/proc/self/ns/user")
	if err != nil {
		return fmt.Errorf("read parent user namespace: %w", err)
	}
	if os.SameFile(child, parent) {
		return fmt.Errorf("PID %d is still in the parent user namespace; refusing to write maps", pid)
	}
	return nil
}

// runMappingHelper invokes a setuid mapping helper with an argument array. No
// shell is involved and the inherited environment is reduced to a safe PATH.
func runMappingHelper(name string, args []string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s not found in PATH: install the uidmap package", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), mappingHelperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s timed out after %s", name, mappingHelperTimeout)
	}
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 512 {
			msg = msg[:512] + "..."
		}
		if msg == "" {
			return fmt.Errorf("%s failed: %w", name, err)
		}
		return fmt.Errorf("%s failed: %s: %w", name, msg, err)
	}
	return nil
}

func readbackMap(pid int, name string, expected []userns.Mapping) error {
	path := fmt.Sprintf("/proc/%d/%s", pid, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	actual, err := userns.Parse(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if err := userns.Verify(expected, actual); err != nil {
		return fmt.Errorf("verify %s: %w (got %q)", path, err, strings.TrimSpace(string(data)))
	}
	return nil
}

// writeSetgroupsDeny disables setgroups(2) in the child namespace before
// gid_map is written. Modern newgidmap also writes deny when it self-maps; it
// treats an existing deny policy as a no-op, so this ordering is safe.
func writeSetgroupsDeny(pid int) error {
	path := fmt.Sprintf("/proc/%d/setgroups", pid)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "deny" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	_, werr := f.WriteString("deny")
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("write deny to %s: %w", path, werr)
	}
	if cerr != nil {
		return fmt.Errorf("close %s: %w", path, cerr)
	}
	return nil
}

func verifySetgroupsDeny(pid int) error {
	path := fmt.Sprintf("/proc/%d/setgroups", pid)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) != "deny" {
		return fmt.Errorf("%s is %q after mapping, want \"deny\"", path, strings.TrimSpace(string(data)))
	}
	return nil
}

// waitForUserNamespaceSetup is the in-namespace half of the bootstrap
// handshake. When the parent passes CARDINAL_USERNS_* descriptors, init
// announces readiness, blocks before any privileged setup until the parent has
// applied and verified the maps, then verifies its own identity and mapping
// before returning. In rootful mode no descriptors are passed and it is a
// no-op.
func waitForUserNamespaceSetup() error {
	readyValue := strings.TrimSpace(os.Getenv(usernsReadyEnv))
	goValue := strings.TrimSpace(os.Getenv(usernsGoEnv))
	if readyValue == "" && goValue == "" {
		return nil
	}
	if readyValue == "" || goValue == "" {
		return fmt.Errorf("incomplete user namespace handshake environment")
	}
	readyFD, err := strconv.Atoi(readyValue)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", usernsReadyEnv, err)
	}
	goFD, err := strconv.Atoi(goValue)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", usernsGoEnv, err)
	}
	if readyFD < 3 || goFD < 3 || readyFD == goFD {
		return fmt.Errorf("invalid user namespace handshake descriptors %d/%d", readyFD, goFD)
	}
	ready := os.NewFile(uintptr(readyFD), "cardinal-userns-ready")
	gate := os.NewFile(uintptr(goFD), "cardinal-userns-release")
	if ready == nil || gate == nil {
		return fmt.Errorf("user namespace handshake descriptors are unavailable")
	}
	defer func() { _ = ready.Close() }()
	defer func() { _ = gate.Close() }()

	if _, err := ready.WriteString("ready\n"); err != nil {
		return fmt.Errorf("signal user namespace readiness: %w", err)
	}
	_ = ready.Close()
	line, err := bufio.NewReader(gate).ReadString('\n')
	if err != nil {
		return fmt.Errorf("wait for user namespace mapping: %w", err)
	}
	if strings.TrimSpace(line) != "go" {
		return fmt.Errorf("rootless user namespace mapping was not completed")
	}
	return verifyMappedRootIdentity()
}

// initInUserNamespace reports whether InitContainer was launched with the
// rootless user namespace handshake. Inside the namespace euid is 0, so
// IsRootless cannot be used there.
func initInUserNamespace() bool {
	return strings.TrimSpace(os.Getenv(usernsReadyEnv)) != "" ||
		strings.TrimSpace(os.Getenv(usernsGoEnv)) != ""
}

// verifyMappedRootIdentity confirms from inside the namespace that container
// ID 0 maps to the expected unprivileged host ID and that setgroups is denied.
func verifyMappedRootIdentity() error {
	hostUID, err := parseHostIDEnv(usernsHostUIDEnv)
	if err != nil {
		return err
	}
	hostGID, err := parseHostIDEnv(usernsHostGIDEnv)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		return fmt.Errorf("container init is not uid/gid 0 inside the user namespace (got %d:%d)", os.Geteuid(), os.Getegid())
	}
	uidData, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return fmt.Errorf("read /proc/self/uid_map: %w", err)
	}
	if err := verifyZeroMapping(uidData, hostUID, "uid_map"); err != nil {
		return err
	}
	gidData, err := os.ReadFile("/proc/self/gid_map")
	if err != nil {
		return fmt.Errorf("read /proc/self/gid_map: %w", err)
	}
	if err := verifyZeroMapping(gidData, hostGID, "gid_map"); err != nil {
		return err
	}
	setgroups, err := os.ReadFile("/proc/self/setgroups")
	if err != nil {
		return fmt.Errorf("read /proc/self/setgroups: %w", err)
	}
	if strings.TrimSpace(string(setgroups)) != "deny" {
		return fmt.Errorf("/proc/self/setgroups is %q inside the namespace, want \"deny\"", strings.TrimSpace(string(setgroups)))
	}
	return nil
}

func parseHostIDEnv(name string) (uint64, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, fmt.Errorf("%s is not set", name)
	}
	id, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", name, value, err)
	}
	if id == 0 {
		return 0, fmt.Errorf("%s must not be host root", name)
	}
	return id, nil
}

func verifyZeroMapping(data []byte, expectedHost uint64, name string) error {
	maps, err := userns.Parse(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}
	found := false
	for _, m := range maps {
		if m.HostStart == 0 {
			return fmt.Errorf("%s maps host ID 0, which is not allowed", name)
		}
		if m.ContainerStart == 0 {
			found = true
			if m.HostStart != expectedHost || m.Length != 1 {
				return fmt.Errorf("%s maps container 0 to host range %d+%d, want host ID %d", name, m.HostStart, m.Length, expectedHost)
			}
		}
	}
	if !found {
		return fmt.Errorf("%s has no mapping for container ID 0", name)
	}
	return nil
}

func awaitUsernsReady(ready *os.File) error {
	if ready == nil {
		return fmt.Errorf("user namespace readiness pipe is unavailable")
	}
	result := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(ready).ReadString('\n')
		if err != nil {
			result <- fmt.Errorf("init exited before signaling user namespace readiness: %w", err)
			return
		}
		if strings.TrimSpace(line) != "ready" {
			result <- fmt.Errorf("unexpected user namespace readiness message %q", strings.TrimSpace(line))
			return
		}
		result <- nil
	}()
	select {
	case err := <-result:
		return err
	case <-time.After(usernsHandshakeTimeout):
		return fmt.Errorf("timed out after %s waiting for user namespace readiness", usernsHandshakeTimeout)
	}
}

func releaseUserns(gate *os.File, allow bool) error {
	if gate == nil {
		return fmt.Errorf("user namespace release pipe is unavailable")
	}
	message := "abort\n"
	if allow {
		message = "go\n"
	}
	_, err := gate.WriteString(message)
	return err
}

// ProbeRootlessMapping performs a real mapping attempt against a short-lived
// child in a new user namespace. It never requires root and does not touch
// container state. It classifies kernel, policy, helper, subordinate-ID and
// mapping failures separately.
func ProbeRootlessMapping() (RootlessMappingStatus, string) {
	if !IsRootless() {
		return RootlessMappingNotRootless, "running as root; rootless mapping probe is not required"
	}
	if _, err := os.Stat("/proc/self/ns/user"); err != nil {
		return RootlessMappingUnsupported, fmt.Sprintf("user namespaces are unavailable on this kernel: %v", err)
	}
	for _, helper := range []string{"newuidmap", "newgidmap"} {
		if _, err := exec.LookPath(helper); err != nil {
			return RootlessMappingHelperMissing, fmt.Sprintf("%s not found in PATH: install the uidmap package", helper)
		}
	}
	plan, err := loadRootlessMappingPlan()
	if err != nil {
		return RootlessMappingSubordinateMiss, err.Error()
	}
	unsharePath, err := exec.LookPath("unshare")
	if err != nil {
		return RootlessMappingRejected, "unshare not found in PATH"
	}
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		return RootlessMappingRejected, "sleep not found in PATH; cannot run mapping probe"
	}

	cmd := exec.Command(unsharePath, "--user", "--fork", "--kill-child", sleepPath, "30")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return RootlessMappingRejected, fmt.Sprintf("start unshare probe: %v", err)
	}
	reaped := false
	cleanup := func() {
		if !reaped {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			reaped = true
		}
	}
	defer cleanup()

	var childPID int
	deadline := time.Now().Add(probeChildTimeout)
	for time.Now().Before(deadline) {
		if pid := findChildPID(cmd.Process.Pid); pid > 0 && pidAlive(pid) {
			childPID = pid
			break
		}
		if !pidAlive(cmd.Process.Pid) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID == 0 {
		cleanup()
		detail := strings.TrimSpace(stderr.String())
		lower := strings.ToLower(detail)
		switch {
		case strings.Contains(lower, "operation not permitted"), strings.Contains(lower, "eperm"):
			return RootlessMappingPolicyDisabled, fmt.Sprintf("unprivileged user namespaces are disabled by system policy: %s", detail)
		case strings.Contains(lower, "invalid argument"), strings.Contains(lower, "function not implemented"), strings.Contains(lower, "not supported"):
			return RootlessMappingUnsupported, fmt.Sprintf("user namespace creation is not supported by the kernel: %s", detail)
		default:
			if detail == "" {
				detail = "no child process appeared"
			}
			return RootlessMappingRejected, fmt.Sprintf("probe did not reach mapping: %s", detail)
		}
	}
	if err := applyUserNamespaceMappings(childPID, plan); err != nil {
		cleanup()
		return RootlessMappingRejected, err.Error()
	}
	summary := fmt.Sprintf("uid_map %q; gid_map %q",
		strings.TrimSpace(userns.Format(plan.UID)),
		strings.TrimSpace(userns.Format(plan.GID)))
	cleanup()
	return RootlessMappingVerified, summary
}
