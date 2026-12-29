//go:build linux

package container

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"cardinal/internal/cgroupv2"
)

const (
	cgroupManagerName         = "cardinal-manager"
	cgroupContainerParentName = "cardinal"
	cgroupMigrationWindow     = 2 * time.Second
)

var (
	// Overridable in tests; production values point at the cgroup v2 mount.
	cgroupMountRoot    = cgroupRoot
	procSelfCgroupPath = "/proc/self/cgroup"

	rootlessCgroupMu     sync.Mutex
	rootlessCgroupBase   string
	rootlessCgroupParent string

	// Test hooks. Production implementations write directly to cgroupfs.
	cgroupMoveProcessTo       = moveProcessToCgroupDefault
	cgroupWriteSubtreeControl = writeSubtreeControlDefault
)

// RootlessCgroupStatus classifies delegated cgroup readiness for diagnostics.
type RootlessCgroupStatus string

const (
	RootlessCgroupNotRootless   RootlessCgroupStatus = "not-rootless"
	RootlessCgroupAvailable     RootlessCgroupStatus = "available"
	RootlessCgroupUnsupported   RootlessCgroupStatus = "unsupported"
	RootlessCgroupNotDelegated  RootlessCgroupStatus = "not-delegated"
	RootlessCgroupNoControllers RootlessCgroupStatus = "no-controllers"
	RootlessCgroupBlocked       RootlessCgroupStatus = "blocked"
)

type cgroupDelegationError struct {
	status RootlessCgroupStatus
	msg    string
}

func (e *cgroupDelegationError) Error() string { return e.msg }

func delegationHint(base string) string {
	return fmt.Sprintf("rootless cgroup delegation is unavailable at %s: run cardinal in a dedicated delegated cgroup, for example "+
		"`systemd-run --user --scope -p Delegate=yes -- cardinal ...` or set `Delegate=yes` on the systemd service unit", base)
}

func moveProcessToCgroupDefault(pid int, targetDir string) error {
	return os.WriteFile(filepath.Join(targetDir, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0644)
}

func writeSubtreeControlDefault(path string, add []string) error {
	tokens := make([]string, 0, len(add))
	for _, ctrl := range add {
		tokens = append(tokens, "+"+ctrl)
	}
	return os.WriteFile(path, []byte(strings.Join(tokens, " ")+"\n"), 0644)
}

func readCgroupList(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return cgroupv2.ParseList(data), nil
}

func readCgroupProcs(dir string) ([]int, error) {
	data, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return nil, err
	}
	return cgroupv2.ParseProcs(data)
}

func readSubtreeControllers(dir string) ([]string, error) {
	return readCgroupList(filepath.Join(dir, "cgroup.subtree_control"))
}

func readAvailableControllers(dir string) ([]string, error) {
	return readCgroupList(filepath.Join(dir, "cgroup.controllers"))
}

// loadDelegatedBase reads /proc/self/cgroup, resolves the current cgroup v2
// path and checks that the delegated base is writable. It never mutates state.
func loadDelegatedBase() (base string, available []string, err error) {
	if _, statErr := os.Stat(filepath.Join(cgroupMountRoot, "cgroup.controllers")); statErr != nil {
		return "", nil, &cgroupDelegationError{
			status: RootlessCgroupUnsupported,
			msg:    fmt.Sprintf("cgroup v2 unified hierarchy is not mounted at %s: %v", cgroupMountRoot, statErr),
		}
	}
	data, readErr := os.ReadFile(procSelfCgroupPath)
	if readErr != nil {
		return "", nil, &cgroupDelegationError{
			status: RootlessCgroupUnsupported,
			msg:    fmt.Sprintf("read %s: %v", procSelfCgroupPath, readErr),
		}
	}
	cgroupPath, parseErr := cgroupv2.ParseProcSelfCgroup(data)
	if parseErr != nil {
		return "", nil, &cgroupDelegationError{status: RootlessCgroupUnsupported, msg: parseErr.Error()}
	}
	base, joinErr := cgroupv2.JoinMountPath(cgroupMountRoot, cgroupPath)
	if joinErr != nil {
		return "", nil, &cgroupDelegationError{status: RootlessCgroupUnsupported, msg: joinErr.Error()}
	}
	info, statErr := os.Stat(base)
	if statErr != nil || !info.IsDir() {
		detail := statErr
		if detail == nil {
			detail = fmt.Errorf("not a directory")
		}
		return "", nil, &cgroupDelegationError{
			status: RootlessCgroupNotDelegated,
			msg:    delegationHint(base) + fmt.Sprintf(" (%s)", detail),
		}
	}
	if accessErr := unix.Access(base, unix.W_OK|unix.X_OK); accessErr != nil {
		return "", nil, &cgroupDelegationError{
			status: RootlessCgroupNotDelegated,
			msg:    delegationHint(base) + fmt.Sprintf(" (directory is not writable: %v)", accessErr),
		}
	}
	controllers, readErr := readAvailableControllers(base)
	if readErr != nil {
		return "", nil, &cgroupDelegationError{
			status: RootlessCgroupNotDelegated,
			msg:    delegationHint(base) + fmt.Sprintf(" (cannot read cgroup.controllers: %v)", readErr),
		}
	}
	for _, name := range []string{"cgroup.procs", "cgroup.subtree_control"} {
		if accessErr := unix.Access(filepath.Join(base, name), unix.W_OK); accessErr != nil {
			return "", nil, &cgroupDelegationError{
				status: RootlessCgroupNotDelegated,
				msg:    delegationHint(base) + fmt.Sprintf(" (%s is not writable: %v)", name, accessErr),
			}
		}
	}
	return base, controllers, nil
}

