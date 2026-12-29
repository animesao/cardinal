//go:build linux

package container

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"cardinal/internal/log"
	"cardinal/internal/state"
)

var capMap = map[string]uintptr{
	"CHOWN":              0,
	"DAC_OVERRIDE":       1,
	"DAC_READ_SEARCH":    2,
	"FOWNER":             3,
	"FSETID":             4,
	"KILL":               5,
	"SETGID":             6,
	"SETUID":             7,
	"SETPCAP":            8,
	"LINUX_IMMUTABLE":    9,
	"NET_BIND_SERVICE":   10,
	"NET_BROADCAST":      11,
	"NET_ADMIN":          12,
	"NET_RAW":            13,
	"IPC_LOCK":           14,
	"IPC_OWNER":          15,
	"SYS_MODULE":         16,
	"SYS_RAWIO":          17,
	"SYS_CHROOT":         18,
	"SYS_PTRACE":         19,
	"SYS_PACCT":          20,
	"SYS_ADMIN":          21,
	"SYS_BOOT":           22,
	"SYS_NICE":           23,
	"SYS_RESOURCE":       24,
	"SYS_TIME":           25,
	"SYS_TTY_CONFIG":     26,
	"MKNOD":              27,
	"LEASE":              28,
	"AUDIT_WRITE":        29,
	"AUDIT_CONTROL":      30,
	"SETFCAP":            31,
	"MAC_OVERRIDE":       32,
	"MAC_ADMIN":          33,
	"SYSLOG":             34,
	"WAKE_ALARM":         35,
	"BLOCK_SUSPEND":      36,
	"AUDIT_READ":         37,
	"PERFMON":            38,
	"BPF":                39,
	"CHECKPOINT_RESTORE": 40,
}

const (
	PR_CAPBSET_READ     = 0x16
	PR_CAPBSET_DROP     = 0x15
	PR_SET_NO_NEW_PRIVS = 0x26
)

func prctl(option uintptr, arg2, arg3, arg4, arg5 uintptr) error {
	_, _, err := syscall.Syscall6(syscall.SYS_PRCTL, option, arg2, arg3, arg4, arg5, 0)
	if err != 0 {
		return err
	}
	return nil
}

func setNoNewPrivileges() error {
	return prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
}

// defaultContainerCapabilities matches the conventional Docker default set:
// applications retain common filesystem, identity, and low-port capabilities,
// while dangerous capabilities such as SYS_ADMIN and SYS_MODULE stay dropped.
// A completely empty default set breaks ordinary images (for example nginx
// needs CAP_CHOWN during its entrypoint initialization).
var defaultContainerCapabilities = map[string]bool{
	"CHOWN":            true,
	"DAC_OVERRIDE":     true,
	"FOWNER":           true,
	"FSETID":           true,
	"KILL":             true,
	"SETGID":           true,
	"SETUID":           true,
	"SETPCAP":          true,
	"NET_BIND_SERVICE": true,
	"NET_RAW":          true,
	"SYS_CHROOT":       true,
	"AUDIT_WRITE":      true,
	"SETFCAP":          true,
}

// NOTE: MKNOD is intentionally absent (Docker keeps it, but Docker also
// confines devices with a device-cgroup allowlist which cardinal does not
// apply yet). Grant explicitly with --cap-add MKNOD when the workload must
// create device nodes (e.g. /dev/net/tun for VPN images).

func requestedCapabilities(c *Container) (map[string]bool, error) {
	keep := make(map[string]bool, len(defaultContainerCapabilities))
	for name := range defaultContainerCapabilities {
		keep[name] = true
	}
	for _, capName := range c.CapAdd {
		name := strings.ToUpper(strings.TrimPrefix(capName, "CAP_"))
		if name == "ALL" {
			for capName := range capMap {
				keep[capName] = true
			}
			continue
		}
		if _, ok := capMap[name]; !ok {
			return nil, fmt.Errorf("unknown capability: %s", capName)
		}
		keep[name] = true
	}
	if c.User != "" {
		keep["SETUID"] = true
		keep["SETGID"] = true
	}
	for _, capName := range c.CapDrop {
		name := strings.ToUpper(strings.TrimPrefix(capName, "CAP_"))
		if name == "ALL" {
			keep = map[string]bool{}
			continue
		}
		delete(keep, name)
	}
	return keep, nil
}

