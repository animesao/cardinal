//go:build linux

package container

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"cardinal/internal/cgroupv2"
)

type fakeCgroupEnv struct {
	base       string
	writeCalls int
	moveCalls  int
	oldRoot    string
	oldProc    string
	oldMove    func(int, string) error
	oldWrite   func(string, []string) error
}

func setupFakeCgroupEnv(t *testing.T, relPath string, baseFiles map[string]string) *fakeCgroupEnv {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpu memory pids io\n"), 0644); err != nil {
		t.Fatalf("write root cgroup.controllers: %v", err)
	}
	base := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(relPath, "/")))
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatalf("mkdir fake base: %v", err)
	}
	for name, content := range baseFiles {
		if err := os.WriteFile(filepath.Join(base, name), []byte(content), 0644); err != nil {
			t.Fatalf("write fake cgroup file %s: %v", name, err)
		}
	}
	procFile := filepath.Join(t.TempDir(), "proc_self_cgroup")
	if err := os.WriteFile(procFile, []byte("0::"+relPath+"\n"), 0644); err != nil {
		t.Fatalf("write fake proc cgroup: %v", err)
	}
	env := &fakeCgroupEnv{
		base:     base,
		oldRoot:  cgroupMountRoot,
		oldProc:  procSelfCgroupPath,
		oldMove:  cgroupMoveProcessTo,
		oldWrite: cgroupWriteSubtreeControl,
	}
	resetRootlessCgroupStateForTest()
	cgroupMountRoot = root
	procSelfCgroupPath = procFile
	cgroupMoveProcessTo = func(pid int, targetDir string) error {
		env.moveCalls++
		if err := os.MkdirAll(targetDir, 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(targetDir, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0644); err != nil {
			return err
		}
		// Emulate the kernel removing the process from its previous cgroup.
		return os.WriteFile(filepath.Join(env.base, "cgroup.procs"), []byte(""), 0644)
	}
	cgroupWriteSubtreeControl = func(path string, add []string) error {
		env.writeCalls++
		current, _ := os.ReadFile(path)
		controllers := cgroupv2.ParseList(current)
		seen := map[string]bool{}
		for _, ctrl := range controllers {
			seen[ctrl] = true
		}
		for _, ctrl := range add {
			if !seen[ctrl] {
				controllers = append(controllers, ctrl)
				seen[ctrl] = true
			}
		}
		return os.WriteFile(path, []byte(strings.Join(controllers, " ")+"\n"), 0644)
	}
	t.Cleanup(func() {
		env.restore()
	})
	return env
}

func (env *fakeCgroupEnv) restore() {
	cgroupMountRoot = env.oldRoot
	procSelfCgroupPath = env.oldProc
	cgroupMoveProcessTo = env.oldMove
	cgroupWriteSubtreeControl = env.oldWrite
	resetRootlessCgroupStateForTest()
}

