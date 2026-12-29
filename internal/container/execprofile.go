//go:build linux

package container

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	// ExecHelperPath is the read-only bind mount of the Cardinal binary used
	// after entering a container's namespaces.
	ExecHelperPath = "/cardinal/.cardinal"

	// ExecHelperDir is the container-local directory containing the helper.
	ExecHelperDir = "/cardinal"

	// ExecProfileFD is inherited by the helper. The profile is a host-owned
	// memfd, never a file in the container rootfs.
	ExecProfileFD = 3

	maxExecProfileSize = 16 << 20
)

// ExecProfile describes the policy applied to a process launched inside a
// container. It is constructed on the host from trusted container state and
// passed to the helper through an inherited file descriptor.
type ExecProfile struct {
	UID     int  `json:"uid"`
	GID     int  `json:"gid"`
	HasUser bool `json:"has_user"`

	Capabilities []string `json:"capabilities"`
	WorkingDir   string   `json:"working_dir,omitempty"`
	Env          []string `json:"env,omitempty"`
}

// buildExecProfile is kept for tests and callers that only use numeric users.
func buildExecProfile(c *Container) (*ExecProfile, error) {
	return buildExecProfileAtRoot(c, "")
}

// buildExecProfileAtRoot resolves the container user against root (normally
// /proc/<pid>/root). Named users are never silently ignored.
func buildExecProfileAtRoot(c *Container, root string) (*ExecProfile, error) {
	keep, err := requestedCapabilities(c)
	if err != nil {
		return nil, err
	}
	caps := make([]string, 0, len(keep))
	for name := range keep {
		caps = append(caps, name)
	}
	sort.Strings(caps)

	uid, gid, hasUser, err := resolveContainerUser(c.User, root)
	if err != nil {
		return nil, err
	}
	if err := validateRunningExecMapping(c.PID, uid, gid, hasUser); err != nil {
		return nil, err
	}
	return &ExecProfile{
		UID:          uid,
		GID:          gid,
		HasUser:      hasUser,
		Capabilities: caps,
		WorkingDir:   c.WorkingDir,
		Env:          append([]string(nil), c.Env...),
	}, nil
}

// resolveContainerUser implements numeric and name-based Docker user syntax.
// Unknown names and malformed values fail closed instead of leaving UID 0.
func resolveContainerUser(user, root string) (uid, gid int, hasUser bool, err error) {
	if strings.TrimSpace(user) == "" {
		return 0, 0, false, nil
	}
	parts := strings.Split(user, ":")
	if len(parts) > 2 || strings.TrimSpace(parts[0]) == "" {
		return 0, 0, false, fmt.Errorf("invalid container user %q", user)
	}

	uid, numeric, err := resolveUserID(parts[0], root, false)
	if err != nil {
		return 0, 0, false, fmt.Errorf("resolve container user %q: %w", user, err)
	}
	gid = uid
	if len(parts) == 2 && parts[1] != "" {
		gid, _, err = resolveUserID(parts[1], root, true)
		if err != nil {
			return 0, 0, false, fmt.Errorf("resolve container group %q: %w", parts[1], err)
		}
	} else if !numeric {
		gid, err = passwdGID(parts[0], root)
		if err != nil {
			return 0, 0, false, err
		}
	}
	return uid, gid, true, nil
}

func resolveUserID(value, root string, group bool) (int, bool, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false, fmt.Errorf("empty user or group name")
	}
	if n, err := strconv.ParseUint(value, 10, 32); err == nil {
		return int(n), true, nil
	}

	path := "etc/passwd"
	if group {
		path = "etc/group"
	}
	if root == "" {
		root = "/"
	}
	data, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		return 0, false, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > 4<<20 {
		return 0, false, fmt.Errorf("%s is too large", path)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		// Both passwd UID and group GID are field 3.
		if len(fields) < 3 || fields[0] != value {
			continue
		}
		n, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			return 0, false, fmt.Errorf("invalid %s entry for %q", path, value)
		}
		return int(n), false, nil
	}
	return 0, false, fmt.Errorf("%q not found in %s", value, path)
}

func passwdGID(name, root string) (int, error) {
	if root == "" {
		root = "/"
	}
	data, err := os.ReadFile(filepath.Join(root, "etc/passwd"))
	if err != nil {
		return 0, fmt.Errorf("read etc/passwd: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 4 && fields[0] == name {
			n, err := strconv.ParseUint(fields[3], 10, 32)
			if err != nil {
				return 0, fmt.Errorf("invalid gid for user %q", name)
			}
			return int(n), nil
		}
	}
	return 0, fmt.Errorf("user %q not found in etc/passwd", name)
}

