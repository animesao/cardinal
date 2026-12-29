//go:build linux

package container

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"cardinal/internal/userns"
)

const (
	usernsOwnershipHelperArg      = "--cardinal-userns-ownership-helper"
	usernsOwnershipHelperInnerArg = "--cardinal-userns-ownership-helper-inner"
	maxRestoreOwnershipManifest   = 64 << 20
	usernsOwnershipHelperTimeout  = 10 * time.Minute
	rootlessOwnershipHelperBinary = "unshare"
)

// RestoreOwnership describes one restored path whose archive ownership must be
// applied. UID/GID are archive (container-relative) IDs.
type RestoreOwnership struct {
	Path    string `json:"path"`
	UID     uint32 `json:"uid"`
	GID     uint32 `json:"gid"`
	Mode    uint32 `json:"mode,omitempty"`
	Symlink bool   `json:"symlink,omitempty"`
}

// LoadRootlessMappingPlan exposes the validated current-user mapping plan for
// host tools such as backup creation and restore validation.
func LoadRootlessMappingPlan() (userns.Plan, error) {
	return loadRootlessMappingPlan()
}

func validateRootlessContainerUser(plan userns.Plan, user, root string) error {
	uid, gid, hasUser, err := resolveContainerUser(user, root)
	if err != nil {
		return err
	}
	if !hasUser {
		return nil
	}
	if uid < 0 || gid < 0 {
		return fmt.Errorf("container user %q resolved to a negative ID %d:%d", user, uid, gid)
	}
	return userns.ValidateContainerUser(plan, uint64(uid), uint64(gid))
}

func selfUserNamespacePlan() (userns.Plan, error) {
	uidData, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return userns.Plan{}, fmt.Errorf("read /proc/self/uid_map: %w", err)
	}
	uidMaps, err := userns.Parse(uidData)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("parse /proc/self/uid_map: %w", err)
	}
	gidData, err := os.ReadFile("/proc/self/gid_map")
	if err != nil {
		return userns.Plan{}, fmt.Errorf("read /proc/self/gid_map: %w", err)
	}
	gidMaps, err := userns.Parse(gidData)
	if err != nil {
		return userns.Plan{}, fmt.Errorf("parse /proc/self/gid_map: %w", err)
	}
	return userns.Plan{UID: uidMaps, GID: gidMaps}, nil
}

func validateRootlessInitUser(uid, gid int, hasUser bool) error {
	if !hasUser {
		return nil
	}
	if uid < 0 || gid < 0 {
		return fmt.Errorf("container user resolved to a negative ID %d:%d", uid, gid)
	}
	plan, err := selfUserNamespacePlan()
	if err != nil {
		return err
	}
	return userns.ValidateContainerIDs(plan, uint64(uid), uint64(gid))
}

func validateRunningExecMapping(pid, uid, gid int, hasUser bool) error {
	if pid <= 0 || !IsRootless() {
		return nil
	}
	uidData, err := os.ReadFile(fmt.Sprintf("/proc/%d/uid_map", pid))
	if err != nil {
		return fmt.Errorf("read container uid_map: %w", err)
	}
	uidMaps, err := userns.Parse(uidData)
	if err != nil {
		return fmt.Errorf("parse container uid_map: %w", err)
	}
	gidData, err := os.ReadFile(fmt.Sprintf("/proc/%d/gid_map", pid))
	if err != nil {
		return fmt.Errorf("read container gid_map: %w", err)
	}
	gidMaps, err := userns.Parse(gidData)
	if err != nil {
		return fmt.Errorf("parse container gid_map: %w", err)
	}
	if !hasUser {
		uid, gid = 0, 0
	}
	if uid < 0 || gid < 0 {
		return fmt.Errorf("exec user resolved to a negative ID %d:%d", uid, gid)
	}
	plan := userns.Plan{UID: uidMaps, GID: gidMaps}
	if err := userns.ValidateContainerIDs(plan, uint64(uid), uint64(gid)); err != nil {
		return fmt.Errorf("exec user is not mapped in the container user namespace: %w", err)
	}
	return nil
}