func TestPrepareRootlessCgroupMovesSelfAndEnablesControllers(t *testing.T) {
	self := strconv.Itoa(os.Getpid())
	env := setupFakeCgroupEnv(t, "/delegated.scope", map[string]string{
		"cgroup.controllers":     "cpu memory pids io\n",
		"cgroup.subtree_control": "pids\n",
		"cgroup.procs":           self + "\n",
	})
	parent := filepath.Join(env.base, "cardinal")
	if err := os.MkdirAll(parent, 0755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parent, "cgroup.controllers"), []byte("cpu memory pids io\n"), 0644); err != nil {
		t.Fatalf("parent controllers: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parent, "cgroup.subtree_control"), []byte("pids\n"), 0644); err != nil {
		t.Fatalf("parent subtree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parent, "cgroup.procs"), []byte(""), 0644); err != nil {
		t.Fatalf("parent procs: %v", err)
	}

	gotParent, err := prepareRootlessCgroup(64<<20, 1.5)
	if err != nil {
		t.Fatalf("prepareRootlessCgroup: %v", err)
	}
	if gotParent != parent {
		t.Fatalf("parent = %q, want %q", gotParent, parent)
	}
	if env.moveCalls != 1 {
		t.Fatalf("move calls = %d, want 1", env.moveCalls)
	}
	managerProcs, err := os.ReadFile(filepath.Join(env.base, cgroupManagerName, "cgroup.procs"))
	if err != nil {
		t.Fatalf("read manager procs: %v", err)
	}
	if strings.TrimSpace(string(managerProcs)) != self {
		t.Fatalf("manager procs = %q, want %q", managerProcs, self)
	}
	baseProcs, err := os.ReadFile(filepath.Join(env.base, "cgroup.procs"))
	if err != nil || strings.TrimSpace(string(baseProcs)) != "" {
		t.Fatalf("base procs = %q, %v; want empty", baseProcs, err)
	}
	baseSubtree, err := os.ReadFile(filepath.Join(env.base, "cgroup.subtree_control"))
	if err != nil {
		t.Fatalf("read base subtree: %v", err)
	}
	baseEnabled := cgroupv2.ParseList(baseSubtree)
	if missing := cgroupv2.MissingControllers(baseEnabled, []string{"pids", "memory", "cpu"}); len(missing) > 0 {
		t.Fatalf("base subtree_control %q missing %v", baseSubtree, missing)
	}
	parentSubtree, err := os.ReadFile(filepath.Join(parent, "cgroup.subtree_control"))
	if err != nil {
		t.Fatalf("read parent subtree: %v", err)
	}
	parentEnabled := cgroupv2.ParseList(parentSubtree)
	if missing := cgroupv2.MissingControllers(parentEnabled, []string{"pids", "memory", "cpu"}); len(missing) > 0 {
		t.Fatalf("parent subtree_control %q missing %v", parentSubtree, missing)
	}

	// A second start with the same limits must reuse the prepared parent
	// without moving the process again.
	writeCalls := env.writeCalls
	if _, err := prepareRootlessCgroup(64<<20, 1.5); err != nil {
		t.Fatalf("second prepareRootlessCgroup: %v", err)
	}
	if env.moveCalls != 1 {
		t.Fatalf("second prepare moved self again: moves=%d", env.moveCalls)
	}
	if env.writeCalls != writeCalls {
		t.Fatalf("second prepare wrote subtree_control again: calls=%d want %d", env.writeCalls, writeCalls)
	}
}

func TestPrepareRootlessCgroupFailsClosedWithOtherProcesses(t *testing.T) {
	self := os.Getpid()
	other := self + 100000
	if other == self {
		t.Fatalf("test PID collision")
	}
	env := setupFakeCgroupEnv(t, "/shared.scope", map[string]string{
		"cgroup.controllers":     "cpu memory pids io\n",
		"cgroup.subtree_control": "",
		"cgroup.procs":           strconv.Itoa(other) + "\n",
	})
	if _, err := prepareRootlessCgroup(0, 0); err == nil || !strings.Contains(err.Error(), "other processes") {
		t.Fatalf("expected other-process error, got %v", err)
	}
	if env.moveCalls != 0 || env.writeCalls != 0 {
		t.Fatalf("must not move or write on blocked cgroup: moves=%d writes=%d", env.moveCalls, env.writeCalls)
	}
	if _, err := os.Stat(filepath.Join(env.base, cgroupManagerName)); !os.IsNotExist(err) {
		t.Fatalf("manager cgroup was created on failure: %v", err)
	}
	subtree, err := os.ReadFile(filepath.Join(env.base, "cgroup.subtree_control"))
	if err != nil || strings.TrimSpace(string(subtree)) != "" {
		t.Fatalf("subtree_control changed on failure: %q, %v", subtree, err)
	}
}

func TestPrepareRootlessCgroupRejectsMissingController(t *testing.T) {
	self := strconv.Itoa(os.Getpid())
	env := setupFakeCgroupEnv(t, "/delegated.scope", map[string]string{
		"cgroup.controllers":     "cpu pids io\n",
		"cgroup.subtree_control": "",
		"cgroup.procs":           self + "\n",
	})
	if _, err := prepareRootlessCgroup(64<<20, 0); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Fatalf("expected missing memory controller error, got %v", err)
	}
	if env.moveCalls != 0 || env.writeCalls != 0 {
		t.Fatalf("must not mutate when controller is unavailable")
	}
}

