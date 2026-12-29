//go:build linux

package container

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"cardinal/internal/userns"
)

// TestUserNamespaceMappingHelperProcess is not a normal test: it is the child
// process executed inside `unshare --user` by the integration tests below. It
// uses the real init handshake and verifies its identity and maps from inside
// the namespace before signaling completion.
func TestUserNamespaceMappingHelperProcess(t *testing.T) {
	if os.Getenv("CARDINAL_USERNS_TEST_HELPER") != "1" {
		t.Skip("helper process for TestUserNamespaceMappingFlow")
	}
	if err := waitForUserNamespaceSetup(); err != nil {
		t.Fatalf("in-namespace verification failed: %v", err)
	}
	marker := os.Getenv("CARDINAL_USERNS_TEST_MARKER")
	if marker != "" {
		if err := os.WriteFile(marker, []byte("done\n"), 0600); err != nil {
			t.Fatalf("write marker: %v", err)
		}
	}
	os.Exit(0)
}

func requireRootlessIntegrationEnvironment(t *testing.T) userns.Plan {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("rootless integration test must run as a normal user, not root")
	}
	status, detail := ProbeRootlessMapping()
	switch status {
	case RootlessMappingVerified:
	case RootlessMappingUnsupported, RootlessMappingPolicyDisabled:
		t.Skipf("environment cannot create user namespaces (%s): %s", status, detail)
	case RootlessMappingHelperMissing, RootlessMappingSubordinateMiss:
		t.Skipf("rootless prerequisites unavailable (%s): %s", status, detail)
	default:
		t.Fatalf("rootless mapping probe failed (%s): %s", status, detail)
	}
	plan, err := loadRootlessMappingPlan()
	if err != nil {
		t.Fatalf("load rootless mapping plan: %v", err)
	}
	return plan
}

type usernsTestChild struct {
	cmd       *exec.Cmd
	readyR    *os.File
	goW       *os.File
	marker    string
	closed    bool
	closeOnce sync.Once
}

func startUsernsTestChild(t *testing.T, extraEnv ...string) *usernsTestChild {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	unsharePath, err := exec.LookPath("unshare")
	if err != nil {
		t.Fatalf("unshare not found: %v", err)
	}
	readyR, readyW, err := os.Pipe()
	if err != nil {
		t.Fatalf("ready pipe: %v", err)
	}
	goR, goW, err := os.Pipe()
	if err != nil {
		_ = readyR.Close()
		_ = readyW.Close()
		t.Fatalf("release pipe: %v", err)
	}
	marker := filepath.Join(t.TempDir(), "started")
	cmd := exec.Command(unsharePath, "--user", "--fork", "--kill-child", exe, "-test.run=^TestUserNamespaceMappingHelperProcess$")
	cmd.ExtraFiles = []*os.File{readyW, goR}
	env := append(os.Environ(),
		"CARDINAL_USERNS_TEST_HELPER=1",
		"CARDINAL_USERNS_TEST_MARKER="+marker,
		usernsReadyEnv+"=3",
		usernsGoEnv+"=4",
		usernsHostUIDEnv+"="+strconv.Itoa(os.Geteuid()),
		usernsHostGIDEnv+"="+strconv.Itoa(os.Getegid()),
	)
	cmd.Env = append(env, extraEnv...)
	if err := cmd.Start(); err != nil {
		_ = readyR.Close()
		_ = readyW.Close()
		_ = goR.Close()
		_ = goW.Close()
		t.Fatalf("start helper in user namespace: %v", err)
	}
	_ = readyW.Close()
	_ = goR.Close()
	child := &usernsTestChild{cmd: cmd, readyR: readyR, goW: goW, marker: marker}
	t.Cleanup(func() { child.cleanup() })
	return child
}

func (c *usernsTestChild) cleanup() {
	c.closeOnce.Do(func() {
		if !c.closed {
			_ = c.cmd.Process.Kill()
			_ = c.cmd.Wait()
			c.closed = true
		}
		_ = c.readyR.Close()
		_ = c.goW.Close()
	})
}

