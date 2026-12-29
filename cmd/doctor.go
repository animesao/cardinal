//go:build linux

package cmd

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"cardinal/internal/container"
	"cardinal/internal/state"
)

type diagnosticStatus string

const (
	diagnosticOK   diagnosticStatus = "OK"
	diagnosticWarn diagnosticStatus = "WARN"
	diagnosticFail diagnosticStatus = "FAIL"
)

type diagnostic struct {
	name   string
	status diagnosticStatus
	detail string
}

// Doctor performs read-only host and cardinal runtime checks. It never installs
// packages, changes system configuration, or starts/stops containers.
func Doctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	strict := fs.Bool("strict", false, "Treat warnings as failures")
	mustParse(fs, args, "doctor")
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "Usage: cardinal doctor [--strict]")
		exitFunc(1)
	}

	checks := collectDiagnostics()
	printDiagnostics("cardinal doctor", checks)
	if diagnosticsFailed(checks, *strict) {
		exitFunc(1)
	}
}

// Security runs the security-focused subset of the read-only diagnostics.
func Security(args []string) {
	if len(args) == 0 || args[0] == "check" {
		remaining := args
		if len(remaining) > 0 {
			remaining = remaining[1:]
		}
		fs := flag.NewFlagSet("security check", flag.ContinueOnError)
		strict := fs.Bool("strict", false, "Treat warnings as failures")
		mustParse(fs, remaining, "security check")
		checks := collectDiagnostics()
		securityChecks := make([]diagnostic, 0, len(checks))
		for _, check := range checks {
			switch check.name {
			case "platform", "user", "container user namespace", "data directory", "API exposure":
				securityChecks = append(securityChecks, check)
			default:
				if strings.HasPrefix(check.name, "rootless") {
					securityChecks = append(securityChecks, check)
				}
			}
		}
		printDiagnostics("cardinal security check", securityChecks)
		if diagnosticsFailed(securityChecks, *strict) {
			exitFunc(1)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "Usage: cardinal security check [--strict]")
	exitFunc(1)
}

func collectDiagnostics() []diagnostic {
	checks := []diagnostic{
		{name: "platform", status: diagnosticOK, detail: "Linux runtime"},
		{name: "user", status: diagnosticOK, detail: fmt.Sprintf("uid=%d", os.Getuid())},
	}
	if os.Getuid() == 0 {
		checks[1] = diagnostic{name: "user", status: diagnosticWarn, detail: "running as root; prefer a dedicated rootless account"}
	}
	checks = append(checks, checkContainerUserNamespace())

	checks = append(checks, checkDataDirectory()...)
	checks = append(checks, checkRequiredCommands()...)
	checks = append(checks, checkKernelFeatures()...)
	checks = append(checks, checkDiskLimits()...)
	checks = append(checks, checkRootless()...)
	checks = append(checks, checkStorageDrivers()...)
	checks = append(checks, checkAPIConfiguration()...)
	return checks
}

// checkContainerUserNamespace reports the actual container identity model.
// Rootless starts now create a user namespace and verify UID/GID maps (R1),
// but rootful containers still run as host UID 0 without a user namespace.
func checkContainerUserNamespace() diagnostic {
	if container.IsRootless() {
		return diagnostic{
			name:   "container user namespace",
			status: diagnosticWarn,
			detail: "rootless starts map container root to the invoking host user, not host UID 0, and require --user UID:GID to be covered by subordinate IDs; user namespaces (R1), delegated cgroups v2 (R4), init mounts (T-17) and ownership translation (R2, Linux verification pending) are implemented; storage and networking are still pending (R3/R5)",
		}
	}
	return diagnostic{
		name:   "container user namespace",
		status: diagnosticWarn,
		detail: "not enabled: containers without --user run as host UID 0; use --user UID:GID where supported",
	}
}

func checkStorageDrivers() []diagnostic {
	driver, detail := container.DetectStorageDriver()
	status := diagnosticOK
	if driver == container.DriverVFS {
		status = diagnosticWarn
		detail += "; CoW unavailable, containers will use slower vfs copy"
	}
	if _, err := exec.LookPath("cp"); err != nil {
		return []diagnostic{{name: "storage driver", status: diagnosticFail, detail: "cp not found, vfs fallback unavailable"}}
	}
	checks := []diagnostic{{name: "storage driver", status: status, detail: fmt.Sprintf("%s (%s)", driver, detail)}}
	if container.IsRootless() {
		checks = append(checks, diagnostic{name: "helper mount", status: diagnosticWarn, detail: "privileged sudo helper is never invoked in rootless mode; fuse-overlayfs/vfs only"})
	} else if container.HelperAvailable() {
		checks = append(checks, diagnostic{name: "helper mount", status: diagnosticOK, detail: "sudo available for privileged overlay mount"})
	} else {
		checks = append(checks, diagnostic{name: "helper mount", status: diagnosticWarn, detail: "sudo not found, helper mount unavailable"})
	}
	return checks
}

func checkDataDirectory() []diagnostic {
	dir := state.DataDir()
	info, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return []diagnostic{{name: "data directory", status: diagnosticWarn, detail: fmt.Sprintf("%s does not exist yet; it will be created on first use", dir)}}
	}
	if err != nil {
		return []diagnostic{{name: "data directory", status: diagnosticFail, detail: fmt.Sprintf("cannot inspect %s: %v", dir, err)}}
	}
	if !info.IsDir() {
		return []diagnostic{{name: "data directory", status: diagnosticFail, detail: fmt.Sprintf("%s is not a directory", dir)}}
	}
	mode := info.Mode().Perm()
	if mode&0077 != 0 {
		return []diagnostic{{name: "data directory", status: diagnosticFail, detail: fmt.Sprintf("%s is mode %04o; expected owner-only permissions", dir, mode)}}
	}
	return []diagnostic{{name: "data directory", status: diagnosticOK, detail: fmt.Sprintf("%s mode %04o", dir, mode)}}
}

