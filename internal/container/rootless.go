//go:build linux

package container

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"cardinal/internal/network"
	"cardinal/internal/userns"
)

// IsRootless returns true if cardinal is running without root privileges
func IsRootless() bool {
	return os.Geteuid() != 0
}

// rootlessMappingError converts a mapping probe status into an actionable
// diagnostic message. An empty string means the mapping was verified.
func rootlessMappingError(status RootlessMappingStatus, detail string) string {
	switch status {
	case RootlessMappingVerified, RootlessMappingNotRootless:
		return ""
	case RootlessMappingUnsupported:
		return "user namespaces are unavailable: " + detail
	case RootlessMappingPolicyDisabled:
		return "unprivileged user namespaces are disabled by system policy: " + detail
	case RootlessMappingHelperMissing:
		return "mapping helper missing: " + detail
	case RootlessMappingSubordinateMiss:
		return "subordinate IDs unavailable: " + detail
	default:
		return "user namespace mapping rejected: " + detail
	}
}

// RootlessPrereqsWithProbe reports non-mapping rootless warnings plus the
// result of a real user namespace mapping probe. Diagnostics use the status
// to distinguish unsupported kernels, system policy, missing helpers,
// missing subordinate IDs and rejected mappings.
func RootlessPrereqsWithProbe() (warnings []string, status RootlessMappingStatus, detail string) {
	status, detail = ProbeRootlessMapping()
	if !IsRootless() {
		return warnings, status, detail
	}
	if _, err := exec.LookPath("fuse-overlayfs"); err != nil {
		warnings = append(warnings, "fuse-overlayfs not found: rootless storage still needs R3 driver selection; vfs copy is used")
	}
	if RootlessNetworkBackend() == "" {
		warnings = append(warnings, "no rootless network backend found (slirp4netns or pasta): rootless networking is not implemented yet (R5); use --network host/none")
	}
	return warnings, status, detail
}

// CheckRootlessPrereqs checks if rootless mode can work on this system.
// Returns a list of warnings (non-fatal) and errors (fatal). The mapping check
// is a real probe, not a presence check.
func CheckRootlessPrereqs() ([]string, []string) {
	warnings, status, detail := RootlessPrereqsWithProbe()
	var errors []string
	if msg := rootlessMappingError(status, detail); msg != "" {
		errors = append(errors, msg)
	}
	if cgStatus, cgDetail := ProbeRootlessCgroupDelegation(); cgStatus != RootlessCgroupNotRootless && cgStatus != RootlessCgroupAvailable {
		errors = append(errors, "rootless cgroup delegation ("+string(cgStatus)+"): "+cgDetail)
	}
	return warnings, errors
}

// RootlessOverlaySupported returns true if rootless overlayfs is available
func RootlessOverlaySupported() bool {
	_, err := exec.LookPath("fuse-overlayfs")
	return err == nil
}

// RootlessNetworkBackend reports the available userspace network backend:
// "slirp4netns" (fully wired), "pasta" (detected; exec wiring is a follow-up),
// or "" when neither is installed.
func RootlessNetworkBackend() string {
	if _, err := exec.LookPath("slirp4netns"); err == nil {
		return "slirp4netns"
	}
	if _, err := exec.LookPath("pasta"); err == nil {
		return "pasta"
	}
	return ""
}

// RootlessNetworkSupported returns true if rootless networking is available
func RootlessNetworkSupported() bool {
	return RootlessNetworkBackend() != ""
}

