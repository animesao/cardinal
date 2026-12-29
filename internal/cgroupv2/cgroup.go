// Package cgroupv2 contains platform-neutral parsing and planning helpers for
// cgroup v2 delegation. Kernel writes live in internal/container.
package cgroupv2

import (
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// ParseProcSelfCgroup extracts the cgroup v2 unified path from
// /proc/self/cgroup. It requires exactly one "0::<path>" entry and rejects
// traversal or non-absolute paths.
func ParseProcSelfCgroup(data []byte) (string, error) {
	var v2Path string
	found := false
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			return "", fmt.Errorf("line %d: malformed /proc/self/cgroup entry %q", i+1, line)
		}
		if parts[0] != "0" || parts[1] != "" {
			// Legacy v1 controller line.
			continue
		}
		if found {
			return "", fmt.Errorf("multiple cgroup v2 entries in /proc/self/cgroup")
		}
		found = true
		v2Path = parts[2]
	}
	if !found {
		return "", fmt.Errorf("no cgroup v2 unified entry (0::) in /proc/self/cgroup; cgroup v2 is required")
	}
	if v2Path == "" || !strings.HasPrefix(v2Path, "/") {
		return "", fmt.Errorf("invalid cgroup v2 path %q", v2Path)
	}
	if strings.ContainsRune(v2Path, '\x00') {
		return "", fmt.Errorf("invalid cgroup v2 path containing NUL")
	}
	for _, part := range strings.Split(v2Path, "/") {
		if part == ".." {
			return "", fmt.Errorf("cgroup v2 path %q contains parent traversal", v2Path)
		}
	}
	cleaned := path.Clean(v2Path)
	if !strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("invalid cgroup v2 path %q", v2Path)
	}
	return cleaned, nil
}

// JoinMountPath joins a cgroup path to the cgroup mount root and guarantees
// that the result stays inside the mount root.
func JoinMountPath(mountRoot, cgroupPath string) (string, error) {
	if mountRoot == "" || cgroupPath == "" || !strings.HasPrefix(cgroupPath, "/") {
		return "", fmt.Errorf("invalid cgroup mount path %q or cgroup path %q", mountRoot, cgroupPath)
	}
	root, err := filepath.Abs(mountRoot)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(root, filepath.FromSlash(cgroupPath))
	rel, err := filepath.Rel(root, joined)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("cgroup path %q escapes mount root %q", cgroupPath, mountRoot)
	}
	return joined, nil
}

// SafeChild validates a single path component (for example a container ID or
// an internal cgroup directory name) and joins it to parent.
func SafeChild(parent, name string) (string, error) {
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("invalid cgroup component %q", name)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return "", fmt.Errorf("invalid cgroup component %q", name)
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return "", fmt.Errorf("invalid cgroup component %q", name)
	}
	cleanParent := filepath.Clean(parent)
	return filepath.Join(cleanParent, name), nil
}

// ParseList tokenizes a controller list from cgroup.controllers or
// cgroup.subtree_control. Tokens keep order and duplicates are removed.
func ParseList(data []byte) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 8)
	for _, token := range strings.Fields(string(data)) {
		token = strings.TrimPrefix(token, "+")
		if token == "" || strings.HasPrefix(token, "-") || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	return out
}

// MissingControllers returns required controllers that are absent from have,
// in the order of required.
func MissingControllers(have, required []string) []string {
	set := make(map[string]bool, len(have))
	for _, name := range have {
		set[name] = true
	}
	var missing []string
	seen := make(map[string]bool)
	for _, name := range required {
		if name == "" || seen[name] || set[name] {
			continue
		}
		seen[name] = true
		missing = append(missing, name)
	}
	return missing
}

// RequiredControllers returns the controllers a container cgroup needs.
// pids is always required because Cardinal applies a default pids.max.
func RequiredControllers(memoryLimit int64, cpuCount float64) []string {
	required := []string{"pids"}
	if memoryLimit > 0 {
		required = append(required, "memory")
	}
	if cpuCount > 0 {
		required = append(required, "cpu")
	}
	return required
}

// ParseProcs parses a cgroup.procs file into positive PIDs.
func ParseProcs(data []byte) ([]int, error) {
	var out []int
	for _, field := range strings.Fields(string(data)) {
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 0 {
			return nil, fmt.Errorf("invalid PID %q in cgroup.procs", field)
		}
		out = append(out, pid)
	}
	return out, nil
}

// EnableAction describes what must happen before controllers can be enabled
// in a delegated cgroup.
type EnableAction struct {
	Missing  []string
	MoveSelf bool
}

// PlanControllerEnable decides whether controllers can be enabled in a
// delegated cgroup. A cgroup with processes cannot enable domain controllers
// on its subtree; when the only member is the current process, Cardinal moves
// itself to a dedicated child first. Any other member makes the cgroup shared,
// so the operation fails closed even when controllers are already enabled.
func PlanControllerEnable(procs []int, selfPID int, enabled, required []string) (EnableAction, error) {
	var others []int
	for _, pid := range procs {
		if pid != selfPID {
			others = append(others, pid)
		}
	}
	if len(others) > 0 {
		if missing := MissingControllers(enabled, required); len(missing) > 0 {
			return EnableAction{}, fmt.Errorf("delegated cgroup contains other processes %v; cannot enable controllers %v without affecting unrelated processes; run cardinal in a dedicated delegated scope/service", others, missing)
		}
		return EnableAction{}, fmt.Errorf("delegated cgroup contains other processes %v; refusing to manage a shared cgroup; run cardinal in a dedicated delegated scope/service", others)
	}
	missing := MissingControllers(enabled, required)
	if len(missing) == 0 {
		return EnableAction{}, nil
	}
	if len(procs) == 0 {
		return EnableAction{Missing: missing}, nil
	}
	return EnableAction{Missing: missing, MoveSelf: true}, nil
}
