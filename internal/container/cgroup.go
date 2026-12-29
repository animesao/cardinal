//go:build linux

package container

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"cardinal/internal/log"
)

const (
	cgroupRoot         = "/sys/fs/cgroup"
	cardinalCgroup     = "cardinal"
	cpuPeriod          = 100000
	defaultPIDsLimit   = 512
	cgroupVerifyWindow = 2 * time.Second
)

func cgroupV2Enabled() bool {
	_, err := os.Stat(filepath.Join(cgroupRoot, "cgroup.controllers"))
	return err == nil
}

func enableCgroupController(ctrl string) error {
	controllersPath := filepath.Join(cgroupRoot, "cgroup.controllers")
	data, err := os.ReadFile(controllersPath)
	if err != nil {
		return err
	}
	found := false
	for _, item := range strings.Fields(string(data)) {
		if item == ctrl {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("controller %s not available on this system", ctrl)
	}

	subPath := filepath.Join(cgroupRoot, "cgroup.subtree_control")
	data, err = os.ReadFile(subPath)
	if err != nil {
		return err
	}
	for _, item := range strings.Fields(string(data)) {
		if item == ctrl {
			return nil
		}
	}
	if err := os.WriteFile(subPath, []byte("+"+ctrl+"\n"), 0644); err != nil {
		return fmt.Errorf("enable %s controller: %w", ctrl, err)
	}
	return nil
}

func enableCardinalController(basePath, ctrl string) error {
	subPath := filepath.Join(basePath, "cgroup.subtree_control")
	data, err := os.ReadFile(subPath)
	if err != nil {
		return err
	}
	for _, item := range strings.Fields(string(data)) {
		if item == ctrl {
			return nil
		}
	}
	if err := os.WriteFile(subPath, []byte("+"+ctrl+"\n"), 0644); err != nil {
		return fmt.Errorf("enable %s controller: %w", ctrl, err)
	}
	return nil
}

func setupContainerCgroup(id string, pid int, memoryLimit int64, cpuCount float64) (string, error) {
	if IsRootless() {
		parent, err := prepareRootlessCgroup(memoryLimit, cpuCount)
		if err != nil {
			return "", err
		}
		return setupRootlessContainerCgroup(parent, id, pid, memoryLimit, cpuCount)
	}
	if !cgroupV2Enabled() {
		return "", fmt.Errorf("cgroup v2 is required for fail-closed resource limits")
	}
	if pid <= 0 {
		return "", fmt.Errorf("invalid container PID %d", pid)
	}
	basePath := filepath.Join(cgroupRoot, cardinalCgroup)
	if err := os.MkdirAll(basePath, 0755); err != nil {
		return "", fmt.Errorf("cgroup base: %w", err)
	}

	required := []string{"pids"}
	if memoryLimit > 0 {
		required = append(required, "memory")
	}
	if cpuCount > 0 {
		required = append(required, "cpu")
	}
	for _, ctrl := range required {
		if err := enableCgroupController(ctrl); err != nil {
			return "", fmt.Errorf("enable required cgroup controller %s: %w", ctrl, err)
		}
		if err := enableCardinalController(basePath, ctrl); err != nil {
			return "", fmt.Errorf("enable required cardinal controller %s: %w", ctrl, err)
		}
	}
	// io is accounting-only; failure does not weaken a requested limit.
	if err := enableCgroupController("io"); err == nil {
		_ = enableCardinalController(basePath, "io")
	}

	cPath := filepath.Join(basePath, id)
	if err := os.MkdirAll(cPath, 0755); err != nil {
		return "", fmt.Errorf("cgroup dir: %w", err)
	}
	fail := func(err error) (string, error) {
		_ = os.RemoveAll(cPath)
		return "", err
	}

	if err := configureContainerCgroupLeaf(cPath, pid, memoryLimit, cpuCount); err != nil {
		return fail(err)
	}
	return cPath, nil
}

// configureContainerCgroupLeaf writes and verifies the requested limits and
// attaches pid. It is shared by rootful and rootless cgroup setup.
func configureContainerCgroupLeaf(cPath string, pid int, memoryLimit int64, cpuCount float64) error {
	if memoryLimit > 0 {
		value := strconv.FormatInt(memoryLimit, 10)
		if err := writeAndVerifyCgroup(filepath.Join(cPath, "memory.max"), value); err != nil {
			return fmt.Errorf("set memory.max: %w", err)
		}
	}
	if cpuCount > 0 {
		quota := int64(cpuCount * float64(cpuPeriod))
		if quota < 1 {
			quota = 1
		}
		value := fmt.Sprintf("%d %d", quota, cpuPeriod)
		if err := writeAndVerifyCgroup(filepath.Join(cPath, "cpu.max"), value); err != nil {
			return fmt.Errorf("set cpu.max: %w", err)
		}
	}
	if err := writeAndVerifyCgroup(filepath.Join(cPath, "pids.max"), strconv.Itoa(defaultPIDsLimit)); err != nil {
		return fmt.Errorf("set pids.max: %w", err)
	}
	pidStr := strconv.Itoa(pid)
	if err := os.WriteFile(filepath.Join(cPath, "cgroup.procs"), []byte(pidStr), 0644); err != nil {
		return fmt.Errorf("set cgroup.procs: %w", err)
	}
	if err := verifyCgroupContainsPID(cPath, pid); err != nil {
		return err
	}
	return nil
}

func writeAndVerifyCgroup(path, expected string) error {
	if err := os.WriteFile(path, []byte(expected), 0644); err != nil {
		return err
	}
	deadline := time.Now().Add(cgroupVerifyWindow)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) == expected {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return fmt.Errorf("verification failed for %s: got %q, want %q", path, strings.TrimSpace(string(data)), expected)
}

func verifyCgroupContainsPID(cPath string, pid int) error {
	deadline := time.Now().Add(cgroupVerifyWindow)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(filepath.Join(cPath, "cgroup.procs"))
		if err == nil {
			for _, field := range strings.Fields(string(data)) {
				if field == strconv.Itoa(pid) {
					return nil
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("container PID %d was not attached to cgroup %s", pid, cPath)
}

func cleanupContainerCgroup(id, cgroupPath string) {
	if cgroupPath == "" {
		return
	}
	// Kill anything still accounted to the container cgroup. Stale state (a
	// recorded PID that no longer matches the real process tree) can otherwise
	// leave live processes behind after rm/stop, and a non-empty cgroup cannot
	// be removed on cgroup v2.
	killCgroupProcs(cgroupPath)
	// Move any survivors back to the parent cgroup so their accounting is not
	// lost if something unexpected still lives there.
	if b, err := os.ReadFile(filepath.Join(cgroupPath, "cgroup.procs")); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		parentProcs := filepath.Join(filepath.Dir(cgroupPath), "cgroup.procs")
		if err := os.WriteFile(parentProcs, b, 0644); err != nil {
			log.Warn("restore cgroup processes: %v", err)
		}
	}
	if err := os.RemoveAll(cgroupPath); err != nil {
		log.Warn("remove cgroup %s: %v", id, err)
	}
}

// killCgroupProcs force-kills every process still accounted to a container
// cgroup and waits until the cgroup drains (bounded).
func killCgroupProcs(cgroupPath string) {
	procsPath := filepath.Join(cgroupPath, "cgroup.procs")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(procsPath)
		if err != nil {
			return
		}
		left := strings.Fields(string(b))
		if len(left) == 0 {
			return
		}
		for _, f := range left {
			if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
				if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
					log.Warn("kill cgroup process %d: %v", pid, err)
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}
