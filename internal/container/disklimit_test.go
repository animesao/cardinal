//go:build linux

package container

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoopDevicesAvailableIn(t *testing.T) {
	devDir := t.TempDir()
	if loopDevicesAvailableIn(devDir) {
		t.Fatalf("empty dev dir reported loop devices")
	}
	if err := os.WriteFile(filepath.Join(devDir, "loop3"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !loopDevicesAvailableIn(devDir) {
		t.Fatalf("pre-created loop3 was not detected")
	}
	if err := os.WriteFile(filepath.Join(devDir, "loop-control"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !loopDevicesAvailableIn(devDir) {
		t.Fatalf("loop-control was not detected")
	}
}

func TestDiskLimitFailuresAreFatal(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	// No filesystem tools are available in this PATH, so installing the
	// requested quota must fail rather than silently continuing unconstrained.
	t.Setenv("PATH", t.TempDir())
	c := &Container{ID: "test", DiskLimit: 1024}
	if err := c.setupDiskLimit(); err == nil {
		t.Fatal("requested disk limit silently degraded to no limit")
	}
	if err := (&Container{ID: "unlimited"}).setupDiskLimit(); err != nil {
		t.Fatalf("container without a disk limit should not invoke disk setup: %v", err)
	}
}