func applyRootlessSecretOwnership(c *Container) error {
	allMounts := append(append([]SecretMount(nil), c.Secrets...), c.Configs...)
	var plan *userns.Plan
	for _, sm := range allMounts {
		if sm.Data == "" || (sm.UID == "" && sm.GID == "") {
			continue
		}
		uid, gid := -1, -1
		if sm.UID != "" {
			if parsed, err := strconv.Atoi(sm.UID); err == nil {
				uid = parsed
			}
		}
		if sm.GID != "" {
			if parsed, err := strconv.Atoi(sm.GID); err == nil {
				gid = parsed
			}
		}
		if uid < 0 && gid < 0 {
			continue
		}
		if plan == nil {
			p, err := selfUserNamespacePlan()
			if err != nil {
				return err
			}
			plan = &p
		}
		if uid >= 0 {
			if _, err := userns.RequireContainerToHost(plan.UID, uint64(uid), "UID"); err != nil {
				return fmt.Errorf("secret %s: %w", sm.Target, err)
			}
		}
		if gid >= 0 {
			if _, err := userns.RequireContainerToHost(plan.GID, uint64(gid), "GID"); err != nil {
				return fmt.Errorf("secret %s: %w", sm.Target, err)
			}
		}
		target, err := safeContainerFilePath("/", sm.Target)
		if err != nil {
			return fmt.Errorf("unsafe secret target %q: %w", sm.Target, err)
		}
		info, err := os.Lstat(target)
		if err != nil {
			return fmt.Errorf("stat secret %s: %w", sm.Target, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("chown secret %s: target is a symlink", sm.Target)
		}
		if err := os.Lchown(target, uid, gid); err != nil {
			return fmt.Errorf("chown secret %s in rootless user namespace: %w", sm.Target, err)
		}
		mode := os.FileMode(sm.Mode)
		if mode == 0 {
			mode = 0444
		}
		if err := os.Chmod(target, mode); err != nil {
			return fmt.Errorf("chmod secret %s: %w", sm.Target, err)
		}
	}
	return nil
}

func validateRestoreOwnershipChanges(changes []RestoreOwnership, plan *userns.Plan) error {
	for _, change := range changes {
		if change.Path == "" || !filepath.IsAbs(change.Path) || strings.ContainsRune(change.Path, 0) {
			return fmt.Errorf("unsafe restore ownership path %q", change.Path)
		}
		clean := filepath.Clean(change.Path)
		if clean != change.Path {
			return fmt.Errorf("restore ownership path %q is not clean", change.Path)
		}
		if uint64(change.UID) > userns.MaxID || uint64(change.GID) > userns.MaxID {
			return fmt.Errorf("restore ownership for %s exceeds the 32-bit ID space", change.Path)
		}
		if plan == nil {
			continue
		}
		if _, err := userns.RequireContainerToHost(plan.UID, uint64(change.UID), "UID"); err != nil {
			return fmt.Errorf("restore ownership for %s: %w", change.Path, err)
		}
		if _, err := userns.RequireContainerToHost(plan.GID, uint64(change.GID), "GID"); err != nil {
			return fmt.Errorf("restore ownership for %s: %w", change.Path, err)
		}
	}
	return nil
}

func applyRestoreOwnershipDirect(changes []RestoreOwnership) error {
	for _, change := range changes {
		if err := os.Lchown(change.Path, int(change.UID), int(change.GID)); err != nil {
			return fmt.Errorf("chown %s: %w", change.Path, err)
		}
		if !change.Symlink && change.Mode != 0 {
			if err := os.Chmod(change.Path, os.FileMode(change.Mode)); err != nil {
				return fmt.Errorf("chmod %s: %w", change.Path, err)
			}
		}
	}
	return nil
}

// ApplyRestoreOwnership applies archive ownership to restored container data
// and named volumes. Rootful mode chowns directly; rootless mode enters a
// mapped user namespace so container IDs translate to host euid/subuids.
// Bind mounts are never passed here.
func ApplyRestoreOwnership(changes []RestoreOwnership) error {
	if len(changes) == 0 {
		return nil
	}
	if !IsRootless() {
		if err := validateRestoreOwnershipChanges(changes, nil); err != nil {
			return err
		}
		return applyRestoreOwnershipDirect(changes)
	}
	plan, err := loadRootlessMappingPlan()
	if err != nil {
		return fmt.Errorf("load rootless mapping for restore ownership: %w", err)
	}
	if err := validateRestoreOwnershipChanges(changes, &plan); err != nil {
		return err
	}
	return applyRootlessRestoreOwnershipHelper(plan, changes)
}

func applyRootlessRestoreOwnershipHelper(plan userns.Plan, changes []RestoreOwnership) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	unsharePath, err := exec.LookPath(rootlessOwnershipHelperBinary)
	if err != nil {
		return fmt.Errorf("%s not found in PATH: install util-linux", rootlessOwnershipHelperBinary)
	}
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("ownership helper ready pipe: %w", err)
	}
	goR, goW, err := os.Pipe()
	if err != nil {
		_ = readyR.Close()
		_ = readyW.Close()
		return fmt.Errorf("ownership helper release pipe: %w", err)
	}
	manifest, err := json.Marshal(changes)
	if err != nil {
		_ = readyR.Close()
		_ = readyW.Close()
		_ = goR.Close()
		_ = goW.Close()
		return fmt.Errorf("encode restore ownership manifest: %w", err)
	}
	if len(manifest) > maxRestoreOwnershipManifest {
		_ = readyR.Close()
		_ = readyW.Close()
		_ = goR.Close()
		_ = goW.Close()
		return fmt.Errorf("restore ownership manifest exceeds %d bytes", maxRestoreOwnershipManifest)
	}

	ctx, cancel := context.WithTimeout(context.Background(), usernsOwnershipHelperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, unsharePath,
		"--user", "--fork", "--kill-child",
		exe, usernsOwnershipHelperArg)
	cmd.Env = []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		usernsReadyEnv + "=3",
		usernsGoEnv + "=4",
		usernsHostUIDEnv + "=" + strconv.Itoa(os.Geteuid()),
		usernsHostGIDEnv + "=" + strconv.Itoa(os.Getegid()),
	}
	cmd.ExtraFiles = []*os.File{readyW, goR}
	cmd.Stdin = bytes.NewReader(manifest)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		_ = readyR.Close()
		_ = readyW.Close()
		_ = goR.Close()
		_ = goW.Close()
		return fmt.Errorf("start ownership helper: %w", err)
	}
	_ = readyW.Close()
	_ = goR.Close()
	defer func() { _ = readyR.Close() }()

	abortHelper := func() {
		_ = releaseUserns(goW, false)
		_ = goW.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}

	if err := awaitUsernsReady(readyR); err != nil {
		abortHelper()
		return fmt.Errorf("ownership helper user namespace handshake: %w", err)
	}
	_ = readyR.Close()
	pid := findChildPID(cmd.Process.Pid)
	if pid <= 0 {
		abortHelper()
		return fmt.Errorf("could not determine ownership helper PID")
	}
	if err := applyUserNamespaceMappings(pid, plan); err != nil {
		abortHelper()
		return fmt.Errorf("ownership helper user namespace mapping: %w", err)
	}
	if err := releaseUserns(goW, true); err != nil {
		abortHelper()
		return fmt.Errorf("release ownership helper: %w", err)
	}
	_ = goW.Close()

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case err := <-waitDone:
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return fmt.Errorf("ownership helper timed out after %s", usernsOwnershipHelperTimeout)
			}
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				return fmt.Errorf("ownership helper failed: %w", err)
			}
			return fmt.Errorf("ownership helper failed: %s: %w", msg, err)
		}
		return nil
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitDone
		return fmt.Errorf("ownership helper timed out after %s", usernsOwnershipHelperTimeout)
	}
}

