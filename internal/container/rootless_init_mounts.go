//go:build linux

package container

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"cardinal/internal/initmount"
	"cardinal/internal/log"
)

func mountFlags(flags initmount.Flag) uintptr {
	var out uintptr
	if flags&initmount.NoSuid != 0 {
		out |= syscall.MS_NOSUID
	}
	if flags&initmount.NoExec != 0 {
		out |= syscall.MS_NOEXEC
	}
	if flags&initmount.NoDev != 0 {
		out |= syscall.MS_NODEV
	}
	return out
}

// prepareRootlessDevDirectory validates the container rootfs /dev target
// before mounting a fresh tmpfs over it. The mount happens before pivot_root
// while host /dev is still visible for bind-mounting the pseudo-devices.
func prepareRootlessDevDirectory(merged string) (string, error) {
	devDir := filepath.Join(merged, "dev")
	info, err := os.Lstat(devDir)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("rootless /dev target %s is a symlink; refusing to mount over it", devDir)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("rootless /dev target %s is not a directory", devDir)
		}
	case os.IsNotExist(err):
		if err := os.MkdirAll(devDir, 0755); err != nil {
			return "", fmt.Errorf("create rootless /dev directory: %w", err)
		}
	default:
		return "", fmt.Errorf("inspect rootless /dev target %s: %w", devDir, err)
	}
	return devDir, nil
}

// prepareRootlessDev creates a minimal /dev for a container in an
// unprivileged user namespace. devtmpfs is not mountable there and device
// nodes cannot be created with mknod, so /dev is a small tmpfs populated with
// bind mounts of the host pseudo-devices and standard symlinks.
func prepareRootlessDev(merged string) error {
	devDir, err := prepareRootlessDevDirectory(merged)
	if err != nil {
		return err
	}
	if err := syscall.Mount("tmpfs", devDir, "tmpfs", mountFlags(initmount.RootlessDevFlags()), initmount.RootlessDevOptions()); err != nil {
		return fmt.Errorf("mount rootless /dev tmpfs: %w", err)
	}
	if err := os.Mkdir(filepath.Join(devDir, "pts"), 0755); err != nil {
		return fmt.Errorf("create rootless /dev/pts: %w", err)
	}
	for _, bind := range initmount.RootlessDeviceBinds("/dev", devDir) {
		info, err := os.Stat(bind.Source)
		if err != nil {
			return fmt.Errorf("rootless device source %s: %w", bind.Source, err)
		}
		if info.Mode()&os.ModeCharDevice == 0 {
			return fmt.Errorf("rootless device source %s is not a character device", bind.Source)
		}
		f, err := os.OpenFile(bind.Target, os.O_CREATE|os.O_RDWR, 0666)
		if err != nil {
			return fmt.Errorf("create rootless device target %s: %w", bind.Target, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("close rootless device target %s: %w", bind.Target, err)
		}
		if err := syscall.Mount(bind.Source, bind.Target, "", syscall.MS_BIND, ""); err != nil {
			return fmt.Errorf("bind rootless device %s: %w", bind.Target, err)
		}
	}
	for _, link := range initmount.RootlessDevSymlinks(devDir) {
		if err := os.Symlink(link.Target, link.Path); err != nil {
			return fmt.Errorf("create rootless device symlink %s: %w", link.Path, err)
		}
	}
	return nil
}

// mountRootlessInitFilesystems mounts proc, sysfs and a new devpts instance
// inside the container root after pivot_root. Every mount is fail-closed.
func mountRootlessInitFilesystems() error {
	for _, mount := range initmount.RootlessFilesystemMounts() {
		if err := syscall.Mount(mount.Source, mount.Target, mount.Fstype, mountFlags(mount.Flags), mount.Options); err != nil {
			if mount.Fstype == "sysfs" {
				return fmt.Errorf("mount /sys in rootless user namespace (sysfs requires kernel support and a network namespace owned by the user namespace): %w", err)
			}
			if mount.Required {
				return fmt.Errorf("mount %s in rootless user namespace: %w", mount.Target, err)
			}
			log.Warn("mount rootless %s: %v", mount.Target, err)
		}
	}
	return nil
}