func checkRequiredCommands() []diagnostic {
	commands := []string{"unshare", "nsenter", "mount", "umount", "ip", "pgrep"}
	checks := make([]diagnostic, 0, len(commands))
	for _, name := range commands {
		path, err := exec.LookPath(name)
		if err != nil {
			checks = append(checks, diagnostic{name: "command " + name, status: diagnosticFail, detail: "not found in PATH"})
			continue
		}
		checks = append(checks, diagnostic{name: "command " + name, status: diagnosticOK, detail: path})
	}
	if _, err := exec.LookPath("iptables"); err != nil {
		checks = append(checks, diagnostic{name: "command iptables", status: diagnosticWarn, detail: "not found; bridge port forwarding may be unavailable"})
	} else {
		checks = append(checks, diagnostic{name: "command iptables", status: diagnosticOK, detail: "available"})
	}
	return checks
}

func checkKernelFeatures() []diagnostic {
	checks := make([]diagnostic, 0, 3)
	if _, err := os.Stat("/proc/self/ns/user"); err != nil {
		checks = append(checks, diagnostic{name: "user namespaces", status: diagnosticFail, detail: err.Error()})
	} else {
		checks = append(checks, diagnostic{name: "user namespaces", status: diagnosticOK, detail: "available"})
	}
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err != nil {
		checks = append(checks, diagnostic{name: "cgroups", status: diagnosticWarn, detail: "cgroups v2 controller file not found; resource limits may be unavailable"})
	} else {
		checks = append(checks, diagnostic{name: "cgroups", status: diagnosticOK, detail: "cgroups v2 detected"})
	}
	if _, err := os.Stat("/proc/filesystems"); err != nil {
		checks = append(checks, diagnostic{name: "overlayfs", status: diagnosticWarn, detail: "cannot inspect supported filesystems"})
	} else {
		data, readErr := os.ReadFile("/proc/filesystems")
		if readErr != nil || !strings.Contains(string(data), "overlay") {
			checks = append(checks, diagnostic{name: "overlayfs", status: diagnosticWarn, detail: "overlay filesystem was not advertised by the kernel"})
		} else {
			checks = append(checks, diagnostic{name: "overlayfs", status: diagnosticOK, detail: "available"})
		}
	}
	return checks
}

func checkDiskLimits() []diagnostic {
	if container.LoopDevicesAvailable() {
		return []diagnostic{{name: "disk limits", status: diagnosticOK, detail: "loop devices available"}}
	}
	return []diagnostic{{name: "disk limits", status: diagnosticWarn, detail: "no /dev/loop* devices; containers start without a disk quota (CARDINAL_STRICT_DISK_LIMIT=1 makes that fail)"}}
}