func TestUserNamespaceMappingFlow(t *testing.T) {
	plan := requireRootlessIntegrationEnvironment(t)
	child := startUsernsTestChild(t)

	if err := awaitUsernsReady(child.readyR); err != nil {
		t.Fatalf("await ready: %v", err)
	}
	pid := findChildPID(child.cmd.Process.Pid)
	if pid <= 0 {
		t.Fatalf("could not resolve child PID of unshare wrapper %d", child.cmd.Process.Pid)
	}
	if pid == child.cmd.Process.Pid {
		t.Fatalf("resolved the launcher PID %d instead of the namespaced child", pid)
	}
	// The child must not pass the gate before maps are applied.
	if _, err := os.Stat(child.marker); !os.IsNotExist(err) {
		t.Fatalf("child proceeded before mapping (marker exists: %v)", err)
	}
	if err := applyUserNamespaceMappings(pid, plan); err != nil {
		t.Fatalf("apply mappings: %v", err)
	}
	uidMap, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "uid_map"))
	if err != nil {
		t.Fatalf("read uid_map from host: %v", err)
	}
	parsed, err := userns.Parse(uidMap)
	if err != nil {
		t.Fatalf("parse uid_map: %v", err)
	}
	if err := userns.Verify(plan.UID, parsed); err != nil {
		t.Fatalf("host uid_map verification: %v", err)
	}
	if err := releaseUserns(child.goW, true); err != nil {
		t.Fatalf("release child: %v", err)
	}
	_ = child.goW.Close()
	waitDone := make(chan error, 1)
	go func() { waitDone <- child.cmd.Wait() }()
	select {
	case err := <-waitDone:
		child.closed = true
		if err != nil {
			t.Fatalf("namespaced child failed: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for namespaced child")
	}
	if _, err := os.Stat(child.marker); err != nil {
		t.Fatalf("child did not record completion after mapping: %v", err)
	}
	_ = child.readyR.Close()
}

func TestUserNamespaceMappingFailureAbortsChild(t *testing.T) {
	requireRootlessIntegrationEnvironment(t)
	child := startUsernsTestChild(t)
	if err := awaitUsernsReady(child.readyR); err != nil {
		t.Fatalf("await ready: %v", err)
	}
	pid := findChildPID(child.cmd.Process.Pid)
	if pid <= 0 {
		t.Fatalf("resolve child PID: got %d", pid)
	}
	badPlan := userns.Plan{
		UID: []userns.Mapping{{ContainerStart: 1, HostStart: 1, Length: 1}},
		GID: []userns.Mapping{{ContainerStart: 1, HostStart: 1, Length: 1}},
	}
	if err := applyUserNamespaceMappings(pid, badPlan); err == nil {
		t.Fatal("mapping with an unauthorized host range unexpectedly succeeded")
	}
	if err := releaseUserns(child.goW, false); err != nil {
		t.Fatalf("release abort: %v", err)
	}
	_ = child.goW.Close()
	waitDone := make(chan error, 1)
	go func() { waitDone <- child.cmd.Wait() }()
	select {
	case err := <-waitDone:
		child.closed = true
		if err == nil {
			t.Fatal("child exited successfully after aborted mapping")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("aborted child did not exit")
	}
	if _, err := os.Stat(child.marker); !os.IsNotExist(err) {
		t.Fatalf("aborted child proceeded anyway (marker: %v)", err)
	}
}

func TestProbeRootlessMappingNoLeak(t *testing.T) {
	requireRootlessIntegrationEnvironment(t)
	for i := 0; i < 3; i++ {
		status, detail := ProbeRootlessMapping()
		if status != RootlessMappingVerified {
			t.Fatalf("probe %d returned %s: %s", i, status, detail)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if findChildPID(os.Getpid()) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("probe left child processes behind")
}

// TestUserNamespaceCannotMapHostRoot checks the mapping model rejects host ID 0
// and that a plan built for a normal user never maps container 0 to host root.
func TestUserNamespaceCannotMapHostRoot(t *testing.T) {
	requireRootlessIntegrationEnvironment(t)
	plan, err := loadRootlessMappingPlan()
	if err != nil {
		t.Fatalf("load plan: %v", err)
	}
	for _, m := range append(append([]userns.Mapping(nil), plan.UID...), plan.GID...) {
		if m.HostStart == 0 {
			t.Fatalf("plan maps host root: %#v", m)
		}
	}
	if _, err := userns.BuildPlan(userns.Identity{UID: 0, GID: 1000}, []userns.Range{{Start: 100000, Length: 10}}, []userns.Range{{Start: 100000, Length: 10}}); err == nil {
		t.Fatal("BuildPlan accepted a mapping for host root")
	}
}