func TestProbeRootlessCgroupDelegationStatuses(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("rootless probe test requires a non-root user")
	}
	self := strconv.Itoa(os.Getpid())
	_ = setupFakeCgroupEnv(t, "/delegated.scope", map[string]string{
		"cgroup.controllers":     "cpu memory pids io\n",
		"cgroup.subtree_control": "pids\n",
		"cgroup.procs":           self + "\n",
	})
	status, detail := ProbeRootlessCgroupDelegation()
	if status != RootlessCgroupAvailable {
		t.Fatalf("status = %s (%s), want available", status, detail)
	}

	// Reset to a cgroup with other processes and missing controllers: blocked.
	resetRootlessCgroupStateForTest()
	_ = setupFakeCgroupEnv(t, "/shared.scope", map[string]string{
		"cgroup.controllers":     "cpu memory pids io\n",
		"cgroup.subtree_control": "",
		"cgroup.procs":           strconv.Itoa(os.Getpid()+100000) + "\n",
	})
	status, detail = ProbeRootlessCgroupDelegation()
	if status != RootlessCgroupBlocked {
		t.Fatalf("status = %s (%s), want blocked", status, detail)
	}

	// Shared cgroup with controllers already enabled is still blocked.
	resetRootlessCgroupStateForTest()
	_ = setupFakeCgroupEnv(t, "/shared-enabled.scope", map[string]string{
		"cgroup.controllers":     "cpu memory pids io\n",
		"cgroup.subtree_control": "pids\n",
		"cgroup.procs":           strconv.Itoa(os.Getpid()+100000) + "\n",
	})
	status, detail = ProbeRootlessCgroupDelegation()
	if status != RootlessCgroupBlocked {
		t.Fatalf("status = %s (%s), want blocked for shared enabled cgroup", status, detail)
	}

	// Missing pids controller.
	resetRootlessCgroupStateForTest()
	_ = setupFakeCgroupEnv(t, "/no-pids.scope", map[string]string{
		"cgroup.controllers":     "cpu memory io\n",
		"cgroup.subtree_control": "",
		"cgroup.procs":           self + "\n",
	})
	status, detail = ProbeRootlessCgroupDelegation()
	if status != RootlessCgroupNoControllers {
		t.Fatalf("status = %s (%s), want no-controllers", status, detail)
	}

	// Unsupported: no cgroup v2 entry in /proc/self/cgroup.
	resetRootlessCgroupStateForTest()
	oldProc := procSelfCgroupPath
	procFile := filepath.Join(t.TempDir(), "proc_self_cgroup")
	if err := os.WriteFile(procFile, []byte("12:memory:/legacy\n"), 0644); err != nil {
		t.Fatalf("write proc file: %v", err)
	}
	procSelfCgroupPath = procFile
	status, detail = ProbeRootlessCgroupDelegation()
	procSelfCgroupPath = oldProc
	if status != RootlessCgroupUnsupported {
		t.Fatalf("status = %s (%s), want unsupported", status, detail)
	}

	// Not delegated: non-writable base directory.
	resetRootlessCgroupStateForTest()
	env := setupFakeCgroupEnv(t, "/locked.scope", map[string]string{
		"cgroup.controllers":     "cpu memory pids io\n",
		"cgroup.subtree_control": "",
		"cgroup.procs":           self + "\n",
	})
	if err := os.Chmod(env.base, 0555); err != nil {
		t.Fatalf("chmod base: %v", err)
	}
	status, detail = ProbeRootlessCgroupDelegation()
	_ = os.Chmod(env.base, 0755)
	if status != RootlessCgroupNotDelegated {
		t.Fatalf("status = %s (%s), want not-delegated", status, detail)
	}
}

