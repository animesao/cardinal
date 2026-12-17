//go:build linux

package container

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"syscall"

	"cardinal/internal/state"
)

// lockContainerState serializes state-file comparisons and replacements across
// processes. The lock is advisory; every writer must use this helper.
func lockContainerState(id string) (*os.File, error) {
	if err := os.MkdirAll(state.ContainersDir(), 0700); err != nil {
		return nil, fmt.Errorf("create container state directory: %w", err)
	}
	if err := os.Chmod(state.ContainersDir(), 0700); err != nil {
		return nil, fmt.Errorf("secure container state directory: %w", err)
	}
	path := state.ContainerPath(id) + ".lock"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open container state lock: %w", err)
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("secure container state lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock container state: %w", err)
	}
	return f, nil
}

func unlockContainerState(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func containerStateHash(c *Container) (string, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("marshal container state: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func readContainerState(path string) (*Container, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Container
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	hash, err := containerStateHash(&c)
	if err != nil {
		return nil, err
	}
	c.stateHash = hash
	return &c, nil
}