func ensureControllersAvailable(dir string, available, required []string) error {
	if missing := cgroupv2.MissingControllers(available, required); len(missing) > 0 {
		return fmt.Errorf("delegated cgroup %s does not expose required controller(s) %s (available: %s); "+
			"enable them in the parent delegation or request lower limits",
			dir, strings.Join(missing, ", "), strings.Join(available, " "))
	}
	return nil
}

func ensureControllersEnabled(dir string, available, required []string) error {
	if err := ensureControllersAvailable(dir, available, required); err != nil {
		return err
	}
	enabled, err := readSubtreeControllers(dir)
	if err != nil {
		return fmt.Errorf("read cgroup.subtree_control in %s: %w", dir, err)
	}
	missing := cgroupv2.MissingControllers(enabled, required)
	if len(missing) == 0 {
		return nil
	}
	subPath := filepath.Join(dir, "cgroup.subtree_control")
	if err := cgroupWriteSubtreeControl(subPath, missing); err != nil {
		return fmt.Errorf("enable cgroup controllers %s in %s: %w", strings.Join(missing, ", "), dir, err)
	}
	deadline := time.Now().Add(cgroupVerifyWindow)
	var after []string
	for time.Now().Before(deadline) {
		after, err = readSubtreeControllers(dir)
		if err == nil && len(cgroupv2.MissingControllers(after, required)) == 0 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("verify cgroup.subtree_control in %s: %w", dir, err)
	}
	return fmt.Errorf("cgroup controllers %s were not enabled in %s (enabled: %s)",
		strings.Join(cgroupv2.MissingControllers(after, required), ", "), dir, strings.Join(after, " "))
}

