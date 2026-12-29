//go:build linux

package container

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"cardinal/internal/log"
)

// runMount runs mount(8) and includes its stderr in the returned error.
// Without this the reason for a failed mount is discarded.
func runMount(args ...string) error {
	out, err := exec.Command("mount", args...).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// RestrictDevShm mounts /dev/shm with restrictive options inside the container.
func RestrictDevShm(merged string) error {
	devShm := merged + "/dev/shm"

	// Ensure the directory exists
	if err := os.MkdirAll(devShm, 01777); err != nil {
		return fmt.Errorf("create /dev/shm: %w", err)
	}

	// Preferred: one mount with the hardening options. Some kernels reject the
	// combined option string, so fall back to a plain mount and apply the same
	// flags with a remount. The remount is required: if the flags cannot be
	// applied, the mount fails rather than leaving /dev/shm executable.
	if runMount("-t", "tmpfs", "-o", "size=64M,mode=1777,noexec,nosuid,nodev", "tmpfs", devShm) == nil {
		return nil
	}
	if err := runMount("-t", "tmpfs", "-o", "size=64M,mode=1777", "tmpfs", devShm); err != nil {
		return fmt.Errorf("mount /dev/shm: %w", err)
	}
	if err := runMount("-o", "remount,noexec,nosuid,nodev", devShm); err != nil {
		return fmt.Errorf("harden /dev/shm (noexec,nosuid,nodev): %w", err)
	}
	return nil
}

// RestrictDevMqueue mounts /dev/mqueue with restrictive options.
func RestrictDevMqueue(merged string) error {
	devMqueue := merged + "/dev/mqueue"

	// Ensure the directory exists
	if err := os.MkdirAll(devMqueue, 01777); err != nil {
		return fmt.Errorf("create /dev/mqueue: %w", err)
	}

	// Preferred: one mount with the hardening options. Some kernels do not
	// accept them for mqueue, so fall back to a plain mount. The mount itself
	// must succeed; the extra flags are then applied best-effort, and a failure
	// is reported so the reduced hardening is visible in the logs.
	if runMount("-t", "mqueue", "-o", "mode=1777,noexec,nosuid,nodev", "mqueue", devMqueue) == nil {
		return nil
	}
	if err := runMount("-t", "mqueue", "mqueue", devMqueue); err != nil {
		return fmt.Errorf("mount /dev/mqueue: %w", err)
	}
	if err := runMount("-o", "remount,noexec,nosuid,nodev", devMqueue); err != nil {
		log.Warn("/dev/mqueue mounted without noexec,nosuid,nodev: %v", err)
	}
	return nil
}

// RestrictProcSys mounts /proc/sys as read-only.
func RestrictProcSys(merged string) error {
	procSys := merged + "/proc/sys"

	// Check if /proc/sys exists
	if _, err := os.Stat(procSys); os.IsNotExist(err) {
		return nil
	}

	// Bind mount /proc/sys to itself
	if err := runMount("--bind", procSys, procSys); err != nil {
		return fmt.Errorf("bind mount /proc/sys: %w", err)
	}

	// Remount as read-only
	if err := runMount("--bind", "-o", "remount,ro", procSys, procSys); err != nil {
		return fmt.Errorf("remount /proc/sys read-only: %w", err)
	}

	return nil
}

// RestrictSys mounts /sys as read-only.
func RestrictSys(merged string) error {
	sysDir := merged + "/sys"

	// Check if /sys exists
	if _, err := os.Stat(sysDir); os.IsNotExist(err) {
		return nil
	}

	// Bind mount /sys to itself
	if err := runMount("--bind", sysDir, sysDir); err != nil {
		return fmt.Errorf("bind mount /sys: %w", err)
	}

	// Remount as read-only
	if err := runMount("--bind", "-o", "remount,ro", sysDir, sysDir); err != nil {
		return fmt.Errorf("remount /sys read-only: %w", err)
	}

	return nil
}

// ApplyDeviceRestrictions applies all device restrictions to the container.
//
// /dev/shm and /dev/mqueue are mandatory: a failure aborts the start. The
// read-only remounts of /proc/sys and /sys are best-effort. On some hosts the
// bind mount is refused (observed on a GitHub-hosted runner, exit status 255),
// and the start is then allowed to proceed with a logged warning that names the
// unprotected path. Other isolation (no_new_privs, capability drops, the default
// seccomp profile, the PID namespace) still applies in that case.
func ApplyDeviceRestrictions(merged string) error {
	restrictions := []struct {
		name      string
		fn        func(string) error
		mandatory bool
	}{
		{"restrict /dev/shm", RestrictDevShm, true},
		{"restrict /dev/mqueue", RestrictDevMqueue, true},
		{"restrict /proc/sys", RestrictProcSys, false},
		{"restrict /sys", RestrictSys, false},
	}

	for _, r := range restrictions {
		if err := r.fn(merged); err != nil {
			if r.mandatory {
				return fmt.Errorf("%s: %w", r.name, err)
			}
			log.Warn("%s not applied, continuing without read-only protection: %v", r.name, err)
		}
	}
	return nil
}

// restrictDevShmDirect mounts /dev/shm with direct syscalls for a container
// init inside a user namespace. mount(8) from the container rootfs is not
// used because it may be absent and is not user-namespace aware.
func restrictDevShmDirect(merged string) error {
	devShm := merged + "/dev/shm"
	if err := os.MkdirAll(devShm, 01777); err != nil {
		return fmt.Errorf("create /dev/shm: %w", err)
	}
	flags := uintptr(syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NODEV)
	if err := syscall.Mount("tmpfs", devShm, "tmpfs", flags, "size=64M,mode=1777"); err == nil {
		return nil
	}
	if err := syscall.Mount("tmpfs", devShm, "tmpfs", 0, "size=64M,mode=1777"); err != nil {
		return fmt.Errorf("mount /dev/shm: %w", err)
	}
	if err := syscall.Mount("", devShm, "", syscall.MS_REMOUNT|flags, ""); err != nil {
		return fmt.Errorf("harden /dev/shm (noexec,nosuid,nodev): %w", err)
	}
	return nil
}

// restrictDevMqueueDirect mounts /dev/mqueue with direct syscalls for a
// container init inside a user namespace. The mount is mandatory; the extra
// hardening flags are best effort and a failure is logged.
func restrictDevMqueueDirect(merged string) error {
	devMqueue := merged + "/dev/mqueue"
	if err := os.MkdirAll(devMqueue, 01777); err != nil {
		return fmt.Errorf("create /dev/mqueue: %w", err)
	}
	flags := uintptr(syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NODEV)
	if err := syscall.Mount("mqueue", devMqueue, "mqueue", flags, "mode=1777"); err == nil {
		return nil
	}
	if err := syscall.Mount("mqueue", devMqueue, "mqueue", 0, "mode=1777"); err != nil {
		return fmt.Errorf("mount /dev/mqueue: %w", err)
	}
	if err := syscall.Mount("", devMqueue, "", syscall.MS_REMOUNT|flags, ""); err != nil {
		log.Warn("/dev/mqueue mounted without noexec,nosuid,nodev: %v", err)
	}
	return nil
}

// ApplyRootlessDeviceRestrictions applies /dev/shm and /dev/mqueue restrictions
// with direct syscalls inside a user namespace. /proc/sys and /sys read-only
// remounts are already enforced fail-closed earlier in InitContainer.
func ApplyRootlessDeviceRestrictions(merged string) error {
	if err := restrictDevShmDirect(merged); err != nil {
		return fmt.Errorf("restrict /dev/shm: %w", err)
	}
	if err := restrictDevMqueueDirect(merged); err != nil {
		return fmt.Errorf("restrict /dev/mqueue: %w", err)
	}
	return nil
}

// allowedDevNodes is the default-allow device list for container /dev,
// Docker parity (only pseudo-devices; host disks, kvm, fuse stay out).
// Anything else must be created explicitly by the workload itself, which
// requires the MKNOD capability (no longer in the default set).
var allowedDevNodes = map[string]bool{
	"null": true, "zero": true, "full": true,
	"random": true, "urandom": true,
	"tty": true, "console": true, "ptmx": true,
	"pts": true, "shm": true,
	"fd": true, "stdin": true, "stdout": true, "stderr": true,
	"core": true,
}

// PruneDevtmpfs removes every entry of a devtmpfs mount except the
// allowlist above. The container gets a fresh devtmpfs with the full host
// device set, so without pruning any container-root process (the default
// user) could open host disks directly — uid 0 here is uid 0 on the host
// (no user namespace), and device cgroups are not applied.
func PruneDevtmpfs(devDir string) error {
	entries, err := os.ReadDir(devDir)
	if err != nil {
		return fmt.Errorf("read /dev: %w", err)
	}
	for _, e := range entries {
		if allowedDevNodes[e.Name()] {
			continue
		}
		if err := os.RemoveAll(devDir + "/" + e.Name()); err != nil {
			return fmt.Errorf("prune /dev/%s: %w", e.Name(), err)
		}
	}
	return nil
}

// RestrictSensitiveDevices restricts access to sensitive device files.
func RestrictSensitiveDevices(merged string) error {
	// Create a minimal /dev with only safe devices
	devDir := merged + "/dev"
	if err := os.MkdirAll(devDir, 0755); err != nil {
		return fmt.Errorf("create /dev: %w", err)
	}

	// Mount devtmpfs if not already mounted
	if err := exec.Command("mount", "-t", "devtmpfs", "devtmpfs", devDir).Run(); err != nil {
		log.Warn("mount devtmpfs: %v", err)
	}

	// Remove or restrict access to sensitive devices
	sensitiveDevices := []string{
		"/dev/mem",
		"/dev/kmem",
		"/dev/sda",
		"/dev/sda1",
		"/dev/nvme0n1",
		"/dev/vda",
	}

	for _, device := range sensitiveDevices {
		// Create a node that denies access
		devicePath := merged + device
		if _, err := os.Stat(devicePath); err == nil {
			// Remove the device node
			if err := os.Remove(devicePath); err != nil {
				log.Warn("remove %s: %v", device, err)
			}
		}
	}

	return nil
}

// RestrictMountOperations restricts mount operations inside the container.
func RestrictMountOperations() error {
	// This is typically handled by seccomp or AppArmor profiles
	// For additional safety, we can set the no_new_privs flag
	// which prevents gaining new privileges through setuid binaries

	// Set PR_SET_NO_NEW_PRIVS.
	//
	// Константа была 0x38 (= 56, PR_SET_MDWE) вместо 38 (= 0x26,
	// PR_SET_NO_NEW_PRIVS — см. init.go). prctl отверг бы такой вызов
	// с EINVAL, то есть ограничение молча не применялось.
	if _, _, errno := syscall.Syscall6(
		syscall.SYS_PRCTL,
		PR_SET_NO_NEW_PRIVS,
		1,
		0, 0, 0, 0,
	); errno != 0 {
		return fmt.Errorf("set no_new_privs: %v", errno)
	}

	return nil
}