// MountRootlessOverlay mounts an overlay filesystem using fuse-overlayfs
func MountRootlessOverlay(lower, upper, work, merged string) error {
	os.MkdirAll(merged, 0755)
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", lower, upper, work)
	cmd := exec.Command("fuse-overlayfs", "-o", opts, merged)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("fuse-overlayfs: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// SetupRootlessNetwork sets up networking via the detected backend.
// slirp4netns is fully wired; pasta is detected but its attach is not wired
// yet, so it fails with an actionable message instead of a bare "not found".
func SetupRootlessNetwork(pid int, containerID string) (string, error) {
	switch RootlessNetworkBackend() {
	case "slirp4netns":
	case "pasta":
		return "", fmt.Errorf("pasta backend detected but not wired yet: install slirp4netns (apt install slirp4netns) or use --network host/none")
	default:
		return "", fmt.Errorf("no rootless network backend (need slirp4netns or pasta): apt install slirp4netns, or use --network host/none")
	}

	// slirp4netns creates a tap device in the container's netns
	// and provides NAT to the outside world
	cmd := exec.Command("slirp4netns", "--configure",
		"--mtu", "65520",
		"-c", // configure the tap interface inside the namespace
		strconv.Itoa(pid),
		"tap0",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("slirp4netns: %s: %w", strings.TrimSpace(string(out)), err)
	}

	ip, err := network.AllocateIP()
	if err != nil {
		return "10.0.2.100", nil
	}
	return ip, nil
}

// RootlessPortForward sets up port forwarding using rootlesskit port driver
// For now, we use socat as a simple forwarding mechanism
// Returns the PIDs of spawned processes for later cleanup.
func RootlessPortForward(hostPort, containerPort int, protocol, containerIP string) ([]int, error) {
	// Try rootlesskit first, fall back to socat
	if _, err := exec.LookPath("rootlesskit"); err == nil {
		cmd := exec.Command("rootlessctl", "add-ports",
			fmt.Sprintf("127.0.0.1:%d/%s", hostPort, strings.ToUpper(protocol)),
			fmt.Sprintf("%s:%d", containerIP, containerPort))
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("rootlesskit port: %s: %w", strings.TrimSpace(string(out)), err)
		}
		return nil, nil
	}

	// Fallback to socat
	if _, err := exec.LookPath("socat"); err == nil {
		proto := strings.ToUpper(protocol)
		cmd := exec.Command("socat",
			fmt.Sprintf("%s-LISTEN:%d,reuseaddr,fork", proto, hostPort),
			fmt.Sprintf("%s:%s:%d", proto, containerIP, containerPort))
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("socat start: %w", err)
		}
		return []int{cmd.Process.Pid}, nil
	}

	return nil, fmt.Errorf("no port forwarding available (install rootlesskit or socat)")
}

// CleanupRootlessPorts kills only forwarding processes that match the
// container's configured endpoints. PIDs are persisted in state and may be
// stale after a reboot or PID reuse, so a generic PID-only kill is unsafe.
func CleanupRootlessPorts(pids []int, ports []PortMap) {
	for _, pid := range pids {
		if pid <= 0 {
			continue
		}
		cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			continue
		}
		command := strings.ReplaceAll(string(cmdline), "\x00", " ")
		if !strings.Contains(command, "socat") && !strings.Contains(command, "rootlesskit") {
			continue
		}
		matchesPort := false
		for _, port := range ports {
			if strings.Contains(command, fmt.Sprintf("LISTEN:%d", port.HostPort)) && strings.Contains(command, fmt.Sprintf(":%d", port.ContainerPort)) {
				matchesPort = true
				break
			}
		}
		if !matchesPort {
			continue
		}
		_ = exec.Command("kill", strconv.Itoa(pid)).Run()
	}
}

// PrintRootlessInfo prints information about rootless mode
func PrintRootlessInfo() {
	fmt.Println("Running in rootless mode")
	warnings, errors := CheckRootlessPrereqs()

	if len(errors) > 0 {
		fmt.Println("Required dependencies missing:")
		for _, e := range errors {
			fmt.Printf("  ERROR: %s\n", e)
		}
	}

	if len(warnings) > 0 {
		fmt.Println("Optional dependencies missing:")
		for _, w := range warnings {
			fmt.Printf("  WARN: %s\n", w)
		}
	}
}

// GetRootlessUIDMappings returns the validated UID/GID mappings for rootless
// containers in kernel map format. Empty strings mean no valid plan exists.
func GetRootlessUIDMappings() (uidMap, gidMap string) {
	plan, err := loadRootlessMappingPlan()
	if err != nil {
		return "", ""
	}
	return userns.Format(plan.UID), userns.Format(plan.GID)
}
