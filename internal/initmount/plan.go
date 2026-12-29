// Package initmount contains platform-neutral mount and device plans used by
// container init. Kernel syscalls stay in internal/container.
package initmount

import "path/filepath"

// Flag describes mount hardening flags without referencing platform syscalls.
type Flag uint8

const (
	NoSuid Flag = 1 << iota
	NoExec
	NoDev
)

// Mount describes one filesystem mount inside container init.
type Mount struct {
	Source   string
	Target   string
	Fstype   string
	Options  string
	Flags    Flag
	Required bool
}

// DeviceBind maps a host pseudo-device to a container /dev target.
type DeviceBind struct {
	Name   string
	Source string
	Target string
}

// Symlink describes a standard link created in the minimal rootless /dev.
type Symlink struct {
	Path   string
	Target string
}

// RootlessDevOptions returns the tmpfs options for the minimal rootless /dev.
func RootlessDevOptions() string {
	return "mode=0755,size=1M"
}

// RootlessDevFlags returns hardening flags for the minimal rootless /dev.
// Device bind mounts are separate mounts, so NoDev is deliberately not set.
func RootlessDevFlags() Flag {
	return NoSuid | NoExec
}

// RootlessFilesystemMounts returns the rootless init mounts inside the
// container. devtmpfs is intentionally absent: it cannot be mounted in a
// non-initial user namespace. sysfs and devpts are required and fail closed.
func RootlessFilesystemMounts() []Mount {
	return []Mount{
		{Source: "proc", Target: "/proc", Fstype: "proc", Required: true},
		{Source: "sysfs", Target: "/sys", Fstype: "sysfs", Required: true},
		{
			Source:   "devpts",
			Target:   "/dev/pts",
			Fstype:   "devpts",
			Options:  "newinstance,ptmxmode=0666,mode=0620",
			Required: true,
		},
	}
}

// RootlessDeviceBinds lists the host pseudo-devices bind-mounted into the
// minimal rootless /dev. Device nodes cannot be created inside an
// unprivileged user namespace, so the existing host nodes are used.
func RootlessDeviceBinds(hostDevDir, targetDevDir string) []DeviceBind {
	names := []string{"null", "zero", "full", "random", "urandom", "tty"}
	binds := make([]DeviceBind, 0, len(names))
	for _, name := range names {
		binds = append(binds, DeviceBind{
			Name:   name,
			Source: filepath.Join(hostDevDir, name),
			Target: filepath.Join(targetDevDir, name),
		})
	}
	return binds
}

// RootlessDevSymlinks returns the standard links for the minimal rootless /dev.
func RootlessDevSymlinks(devDir string) []Symlink {
	return []Symlink{
		{Path: filepath.Join(devDir, "ptmx"), Target: "pts/ptmx"},
		{Path: filepath.Join(devDir, "fd"), Target: "/proc/self/fd"},
		{Path: filepath.Join(devDir, "stdin"), Target: "/proc/self/fd/0"},
		{Path: filepath.Join(devDir, "stdout"), Target: "/proc/self/fd/1"},
		{Path: filepath.Join(devDir, "stderr"), Target: "/proc/self/fd/2"},
	}
}