func applyRestoreOwnershipInsideNamespace(changes []RestoreOwnership) error {
	if err := validateRestoreOwnershipChanges(changes, nil); err != nil {
		return err
	}
	for _, change := range changes {
		info, _ := os.Lstat(change.Path)
		fileOwner := "?"
		if info != nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				fileOwner = fmt.Sprintf("%d:%d", st.Uid, st.Gid)
			}
		}
		if err := os.Lchown(change.Path, int(change.UID), int(change.GID)); err != nil {
			return fmt.Errorf("chown %s: %w (euid=%d file=%s uid_map=%s gid_map=%s cap_eff=%s)", change.Path, err, os.Geteuid(), fileOwner, strings.TrimSpace(string(mustReadFile("/proc/self/uid_map"))), strings.TrimSpace(string(mustReadFile("/proc/self/gid_map"))), strings.TrimSpace(capEffLine()))
		}
		if !change.Symlink && change.Mode != 0 {
			if err := os.Chmod(change.Path, os.FileMode(change.Mode)); err != nil {
				return fmt.Errorf("chmod %s: %w", change.Path, err)
			}
		}
	}
	return nil
}

func runUsernsOwnershipHelper() error {
	if strings.TrimSpace(os.Getenv(usernsReadyEnv)) == "" || strings.TrimSpace(os.Getenv(usernsGoEnv)) == "" {
		return fmt.Errorf("ownership helper requires a user namespace handshake")
	}
	if err := waitForUserNamespaceSetup(); err != nil {
		return err
	}
	// This process was exec'd before the parent wrote UID/GID maps, so execve
	// cleared capabilities. After mapping, a fresh exec gets full userns caps.
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve ownership helper executable: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxRestoreOwnershipManifest+1))
	if err != nil {
		return fmt.Errorf("read ownership manifest: %w", err)
	}
	if len(data) > maxRestoreOwnershipManifest {
		return fmt.Errorf("ownership manifest exceeds %d bytes", maxRestoreOwnershipManifest)
	}
	cmd := exec.Command(exe, usernsOwnershipHelperInnerArg)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = os.Stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func runUsernsOwnershipHelperInner() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("ownership helper is not uid 0 inside the user namespace (got %d)", os.Geteuid())
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxRestoreOwnershipManifest+1))
	if err != nil {
		return fmt.Errorf("read ownership manifest: %w", err)
	}
	if len(data) > maxRestoreOwnershipManifest {
		return fmt.Errorf("ownership manifest exceeds %d bytes", maxRestoreOwnershipManifest)
	}
	var changes []RestoreOwnership
	if err := json.Unmarshal(data, &changes); err != nil {
		return fmt.Errorf("parse ownership manifest: %w", err)
	}
	return applyRestoreOwnershipInsideNamespace(changes)
}

func capEffLine() string {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return "?"
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "CapEff:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "CapEff:"))
		}
	}
	return "?"
}

func mustReadFile(path string) []byte {
	data, _ := os.ReadFile(path)
	return data
}

// UsernsOwnershipHelperMain handles the internal helper process mode. It
// returns -1 for normal CLI invocations.
func UsernsOwnershipHelperMain(args []string) int {
	if len(args) != 2 {
		return -1
	}
	var err error
	switch args[1] {
	case usernsOwnershipHelperArg:
		err = runUsernsOwnershipHelper()
	case usernsOwnershipHelperInnerArg:
		err = runUsernsOwnershipHelperInner()
	default:
		return -1
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ownership-helper: %v\n", err)
		return 1
	}
	return 0
}