// newExecProfileFile creates an anonymous host-owned file containing the
// profile. ExtraFiles maps it to ExecProfileFD in the helper process.
func newExecProfileFile(c *Container) (*os.File, error) {
	return newExecProfileFileAtRoot(c, fmt.Sprintf("/proc/%d/root", c.PID))
}

func newExecProfileFileAtRoot(c *Container, root string) (*os.File, error) {
	profile, err := buildExecProfileAtRoot(c, root)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return nil, fmt.Errorf("encode exec profile: %w", err)
	}
	if len(data) > maxExecProfileSize {
		return nil, fmt.Errorf("exec profile exceeds %d bytes", maxExecProfileSize)
	}
	fd, err := unix.MemfdCreate("cardinal-exec-profile", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("create exec profile memfd: %w", err)
	}
	f := os.NewFile(uintptr(fd), "cardinal-exec-profile")
	if f == nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("create exec profile file")
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write exec profile: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func decodeExecProfile(r io.Reader) (*ExecProfile, error) {
	limited := io.LimitReader(r, maxExecProfileSize+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(data) > maxExecProfileSize {
		return nil, fmt.Errorf("exec profile exceeds %d bytes", maxExecProfileSize)
	}
	var profile ExecProfile
	if err := json.Unmarshal(data, &profile); err != nil {
		return nil, fmt.Errorf("parse exec profile: %w", err)
	}
	return &profile, nil
}

// ensureExecHelper verifies that the container has the expected read-only
// helper mount. A writable or replaced helper is never accepted.
func (c *Container) ensureExecHelper() error {
	_, _, merged := c.OverlayDirs()
	hostPath := filepath.Join(merged, strings.TrimPrefix(ExecHelperPath, "/"))
	info, err := os.Stat(hostPath)
	if err != nil {
		return fmt.Errorf("exec helper is not provisioned (restart the container): %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("exec helper is not a regular executable")
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate cardinal binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	selfInfo, err := os.Stat(self)
	if err != nil {
		return fmt.Errorf("stat cardinal binary: %w", err)
	}
	if !os.SameFile(info, selfInfo) {
		return fmt.Errorf("exec helper identity does not match the running Cardinal binary")
	}
	readOnly, err := isReadOnlyMount(hostPath)
	if err != nil {
		return fmt.Errorf("verify exec helper mount: %w", err)
	}
	if !readOnly {
		return fmt.Errorf("exec helper mount is not read-only (restart the container)")
	}
	return nil
}

func isReadOnlyMount(path string) (bool, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false, err
	}
	target := filepath.Clean(path)
	best := ""
	readOnly := false
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		separator := -1
		for i := 6; i < len(fields); i++ {
			if fields[i] == "-" {
				separator = i
				break
			}
		}
		if separator < 0 || separator+3 >= len(fields) {
			continue
		}
		mountPoint := unescapeMountInfo(fields[4])
		if mountPoint == target && len(mountPoint) > len(best) {
			best = mountPoint
			for _, option := range strings.Split(fields[5], ",") {
				if option == "ro" {
					readOnly = true
				}
			}
		}
	}
	if best == "" {
		return false, nil
	}
	return readOnly, nil
}

func unescapeMountInfo(value string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(value)
}

// ensureNoSymlinkComponents creates a directory below root without following
// image-supplied symlinks.
func ensureNoSymlinkComponents(root, relative string) (string, error) {
	current := filepath.Clean(root)
	rel := filepath.Clean(relative)
	if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid helper directory %q", relative)
	}
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if err := os.Mkdir(current, 0755); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("helper path component %s is not a real directory", current)
		}
	}
	return current, nil
}

// bindExecHelper mounts the running Cardinal binary read-only. Failure is
// fatal because exec/cp/healthcheck must never fall back to direct execution.
func bindExecHelper(merged string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate cardinal binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	info, err := os.Stat(self)
	if err != nil {
		return fmt.Errorf("stat cardinal binary: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cardinal binary is not a regular file")
	}

	dir, err := ensureNoSymlinkComponents(merged, strings.TrimPrefix(ExecHelperDir, "/"))
	if err != nil {
		return fmt.Errorf("prepare helper directory: %w", err)
	}
	target := filepath.Join(dir, filepath.Base(ExecHelperPath))
	if existing, err := os.Lstat(target); err == nil {
		if existing.Mode()&os.ModeSymlink != 0 || !existing.Mode().IsRegular() {
			return fmt.Errorf("helper target is not a regular file")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY, 0755)
	if err != nil {
		return fmt.Errorf("create helper target: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := syscall.Mount(self, target, "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind mount helper: %w", err)
	}
	if err := syscall.Mount("", target, "", syscall.MS_BIND|syscall.MS_REMOUNT|syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
		_ = syscall.Unmount(target, syscall.MNT_DETACH)
		return fmt.Errorf("remount helper read-only: %w", err)
	}
	return nil
}