// TestRootlessCgroupDelegatedIntegration exercises the real cgroupfs only when
// the test process already runs in a delegated cgroup. It skips with an
// explicit reason otherwise; a skip is not reported as a kernel pass.
func TestRootlessCgroupDelegatedIntegration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("rootless cgroup integration test must run as a normal user")
	}
	status, detail := ProbeRootlessCgroupDelegation()
	if status != RootlessCgroupAvailable {
		t.Skipf("delegated cgroup unavailable (%s): %s", status, detail)
	}
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal("sleep not found; cannot create a container test process")
	}
	id := "r4test" + strconv.Itoa(os.Getpid())
	parent, err := prepareRootlessCgroup(64<<20, 1.0)
	if err != nil {
		t.Fatalf("prepare delegated cgroup: %v", err)
	}
	sleep := exec.Command(sleepPath, "30")
	if err := sleep.Start(); err != nil {
		t.Fatalf("start sleep: %v", err)
	}
	defer func() {
		_ = sleep.Process.Kill()
		_ = sleep.Wait()
	}()
	cPath, err := setupRootlessContainerCgroup(parent, id, sleep.Process.Pid, 64<<20, 1.0)
	if err != nil {
		t.Fatalf("setup container cgroup: %v", err)
	}
	t.Cleanup(func() {
		cleanupContainerCgroup(id, cPath)
		if _, err := os.Stat(cPath); !os.IsNotExist(err) {
			t.Errorf("cgroup %s was not removed: %v", cPath, err)
		}
	})
	for name, want := range map[string]string{
		"memory.max": strconv.FormatInt(64<<20, 10),
		"cpu.max":    "100000 100000",
		"pids.max":   strconv.Itoa(defaultPIDsLimit),
	} {
		data, err := os.ReadFile(filepath.Join(cPath, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.TrimSpace(string(data)) != want {
			t.Fatalf("%s = %q, want %q", name, data, want)
		}
	}
	if err := verifyCgroupContainsPID(cPath, sleep.Process.Pid); err != nil {
		t.Fatalf("container PID is not attached: %v", err)
	}
}

func TestSetupRootlessContainerCgroupAppliesLimits(t *testing.T) {
	parent := t.TempDir()
	pid := os.Getpid()
	cPath, err := setupRootlessContainerCgroup(parent, "container123", pid, 128<<20, 2.0)
	if err != nil {
		t.Fatalf("setupRootlessContainerCgroup: %v", err)
	}
	want := filepath.Join(parent, "container123")
	if cPath != want {
		t.Fatalf("path = %q, want %q", cPath, want)
	}
	check := func(name, wantValue string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(cPath, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.TrimSpace(string(data)) != wantValue {
			t.Fatalf("%s = %q, want %q", name, data, wantValue)
		}
	}
	check("memory.max", strconv.FormatInt(128<<20, 10))
	check("cpu.max", "200000 100000")
	check("pids.max", strconv.Itoa(defaultPIDsLimit))
	check("cgroup.procs", strconv.Itoa(pid))

	// No-limits start only writes the default PID limit and PID attachment.
	noLimitPath, err := setupRootlessContainerCgroup(parent, "nolimit", pid, 0, 0)
	if err != nil {
		t.Fatalf("setupRootlessContainerCgroup no limits: %v", err)
	}
	pidsData, err := os.ReadFile(filepath.Join(noLimitPath, "pids.max"))
	if err != nil || strings.TrimSpace(string(pidsData)) != strconv.Itoa(defaultPIDsLimit) {
		t.Fatalf("no-limits pids.max = %q, %v", pidsData, err)
	}
	for _, name := range []string{"memory.max", "cpu.max"} {
		if _, err := os.Stat(filepath.Join(noLimitPath, name)); !os.IsNotExist(err) {
			t.Fatalf("no-limits leaf unexpectedly wrote %s: %v", name, err)
		}
	}

	// Invalid container IDs must not escape the delegated parent.
	if _, err := setupRootlessContainerCgroup(parent, "../escape", pid, 0, 0); err == nil {
		t.Fatal("expected invalid container cgroup id error")
	}

	// An existing leaf with processes is rejected without removing it.
	occupied := filepath.Join(parent, "occupied")
	if err := os.MkdirAll(occupied, 0755); err != nil {
		t.Fatalf("mkdir occupied: %v", err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "cgroup.procs"), []byte("12345\n"), 0644); err != nil {
		t.Fatalf("write occupied procs: %v", err)
	}
	if _, err := setupRootlessContainerCgroup(parent, "occupied", pid, 0, 0); err == nil {
		t.Fatal("expected occupied cgroup rejection")
	}
	if _, err := os.Stat(occupied); err != nil {
		t.Fatalf("occupied cgroup was removed: %v", err)
	}
}

func TestCleanupRootlessContainerCgroupRemovesOnlyLeaf(t *testing.T) {
	parent := t.TempDir()
	leaf := filepath.Join(parent, "leaf123")
	if err := os.MkdirAll(leaf, 0755); err != nil {
		t.Fatalf("mkdir leaf: %v", err)
	}
	for _, name := range []string{"cgroup.procs", "memory.max", "pids.max"} {
		if err := os.WriteFile(filepath.Join(leaf, name), []byte(""), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	cleanupContainerCgroup("leaf123", leaf)
	if _, err := os.Stat(leaf); !os.IsNotExist(err) {
		t.Fatalf("leaf cgroup was not removed: %v", err)
	}
	if _, err := os.Stat(parent); err != nil {
		t.Fatalf("parent cgroup was removed: %v", err)
	}
}