func checkRootless() []diagnostic {
	if !container.IsRootless() {
		return []diagnostic{{name: "rootless prerequisites", status: diagnosticWarn, detail: "not checked because cardinal is running as root"}}
	}
	warnings, status, detail := container.RootlessPrereqsWithProbe()
	checks := make([]diagnostic, 0, len(warnings)+2)
	switch status {
	case container.RootlessMappingVerified:
		checks = append(checks, diagnostic{name: "rootless user namespace", status: diagnosticOK, detail: "mapping verified: " + detail})
	case container.RootlessMappingUnsupported:
		checks = append(checks, diagnostic{name: "rootless user namespace", status: diagnosticFail, detail: "user namespaces unsupported: " + detail})
	case container.RootlessMappingPolicyDisabled:
		checks = append(checks, diagnostic{name: "rootless user namespace", status: diagnosticFail, detail: "unprivileged user namespaces disabled by system policy: " + detail})
	case container.RootlessMappingHelperMissing:
		checks = append(checks, diagnostic{name: "rootless user namespace", status: diagnosticFail, detail: "mapping helper missing: " + detail})
	case container.RootlessMappingSubordinateMiss:
		checks = append(checks, diagnostic{name: "rootless user namespace", status: diagnosticFail, detail: "subordinate IDs unavailable: " + detail})
	default:
		checks = append(checks, diagnostic{name: "rootless user namespace", status: diagnosticFail, detail: "mapping rejected: " + detail})
	}
	checks = append(checks, checkRootlessCgroup())
	for _, warning := range warnings {
		checks = append(checks, diagnostic{name: "rootless prerequisite", status: diagnosticWarn, detail: warning})
	}
	return checks
}

func checkRootlessCgroup() diagnostic {
	status, detail := container.ProbeRootlessCgroupDelegation()
	switch status {
	case container.RootlessCgroupAvailable:
		return diagnostic{name: "rootless cgroup delegation", status: diagnosticOK, detail: detail}
	case container.RootlessCgroupUnsupported:
		return diagnostic{name: "rootless cgroup delegation", status: diagnosticFail, detail: "cgroup v2 unavailable: " + detail}
	case container.RootlessCgroupNotDelegated:
		return diagnostic{name: "rootless cgroup delegation", status: diagnosticFail, detail: "not delegated: " + detail}
	case container.RootlessCgroupNoControllers:
		return diagnostic{name: "rootless cgroup delegation", status: diagnosticFail, detail: "required controllers unavailable: " + detail}
	case container.RootlessCgroupBlocked:
		return diagnostic{name: "rootless cgroup delegation", status: diagnosticFail, detail: "delegated cgroup blocked: " + detail}
	default:
		return diagnostic{name: "rootless cgroup delegation", status: diagnosticFail, detail: detail}
	}
}

func checkAPIConfiguration() []diagnostic {
	hostOverride := strings.TrimSpace(os.Getenv("CARDINAL_HOST"))
	if hostOverride == "" {
		return []diagnostic{{name: "API exposure", status: diagnosticOK, detail: "localhost-only default or no CARDINAL_HOST override"}}
	}
	host, _, err := parseHost(hostOverride)
	if err != nil {
		return []diagnostic{{name: "API exposure", status: diagnosticFail, detail: fmt.Sprintf("invalid CARDINAL_HOST=%q: %v", hostOverride, err)}}
	}
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return []diagnostic{{name: "API exposure", status: diagnosticOK, detail: fmt.Sprintf("localhost bind configured via CARDINAL_HOST=%q", hostOverride)}}
	}
	if strings.TrimSpace(os.Getenv("CARDINAL_TOKEN")) == "" {
		return []diagnostic{{name: "API exposure", status: diagnosticFail, detail: fmt.Sprintf("CARDINAL_HOST=%q is configured without CARDINAL_TOKEN", hostOverride)}}
	}
	return []diagnostic{{name: "API exposure", status: diagnosticOK, detail: "external host has CARDINAL_TOKEN configured"}}
}

func printDiagnostics(title string, checks []diagnostic) {
	fmt.Println(title)
	for _, check := range checks {
		fmt.Printf("  %-26s %-4s %s\n", check.name, check.status, check.detail)
	}
}

func diagnosticsFailed(checks []diagnostic, strict bool) bool {
	for _, check := range checks {
		if check.status == diagnosticFail || (strict && check.status == diagnosticWarn) {
			return true
		}
	}
	return false
}
