package initmount

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRootlessFilesystemMounts(t *testing.T) {
	mounts := RootlessFilesystemMounts()
	if len(mounts) != 3 {
		t.Fatalf("mount count = %d, want 3: %#v", len(mounts), mounts)
	}
	byTarget := map[string]Mount{}
	for _, m := range mounts {
		byTarget[m.Target] = m
		if m.Fstype == "devtmpfs" || m.Target == "/dev" {
			t.Fatalf("rootless plan must not mount devtmpfs: %#v", m)
		}
		if !m.Required {
			t.Fatalf("rootless mount %s must be required", m.Target)
		}
	}
	if byTarget["/proc"].Fstype != "proc" {
		t.Fatalf("proc mount = %#v", byTarget["/proc"])
	}
	if byTarget["/sys"].Fstype != "sysfs" {
		t.Fatalf("sysfs mount = %#v", byTarget["/sys"])
	}
	devpts := byTarget["/dev/pts"]
	if devpts.Fstype != "devpts" {
		t.Fatalf("devpts mount = %#v", devpts)
	}
	for _, option := range []string{"newinstance", "ptmxmode=0666", "mode=0620"} {
		if !strings.Contains(devpts.Options, option) {
			t.Fatalf("devpts options %q missing %q", devpts.Options, option)
		}
	}
}

func TestRootlessDevMountOptionsAndFlags(t *testing.T) {
	options := RootlessDevOptions()
	if !strings.Contains(options, "mode=0755") || !strings.Contains(options, "size=1M") {
		t.Fatalf("rootless /dev options = %q", options)
	}
	flags := RootlessDevFlags()
	if flags&NoSuid == 0 || flags&NoExec == 0 {
		t.Fatalf("rootless /dev flags = %v, want nosuid and noexec", flags)
	}
	if flags&NoDev != 0 {
		t.Fatalf("rootless /dev tmpfs must not set nodev for bind-mounted devices: %v", flags)
	}
}

func TestRootlessDeviceBinds(t *testing.T) {
	binds := RootlessDeviceBinds("/dev", "/merged/dev")
	want := []string{"null", "zero", "full", "random", "urandom", "tty"}
	if len(binds) != len(want) {
		t.Fatalf("bind count = %d, want %d", len(binds), len(want))
	}
	for i, name := range want {
		if binds[i].Name != name {
			t.Fatalf("bind[%d].Name = %q, want %q", i, binds[i].Name, name)
		}
		if binds[i].Source != filepath.Join("/dev", name) {
			t.Fatalf("bind[%d].Source = %q", i, binds[i].Source)
		}
		if binds[i].Target != filepath.Join("/merged/dev", name) {
			t.Fatalf("bind[%d].Target = %q", i, binds[i].Target)
		}
	}
}

func TestRootlessDevSymlinks(t *testing.T) {
	links := RootlessDevSymlinks("/dev")
	want := map[string]string{
		"pts/ptmx":        "ptmx",
		"/proc/self/fd":   "fd",
		"/proc/self/fd/0": "stdin",
		"/proc/self/fd/1": "stdout",
		"/proc/self/fd/2": "stderr",
	}
	if len(links) != len(want) {
		t.Fatalf("symlink count = %d, want %d", len(links), len(want))
	}
	for _, link := range links {
		name := want[link.Target]
		if name == "" {
			t.Fatalf("unexpected symlink %s -> %s", link.Path, link.Target)
		}
		if link.Path != filepath.Join("/dev", name) {
			t.Fatalf("symlink path = %q, want /dev/%s", link.Path, name)
		}
		delete(want, link.Target)
	}
	if len(want) != 0 {
		t.Fatalf("missing symlinks: %v", want)
	}
}