func waitCgroupLacksPID(procsPath string, pid int) error {
	target := strconv.Itoa(pid)
	deadline := time.Now().Add(cgroupMigrationWindow)
	var last []string
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(procsPath)
		if err != nil {
			return err
		}
		last = strings.Fields(string(data))
		found := false
		for _, field := range last {
			if field == target {
				found = true
				break
			}
		}
		if !found {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("PID %d is still listed in %s (%v)", pid, procsPath, last)
}

// moveSelfToManager moves only the Cardinal process into a dedicated child of
// the delegated cgroup. This makes the delegated base empty so controllers can
// be enabled there without touching unrelated processes. Children spawned later
// inherit the manager cgroup; the container init PID is moved to its own leaf.
func moveSelfToManager(base string) error {
	manager, err := cgroupv2.SafeChild(base, cgroupManagerName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(manager, 0755); err != nil {
		return fmt.Errorf("create manager cgroup %s: %w", manager, err)
	}
	pid := os.Getpid()
	if err := cgroupMoveProcessTo(pid, manager); err != nil {
		return fmt.Errorf("move cardinal process to manager cgroup %s: %w", manager, err)
	}
	if err := waitCgroupLacksPID(filepath.Join(base, "cgroup.procs"), pid); err != nil {
		return fmt.Errorf("verify cardinal left delegated base: %w", err)
	}
	if err := verifyCgroupContainsPID(manager, pid); err != nil {
		return fmt.Errorf("verify cardinal joined manager cgroup: %w", err)
	}
	return nil
}

// prepareDelegatedBase enables the required controllers in the delegated base
// cgroup. It only changes the group when the current process is its sole
// member (moving itself to a manager child first) or when the group is empty.
func prepareDelegatedBase(base string, available, required []string) error {
	if err := ensureControllersAvailable(base, available, required); err != nil {
		return err
	}
	procs, err := readCgroupProcs(base)
	if err != nil {
		return fmt.Errorf("read cgroup.procs in %s: %w", base, err)
	}
	enabled, err := readSubtreeControllers(base)
	if err != nil {
		return fmt.Errorf("read cgroup.subtree_control in %s: %w", base, err)
	}
	action, err := cgroupv2.PlanControllerEnable(procs, os.Getpid(), enabled, required)
	if err != nil {
		return fmt.Errorf("delegated cgroup %s: %w", base, err)
	}
	if action.MoveSelf {
		if err := moveSelfToManager(base); err != nil {
			return err
		}
		remaining, readErr := readCgroupProcs(base)
		if readErr != nil {
			return fmt.Errorf("read cgroup.procs in %s: %w", base, readErr)
		}
		if len(remaining) > 0 {
			return fmt.Errorf("delegated cgroup %s still contains processes %v after moving Cardinal; refusing to enable controllers", base, remaining)
		}
	}
	if err := ensureControllersEnabled(base, available, required); err != nil {
		return err
	}
	return nil
}

// prepareRootlessCgroup discovers and prepares the delegated cgroup subtree
// once per Cardinal process. It returns the empty intermediate directory where
// per-container leaf cgroups are created.
func prepareRootlessCgroup(memoryLimit int64, cpuCount float64) (string, error) {
	required := cgroupv2.RequiredControllers(memoryLimit, cpuCount)
	rootlessCgroupMu.Lock()
	defer rootlessCgroupMu.Unlock()

	if rootlessCgroupBase == "" {
		base, available, err := loadDelegatedBase()
		if err != nil {
			return "", err
		}
		if err := ensureControllersAvailable(base, available, required); err != nil {
			return "", err
		}
		parent, err := cgroupv2.SafeChild(base, cgroupContainerParentName)
		if err != nil {
			return "", err
		}
		rootlessCgroupBase = base
		rootlessCgroupParent = parent
	}
	base := rootlessCgroupBase
	available, err := readAvailableControllers(base)
	if err != nil {
		return "", fmt.Errorf("read cgroup.controllers in %s: %w", base, err)
	}
	if err := prepareDelegatedBase(base, available, required); err != nil {
		return "", err
	}
	parent := rootlessCgroupParent
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", fmt.Errorf("create rootless cgroup parent %s: %w", parent, err)
	}
	procs, err := readCgroupProcs(parent)
	if err != nil {
		return "", fmt.Errorf("read cgroup.procs in %s: %w", parent, err)
	}
	if len(procs) > 0 {
		return "", fmt.Errorf("rootless cgroup parent %s contains unexpected processes %v", parent, procs)
	}
	parentAvailable, err := readAvailableControllers(parent)
	if err != nil {
		return "", fmt.Errorf("read cgroup.controllers in %s: %w", parent, err)
	}
	if err := ensureControllersEnabled(parent, parentAvailable, required); err != nil {
		return "", err
	}
	return parent, nil
}

// configureContainerCgroupLeaf writes and verifies the requested limits and
// attaches pid. It is shared by rootful and rootless cgroup setup.
func configureContainerCgroupLeaf(cPath string, pid int, memoryLimit int64, cpuCount float64) error {
	if memoryLimit > 0 {
		value := strconv.FormatInt(memoryLimit, 10)
		if err := writeAndVerifyCgroup(filepath.Join(cPath, "memory.max"), value); err != nil {
			return fmt.Errorf("set memory.max: %w", err)
		}
	}
	if cpuCount > 0 {
		quota := int64(cpuCount * float64(cpuPeriod))
		if quota < 1 {
			quota = 1
		}
		value := fmt.Sprintf("%d %d", quota, cpuPeriod)
		if err := writeAndVerifyCgroup(filepath.Join(cPath, "cpu.max"), value); err != nil {
			return fmt.Errorf("set cpu.max: %w", err)
		}
	}
	if err := writeAndVerifyCgroup(filepath.Join(cPath, "pids.max"), strconv.Itoa(defaultPIDsLimit)); err != nil {
		return fmt.Errorf("set pids.max: %w", err)
	}
	pidStr := strconv.Itoa(pid)
	if err := os.WriteFile(filepath.Join(cPath, "cgroup.procs"), []byte(pidStr), 0644); err != nil {
		return fmt.Errorf("set cgroup.procs: %w", err)
	}
	if err := verifyCgroupContainsPID(cPath, pid); err != nil {
		return err
	}
	return nil
}

// setupRootlessContainerCgroup creates the per-container leaf under a
// prepared delegated parent and applies limits fail-closed.
func setupRootlessContainerCgroup(parent, id string, pid int, memoryLimit int64, cpuCount float64) (string, error) {
	if pid <= 0 {
		return "", fmt.Errorf("invalid container PID %d", pid)
	}
	cPath, err := cgroupv2.SafeChild(parent, id)
	if err != nil {
		return "", fmt.Errorf("container cgroup id: %w", err)
	}
	if info, statErr := os.Lstat(cPath); statErr == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("container cgroup path %s exists and is not a directory", cPath)
		}
		procs, procsErr := readCgroupProcs(cPath)
		if procsErr != nil {
			return "", fmt.Errorf("inspect existing container cgroup %s: %w", cPath, procsErr)
		}
		if len(procs) > 0 {
			return "", fmt.Errorf("container cgroup %s already contains processes %v", cPath, procs)
		}
	} else if os.IsNotExist(statErr) {
		if err := os.Mkdir(cPath, 0755); err != nil {
			return "", fmt.Errorf("rootless cgroup dir: %w", err)
		}
	} else {
		return "", fmt.Errorf("inspect container cgroup path %s: %w", cPath, statErr)
	}
	if err := configureContainerCgroupLeaf(cPath, pid, memoryLimit, cpuCount); err != nil {
		_ = os.RemoveAll(cPath)
		return "", err
	}
	return cPath, nil
}