func applyCapabilities(c *Container) error {
	keep, err := requestedCapabilities(c)
	if err != nil {
		return err
	}

	var data [2]unix.CapUserData
	for name := range keep {
		value := capMap[name]
		word := value / 32
		bit := value % 32
		data[word].Effective |= 1 << bit
		data[word].Permitted |= 1 << bit
	}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err := unix.Capset(&header, &data[0]); err != nil {
		return fmt.Errorf("apply capabilities: %w", err)
	}

	// Also remove every capability from the bounding set unless it is in the
	// effective allow-list; descendants cannot regain a dropped capability.
	for name, value := range capMap {
		if !keep[name] {
			if err := prctl(PR_CAPBSET_DROP, value, 0, 0, 0); err != nil {
				return fmt.Errorf("drop capability %s: %w", name, err)
			}
		}
	}
	return nil
}

// RLIMIT constants (not all are exported in Go's syscall on linux/amd64)
const (
	rlimitNPROC      = 6
	rlimitMEMLOCK    = 8
	rlimitRSS        = 5
	rlimitRTPRIO     = 14
	rlimitRTTIME     = 15
	rlimitSIGPENDING = 11
	rlimitMSGQUEUE   = 12
	rlimitNICE       = 13
)

func applyUlimits(ulimits []Ulimit) {
	for _, u := range ulimits {
		rlimit := syscall.Rlimit{Cur: u.Soft, Max: u.Hard}
		var resource int
		switch strings.ToUpper(u.Name) {
		case "NOFILE":
			resource = syscall.RLIMIT_NOFILE
		case "NPROC":
			resource = rlimitNPROC
		case "CORE":
			resource = syscall.RLIMIT_CORE
		case "STACK":
			resource = syscall.RLIMIT_STACK
		case "FSIZE":
			resource = syscall.RLIMIT_FSIZE
		case "DATA":
			resource = syscall.RLIMIT_DATA
		case "AS":
			resource = syscall.RLIMIT_AS
		case "MEMLOCK":
			resource = rlimitMEMLOCK
		case "RSS":
			resource = rlimitRSS
		case "RTPRIO":
			resource = rlimitRTPRIO
		case "RTTIME":
			resource = rlimitRTTIME
		case "SIGPENDING":
			resource = rlimitSIGPENDING
		case "MSGQUEUE":
			resource = rlimitMSGQUEUE
		case "NICE":
			resource = rlimitNICE
		default:
			continue
		}
		if err := syscall.Setrlimit(resource, &rlimit); err != nil {
			log.Warn("set rlimit %s: %v", u.Name, err)
		}
	}
}

func ensureUsrMerge() {
	for _, dir := range []struct{ link, target string }{
		{"/bin", "/usr/bin"},
		{"/sbin", "/usr/sbin"},
		{"/lib", "/usr/lib"},
		{"/lib64", "/usr/lib64"},
	} {
		if _, err := os.Stat(dir.link); os.IsNotExist(err) {
			if _, err := os.Stat(dir.target); err == nil {
				if err := os.Symlink(dir.target, dir.link); err != nil {
					log.Warn("create usr-merge symlink %s: %v", dir.link, err)
				}
			}
		}
	}
}

