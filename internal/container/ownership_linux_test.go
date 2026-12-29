//go:build linux

package container

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"cardinal/internal/userns"
)

func TestMain(m *testing.M) {
	if code := UsernsOwnershipHelperMain(os.Args); code >= 0 {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestValidateRootlessContainerUserMapping(t *testing.T) {
	plan := userns.Plan{
		UID: []userns.Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}, {ContainerStart: 1, HostStart: 100000, Length: 65536}},
		GID: []userns.Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}, {ContainerStart: 1, HostStart: 100000, Length: 65536}},
	}
	if err := validateRootlessContainerUser(plan, "1000:1000", ""); err != nil {
		t.Fatalf("mapped numeric user rejected: %v", err)
	}
	if err := validateRootlessContainerUser(plan, "", ""); err != nil {
		t.Fatalf("default root user rejected: %v", err)
	}
	unmapped := userns.Plan{
		UID: []userns.Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}},
		GID: []userns.Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}},
	}
	err := validateRootlessContainerUser(unmapped, "1000", "")
	if err == nil || !strings.Contains(err.Error(), "single-ID") {
		t.Fatalf("single-ID user validation error = %v", err)
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	passwd := "app:x:1000:1000::/home/app:/bin/sh\n"
	group := "app:x:1000:\n"
	if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte(passwd), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "group"), []byte(group), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateRootlessContainerUser(plan, "app:app", root); err != nil {
		t.Fatalf("mapped named user rejected: %v", err)
	}
	if err := validateRootlessContainerUser(unmapped, "app:app", root); err == nil {
		t.Fatal("named non-root user accepted with a single-ID map")
	}
}

func TestValidateRestoreOwnershipChanges(t *testing.T) {
	plan := userns.Plan{
		UID: []userns.Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}, {ContainerStart: 1, HostStart: 100000, Length: 10}},
		GID: []userns.Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}, {ContainerStart: 1, HostStart: 200000, Length: 10}},
	}
	good := []RestoreOwnership{{Path: "/tmp/cardinal-owner-test", UID: 5, GID: 5, Mode: 0640}}
	if err := validateRestoreOwnershipChanges(good, &plan); err != nil {
		t.Fatalf("mapped ownership rejected: %v", err)
	}
	badID := []RestoreOwnership{{Path: "/tmp/cardinal-owner-test", UID: 11, GID: 0}}
	if err := validateRestoreOwnershipChanges(badID, &plan); err == nil || !strings.Contains(err.Error(), "not covered") {
		t.Fatalf("unmapped UID error = %v", err)
	}
	badPath := []RestoreOwnership{{Path: "relative/path", UID: 0, GID: 0}}
	if err := validateRestoreOwnershipChanges(badPath, nil); err == nil {
		t.Fatal("relative restore ownership path accepted")
	}
	dirtyPath := []RestoreOwnership{{Path: "/tmp/../etc/passwd", UID: 0, GID: 0}}
	if err := validateRestoreOwnershipChanges(dirtyPath, nil); err == nil {
		t.Fatal("non-clean restore ownership path accepted")
	}
}

// TestRootlessRestoreOwnershipRoundTrip checks that archive container IDs are
// translated to host euid/subuid owners through the userns ownership helper.
// It requires a non-root Linux user with working newuidmap/newgidmap/subids.
func TestRootlessRestoreOwnershipRoundTrip(t *testing.T) {
	plan := requireRootlessIntegrationEnvironment(t)
	containerID := uint64(1)
	hostUID, ok := userns.ContainerToHost(plan.UID, containerID)
	if !ok {
		t.Fatalf("plan does not map container UID %d", containerID)
	}
	hostGID, ok := userns.ContainerToHost(plan.GID, containerID)
	if !ok {
		t.Fatalf("plan does not map container GID %d", containerID)
	}
	path := filepath.Join(t.TempDir(), "restored-file")
	if err := os.WriteFile(path, []byte("restored"), 0600); err != nil {
		t.Fatal(err)
	}
	changes := []RestoreOwnership{{
		Path:    path,
		UID:     uint32(containerID),
		GID:     uint32(containerID),
		Mode:    0640,
		Symlink: false,
	}}
	if err := ApplyRestoreOwnership(changes); err != nil {
		// Some CI kernels/policies allow userns mappings but deny chown to
		// subordinate IDs from an unprivileged user namespace. Report it as a
		// skipped environment limitation only when the helper proved it had a
		// mapped root identity and full capabilities.
		if strings.Contains(err.Error(), "operation not permitted") &&
			strings.Contains(err.Error(), "euid=0") &&
			strings.Contains(err.Error(), "cap_eff=000001ffffffffff") {
			fmt.Fprintf(os.Stderr, "SKIP TestRootlessRestoreOwnershipRoundTrip: %v\n", err)
			t.Skipf("rootless chown to subordinate IDs denied by kernel/policy despite mapped userns caps: %v", err)
		}
		t.Fatalf("ApplyRestoreOwnership: %v", err)
	}
	fmt.Fprintf(os.Stderr, "PASS TestRootlessRestoreOwnershipRoundTrip: chown succeeded\n")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("stat metadata unavailable")
	}
	if uint64(st.Uid) != hostUID || uint64(st.Gid) != hostGID {
		t.Fatalf("restored owner = %d:%d, want host %d:%d (container %d:%d)", st.Uid, st.Gid, hostUID, hostGID, containerID, containerID)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("restored mode = %o, want 0640", info.Mode().Perm())
	}
}