// ProbeRootlessCgroupDelegation reports delegated cgroup readiness without
// modifying cgroups. It distinguishes a missing cgroup v2 hierarchy, a
// non-delegated cgroup, unavailable controllers and a cgroup that cannot be
// made empty safely.
func ProbeRootlessCgroupDelegation() (RootlessCgroupStatus, string) {
	if !IsRootless() {
		return RootlessCgroupNotRootless, "running as root; rootful cgroup path is used"
	}
	base, available, err := loadDelegatedBase()
	if err != nil {
		var de *cgroupDelegationError
		if errors.As(err, &de) {
			return de.status, de.msg
		}
		return RootlessCgroupUnsupported, err.Error()
	}
	if missing := cgroupv2.MissingControllers(available, []string{"pids"}); len(missing) > 0 {
		return RootlessCgroupNoControllers, fmt.Sprintf("delegated cgroup %s does not expose required controller(s) %s (available: %s)",
			base, strings.Join(missing, ", "), strings.Join(available, " "))
	}
	procs, err := readCgroupProcs(base)
	if err != nil {
		return RootlessCgroupNotDelegated, delegationHint(base) + fmt.Sprintf(" (cannot read cgroup.procs: %v)", err)
	}
	enabled, err := readSubtreeControllers(base)
	if err != nil {
		return RootlessCgroupNotDelegated, delegationHint(base) + fmt.Sprintf(" (cannot read cgroup.subtree_control: %v)", err)
	}
	action, err := cgroupv2.PlanControllerEnable(procs, os.Getpid(), enabled, []string{"pids"})
	if err != nil {
		return RootlessCgroupBlocked, fmt.Sprintf("%v", err)
	}
	detail := fmt.Sprintf("delegated cgroup %s; controllers available: %s", base, strings.Join(available, " "))
	if len(action.Missing) > 0 {
		detail += fmt.Sprintf("; missing controllers %s will be enabled when a container starts", strings.Join(action.Missing, ", "))
	}
	if action.MoveSelf {
		detail += "; the Cardinal process will move to a dedicated manager cgroup to keep the delegated base empty"
	}
	if missing := cgroupv2.MissingControllers(available, []string{"pids", "memory", "cpu"}); len(missing) > 0 {
		detail += fmt.Sprintf("; no %s controller (limits that require it fail closed)", strings.Join(missing, "/"))
	}
	return RootlessCgroupAvailable, detail
}

// resetRootlessCgroupStateForTest clears cached discovery between tests.
func resetRootlessCgroupStateForTest() {
	rootlessCgroupMu.Lock()
	defer rootlessCgroupMu.Unlock()
	rootlessCgroupBase = ""
	rootlessCgroupParent = ""
}