func allowedContainerSysctl(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	// These are network-namespace scoped on supported Linux kernels. Refuse
	// all other names rather than guessing whether a future kernel scopes them.
	if !strings.HasPrefix(name, "net.") || strings.Contains(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func waitForNetworkSetup() error {
	readyValue := strings.TrimSpace(os.Getenv("CARDINAL_INIT_READY_FD"))
	goValue := strings.TrimSpace(os.Getenv("CARDINAL_INIT_GO_FD"))
	if readyValue == "" && goValue == "" {
		return nil
	}
	readyFD, readyErr := strconv.Atoi(readyValue)
	goFD, goErr := strconv.Atoi(goValue)
	if readyErr != nil || goErr != nil || readyFD < 0 || goFD < 0 {
		return fmt.Errorf("invalid network handshake file descriptors")
	}
	ready := os.NewFile(uintptr(readyFD), "cardinal-network-ready")
	gate := os.NewFile(uintptr(goFD), "cardinal-network-release")
	if ready == nil || gate == nil {
		return fmt.Errorf("network handshake file descriptors are unavailable")
	}
	if _, err := ready.WriteString("ready\n"); err != nil {
		_ = ready.Close()
		_ = gate.Close()
		return fmt.Errorf("signal network readiness: %w", err)
	}
	_ = ready.Close()
	defer func() { _ = gate.Close() }()
	line, err := bufio.NewReader(gate).ReadString('\n')
	if err != nil {
		return fmt.Errorf("wait for network setup: %w", err)
	}
	if strings.TrimSpace(line) != "go" {
		return fmt.Errorf("network setup was not released")
	}
	return nil
}

func startupMountedWorkingDir(c *Container, current string) string {
	if c == nil || len(c.Volumes) == 0 {
		return ""
	}
	for _, token := range strings.Fields(c.StartupScript) {
		candidate := strings.Trim(token, "\\\"'`;,()[]{}")
		if candidate == "" || strings.HasPrefix(candidate, "-") || strings.HasPrefix(candidate, "/") {
			continue
		}
		if !strings.Contains(candidate, ".") && !strings.HasPrefix(candidate, "./") {
			continue
		}
		if _, err := os.Stat(filepath.Join(current, candidate)); err == nil {
			return ""
		}
		for _, volume := range c.Volumes {
			if !strings.HasPrefix(volume.Target, "/") || volume.Target == "/" {
				continue
			}
			if _, err := os.Stat(filepath.Join(volume.Target, candidate)); err == nil {
				return volume.Target
			}
		}
	}
	return ""
}

func InitContainer(id, merged string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("container init only supported on Linux")
	}

	// Rootless mode: announce the user namespace, block until the parent has
	// applied and verified uid_map/gid_map, then verify our mapped identity.
	// This runs before any privileged setup. Rootful mode passes no
	// descriptors, so this is a no-op there.
	if err := waitForUserNamespaceSetup(); err != nil {
		return err
	}
	rootlessInit := initInUserNamespace()

	c, err := Load(id)
	if err != nil {
		return err
	}
	if err := waitForNetworkSetup(); err != nil {
		return err
	}

	cfgData, cfgErr := os.ReadFile(state.ImageDir(c.ImageName, c.ImageTag) + "/config.json")
	if cfgErr != nil {
		log.Warn("read image config: %v", cfgErr)
	}

	if err := syscall.Sethostname([]byte(c.Hostname)); err != nil {
		return fmt.Errorf("sethostname: %w", err)
	}

	if err := syscall.Chdir(merged); err != nil {
		return fmt.Errorf("chdir to merged: %w", err)
	}

	// The helper is the only supported in-container execution path. Mount it
	// read-only before pivot_root and fail closed if provisioning fails. Exec
	// policy is no longer stored in the rootfs; it is passed through a memfd.
	if err := bindExecHelper(merged); err != nil {
		return fmt.Errorf("provision exec helper: %w", err)
	}
	if rootlessInit {
		if err := prepareRootlessDev(merged); err != nil {
			return fmt.Errorf("prepare rootless /dev: %w", err)
		}
	}

	putOld := filepath.Join(merged, ".old_root")
	if err := os.MkdirAll(putOld, 0700); err != nil {
		return fmt.Errorf("mkdir .old_root: %w", err)
	}
	if err := syscall.PivotRoot(merged, putOld); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := syscall.Chdir("/"); err != nil {
		return fmt.Errorf("chdir: %w", err)
	}
	if err := syscall.Unmount("/.old_root", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("unmount old_root: %w", err)
	}
	if err := os.RemoveAll("/.old_root"); err != nil {
		return fmt.Errorf("remove old_root: %w", err)
	}

	os.MkdirAll("/proc", 0755)
	os.MkdirAll("/dev", 0755)
	os.MkdirAll("/sys", 0755)
	os.MkdirAll("/dev/pts", 0755)
	os.MkdirAll("/tmp", os.ModeSticky|0777)

	if rootlessInit {
		// User-namespace init: /dev was already set up as a minimal tmpfs
		// with bind-mounted host pseudo-devices before pivot_root. Mount
		// proc, sysfs and a new devpts instance with direct syscalls.
		if err := mountRootlessInitFilesystems(); err != nil {
			return err
		}
	} else {
		for _, mount := range []struct {
			what, target, fstype string
			required             bool
		}{
			{"proc", "/proc", "proc", true},
			{"devtmpfs", "/dev", "devtmpfs", false},
			{"sysfs", "/sys", "sysfs", true},
			{"devpts", "/dev/pts", "devpts", false},
		} {
			if err := syscall.Mount(mount.what, mount.target, mount.fstype, 0, ""); err != nil {
				if mount.required {
					return fmt.Errorf("mount %s: %w", mount.target, err)
				}
				log.Warn("mount %s: %v", mount.target, err)
			}
		}

		// Minimal /dev: the fresh devtmpfs above carries the full host device
		// set (disks, kvm, ...). Prune it to pseudo-devices before dropping
		// privileges — uid 0 in the container is uid 0 on the host.
		if err := PruneDevtmpfs("/dev"); err != nil {
			return fmt.Errorf("prune /dev: %w", err)
		}
	}

	// Never write arbitrary host-visible kernel settings from a container
	// specification. Only the explicitly namespaced network knobs are allowed;
	// global settings such as kernel.core_pattern could otherwise affect the
	// host even though this process is in a private mount/network namespace.
	for k, v := range c.Sysctls {
		if !allowedContainerSysctl(k) {
			return fmt.Errorf("sysctl %q is not allowed in an unprivileged container", k)
		}
		path := "/proc/sys/" + strings.ReplaceAll(k, ".", "/")
		if err := os.WriteFile(path, []byte(v), 0644); err != nil {
			return fmt.Errorf("set sysctl %s: %w", k, err)
		}
	}

	// Remount /proc/sys and /sys as read-only to prevent kernel parameter escapes
	for _, remount := range []struct {
		source, target string
		flags          uintptr
	}{
		{"/proc/sys", "/proc/sys", syscall.MS_BIND},
		{"/proc/sys", "/proc/sys", syscall.MS_BIND | syscall.MS_RDONLY | syscall.MS_REMOUNT},
		{"/sys", "/sys", syscall.MS_BIND},
		{"/sys", "/sys", syscall.MS_BIND | syscall.MS_RDONLY | syscall.MS_REMOUNT},
	} {
		if err := syscall.Mount(remount.source, remount.target, "", remount.flags, ""); err != nil {
			if rootlessInit {
				return fmt.Errorf("remount %s read-only in rootless user namespace: %w", remount.target, err)
			}
			return fmt.Errorf("remount %s read-only: %w", remount.target, err)
		}
	}

	// Ensure /tmp is world-writable (critical for images that switch users)
	if err := os.Chmod("/tmp", 01777); err != nil {
		log.Warn("chmod /tmp: %v", err)
	}

	// Bring up loopback when the image contains a network utility. Minimal
	// images such as eclipse-temurin do not ship iproute2; the host-side veth
	// setup already enables loopback, so missing utilities are not a startup
	// failure and should not generate a misleading warning.
	if ipPath, lookErr := exec.LookPath("ip"); lookErr == nil {
		_ = exec.Command(ipPath, "link", "set", "lo", "up").Run()
	} else if ifconfigPath, lookErr := exec.LookPath("ifconfig"); lookErr == nil {
		_ = exec.Command(ifconfigPath, "lo", "up").Run()
	}

	// Bring up the container's primary interface once the host-side veth setup
	// (which runs concurrently with this init) has attached an address. With
	// --network none there is no eth0 at all, and with host networking the
	// host's interface is already up, so both skip the wait entirely — the old
	// unconditional 200x100ms loop made every --network none container stall
	// ~20s before its command started, which in turn made crash-loop restarts
	// take ~26s per cycle. The bounded wait also means a missing interface can
	// never stall startup indefinitely.
	if c.NetworkMode != "none" && c.NetworkMode != "host" {
		// Minimal images may not contain iproute2. The host-side network setup
		// has already configured the namespace in that case, so do not spend
		// five seconds polling an unavailable command.
		if _, ipErr := exec.LookPath("ip"); ipErr == nil {
			for i := 0; i < 50; i++ {
				out, _ := exec.Command("ip", "addr", "show", "eth0").Output()
				if len(out) > 0 {
					s := string(out)
					if !strings.Contains(s, "NO-CARRIER") && strings.Contains(s, "inet ") {
						if err := exec.Command("ip", "link", "set", "eth0", "up").Run(); err != nil {
							log.Warn("enable eth0: %v", err)
						}
						break
					}
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}

	ensureUsrMerge()

	// Write /etc/resolv.conf with custom DNS or defaults
	if len(c.DNS) > 0 {
		var sb strings.Builder
		for _, d := range c.DNS {
			sb.WriteString("nameserver " + d + "\n")
		}
		if err := os.WriteFile("/etc/resolv.conf", []byte(sb.String()), 0644); err != nil {
			return fmt.Errorf("write resolv.conf: %w", err)
		}
	} else {
		if err := os.WriteFile("/etc/resolv.conf", []byte("nameserver 8.8.8.8\nnameserver 8.8.4.4\n"), 0644); err != nil {
			return fmt.Errorf("write default resolv.conf: %w", err)
		}
	}

	var cfg struct {
		Config struct {
			Env        []string `json:"Env"`
			WorkingDir string   `json:"WorkingDir"`
			User       string   `json:"User"`
		} `json:"config"`
	}
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		return fmt.Errorf("parse image config: %w", err)
	}
	// Older containers did not copy the image USER into container state.
	// Use the image user when no explicit container user was configured.
	if c.User == "" {
		c.User = cfg.Config.User
	}

	c.Env = append(cfg.Config.Env, c.Env...)

	wd := cfg.Config.WorkingDir
	if c.WorkingDir != "" {
		wd = c.WorkingDir
	}
	// Containers created by older CARDINAL versions may still contain the generic
	// /home/container working directory even though their application files
	// are mounted elsewhere. For the common relative-jar/script case, use the
	// mounted directory when the referenced file exists there. This keeps old
	// Minecraft/service containers startable without requiring recreation.
	if wd == "/home/container" && c.StartupScript != "" {
		if candidate := startupMountedWorkingDir(c, wd); candidate != "" {
			wd = candidate
		}
	}
	if wd != "" {
		if err := os.MkdirAll(wd, 0755); err != nil {
			return fmt.Errorf("create working directory: %w", err)
		}
		if err := syscall.Chdir(wd); err != nil {
			return fmt.Errorf("chdir working directory: %w", err)
		}
	}

	defaultPath := "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	hasPath := false
	for _, e := range c.Env {
		if len(e) >= 5 && e[:5] == "PATH=" {
			hasPath = true
			break
		}
	}
	if !hasPath {
		c.Env = append(c.Env, "PATH="+defaultPath)
	}
	hasHome := false
	for _, e := range c.Env {
		if len(e) >= 5 && e[:5] == "HOME=" {
			hasHome = true
			break
		}
	}
	if !hasHome {
		c.Env = append(c.Env, "HOME=/root")
	}
	hasTerm := false
	for _, e := range c.Env {
		if len(e) >= 5 && e[:5] == "TERM=" {
			hasTerm = true
			break
		}
	}
	if !hasTerm {
		c.Env = append(c.Env, "TERM=xterm")
	}

	// Resolve the configured user before touching credentials or volumes.
	// Unknown names and malformed IDs are fatal; they must never degrade to
	// the init process's original UID 0.
	resolvedUID, resolvedGID, hasUser, err := resolveContainerUser(c.User, "/")
	if err != nil {
		return err
	}
	if rootlessInit {
		if err := validateRootlessInitUser(resolvedUID, resolvedGID, hasUser); err != nil {
			return fmt.Errorf("validate rootless container user mapping: %w", err)
		}
		if err := applyRootlessSecretOwnership(c); err != nil {
			return err
		}
	}

	// Bind and NFS mounts are host-backed data: never recursively chmod or
	// chown them. Named volumes are runtime-owned and may receive copy-up
	// ownership for an explicitly configured non-root user. Rootless init
	// applies container IDs inside the mapped user namespace and fails closed
	// when ownership cannot be applied; rootful keeps its best-effort warning.
	if hasUser && resolvedUID != 0 {
		for _, vol := range c.Volumes {
			if vol.Type != VolumeTypeVolume {
				continue
			}
			if err := os.Lchown(vol.Target, resolvedUID, resolvedGID); err != nil {
				if rootlessInit {
					return fmt.Errorf("chown named volume %s in rootless user namespace: %w", vol.Target, err)
				}
				log.Warn("chown named volume %s: %v", vol.Target, err)
			}
			if err := filepath.Walk(vol.Target, func(path string, info os.FileInfo, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if info.Mode()&os.ModeSymlink != 0 {
					return nil
				}
				return os.Lchown(path, resolvedUID, resolvedGID)
			}); err != nil {
				if rootlessInit {
					return fmt.Errorf("chown named volume contents %s in rootless user namespace: %w", vol.Target, err)
				}
				log.Warn("chown named volume contents %s: %v", vol.Target, err)
			}
		}
	}

	// Apply device restrictions while the init process still has the mount
	// capability. Applying these after capability dropping only produced noisy
	// exit status 32 warnings and left the best-effort restrictions unapplied.
	if rootlessInit {
		if err := ApplyRootlessDeviceRestrictions("/"); err != nil {
			return fmt.Errorf("apply device restrictions: %w", err)
		}
	} else if err := ApplyDeviceRestrictions("/"); err != nil {
		return fmt.Errorf("apply device restrictions: %w", err)
	}

	// Set the effective/permitted capability sets before switching away from root.
	// The bounding-set drops below make these removals irreversible for children.
	if err := applyCapabilities(c); err != nil {
		return err
	}

	// Apply the already validated user identity.
	if hasUser {
		if err := syscall.Setgid(resolvedGID); err != nil {
			return fmt.Errorf("setgid: %w", err)
		}
		if err := syscall.Setuid(resolvedUID); err != nil {
			return fmt.Errorf("setuid: %w", err)
		}
	}

	// no_new_privs is always enabled for the container init process. This is
	// intentionally a security default; the flag remains accepted for API
	// compatibility but cannot weaken the runtime policy.
	if err := setNoNewPrivileges(); err != nil {
		return fmt.Errorf("set no-new-privileges: %w", err)
	}

	// Apply readonly rootfs (remount / as readonly after /proc is mounted)
	if c.ReadonlyRootfs {
		if err := syscall.Mount("", "/", "", syscall.MS_REMOUNT|syscall.MS_RDONLY, ""); err != nil {
			return fmt.Errorf("remount rootfs read-only: %w", err)
		}
	}

	// Apply ulimits
	if len(c.Ulimits) > 0 {
		applyUlimits(c.Ulimits)
	}

	// Inject cardinal environment variables for startup scripts
	c.Env = append(c.Env,
		"CARDINAL_CONTAINER_ID="+c.ID,
		"CARDINAL_CONTAINER_NAME="+c.Name,
		"CARDINAL_IMAGE_NAME="+c.ImageName,
		"CARDINAL_IMAGE_TAG="+c.ImageTag,
		"CARDINAL_HOSTNAME="+c.Hostname,
		"CARDINAL_MEMORY="+strconv.FormatInt(c.MemoryLimit, 10),
		"CARDINAL_CPU="+strconv.FormatFloat(c.CPUCount, 'f', -1, 64),
		"CARDINAL_IP="+c.IP,
		"CARDINAL_RESTART="+c.Restart,
	)
	for _, p := range c.Ports {
		key := fmt.Sprintf("CARDINAL_PORT_%s_%d", strings.ToUpper(p.Protocol), p.HostPort)
		c.Env = append(c.Env, key+"="+strconv.Itoa(p.ContainerPort))
	}

	// Create /cardinal utility scripts inside container
	os.MkdirAll("/cardinal", 0755)
	cardinalScripts := map[string]string{
		"info": `#!/bin/sh
echo "=== Container Info ==="
echo "ID:       $CARDINAL_CONTAINER_ID"
echo "Name:     $CARDINAL_CONTAINER_NAME"
echo "Image:    $CARDINAL_IMAGE_NAME:$CARDINAL_IMAGE_TAG"
echo "Hostname: $CARDINAL_HOSTNAME"
echo "IP:       $CARDINAL_IP"
echo "Memory:   $CARDINAL_MEMORY"
echo "CPU:      $CARDINAL_CPU"
echo "Restart:  $CARDINAL_RESTART"
echo "Ports:"
env | grep ^CARDINAL_PORT_ | while IFS='=' read -r k v; do echo "  $k=$v"; done
`,
		"env": `#!/bin/sh
env | grep ^CARDINAL_ | sort | while IFS='=' read -r k v; do echo "$k=$v"; done
`,
		"help": `#!/bin/sh
echo "Available cardinal utility scripts:"
echo "  /cardinal/info  - Show container information"
echo "  /cardinal/env   - Show cardinal environment variables"
echo "  /cardinal/help  - Show this help"
echo ""
echo "Environment variables available:"
echo "  CARDINAL_CONTAINER_ID   - Container ID"
echo "  CARDINAL_CONTAINER_NAME - Container name"
echo "  CARDINAL_IMAGE_NAME     - Image name"
echo "  CARDINAL_IMAGE_TAG      - Image tag"
echo "  CARDINAL_HOSTNAME       - Container hostname"
echo "  CARDINAL_IP             - Container IP address"
echo "  CARDINAL_MEMORY         - Memory limit (bytes)"
echo "  CARDINAL_CPU            - CPU limit (cores)"
echo "  CARDINAL_RESTART        - Restart policy"
echo "  CARDINAL_PORT_TCP_*     - Port mappings (TCP)"
echo "  CARDINAL_PORT_UDP_*     - Port mappings (UDP)"
`,
	}
	for name, content := range cardinalScripts {
		if err := os.WriteFile("/cardinal/"+name, []byte(content), 0755); err != nil {
			return fmt.Errorf("write /cardinal/%s: %w", name, err)
		}
	}

	// Seccomp goes on last, immediately before exec, and fail-closed: a
	// container that cannot be confined must not start. It cannot go next to
	// the capability drop because the readonly-rootfs remount above is itself
	// a mount(2) call, and mount is on the deny-list by design.
	//
	// CARDINAL_SECCOMP=0 is the documented escape hatch for hosts whose kernel
	// refuses the filter. It is logged loudly rather than skipped in silence -
	// the opposite of the old --seccomp-profile behaviour.
	if os.Getenv("CARDINAL_SECCOMP") != "0" {
		if err := ApplyDefaultSeccompProfile(); err != nil {
			return fmt.Errorf("apply seccomp profile: %w", err)
		}
	} else {
		log.Warn("seccomp disabled via CARDINAL_SECCOMP=0 - this container runs without syscall confinement")
	}

	// If a startup script is provided it IS the container command (panel-style
	// startup command / Pterodactyl semantics): exec it as PID 1 and never fall
	// through to the image entrypoint/CMD. This is what lets the panel's
	// "Команда запуска" replace the image default — e.g. run Paper with the
	// panel-supplied command instead of the image's own init/download logic
	// (itzg/minecraft-server and friends), which previously still started after
	// the script finished.
	if c.StartupScript != "" {
		scriptPath := "/startup.sh"
		if err := os.WriteFile(scriptPath, []byte(c.StartupScript), 0755); err != nil {
			return fmt.Errorf("write startup script: %w", err)
		}
		// The script inherits the container environment (image JAVA_HOME, PATH,
		// locale, CARDINAL_* vars) and stdin, so interactive servers such as
		// Paper receive commands from cardinal attach / the desktop console.
		return syscall.Exec("/bin/sh", []string{"/bin/sh", scriptPath}, c.Env)
	}

	cmdPath := c.Cmd[0]
	cmdArgs := c.Cmd

	if _, err := os.Stat(cmdPath); os.IsNotExist(err) {
		searchPath := defaultPath
		for _, e := range c.Env {
			if strings.HasPrefix(e, "PATH=") {
				searchPath = e[5:]
				break
			}
		}
		if err := os.Setenv("PATH", searchPath); err != nil {
			return fmt.Errorf("set PATH: %w", err)
		}
		if resolved, err := exec.LookPath(cmdPath); err == nil {
			cmdPath = resolved
			cmdArgs = append([]string{cmdPath}, c.Cmd[1:]...)
		}
	}

	return syscall.Exec(cmdPath, cmdArgs, c.Env)
}
