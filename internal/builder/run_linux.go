//go:build linux

package builder

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// newSandboxedBuildCommand creates a fail-closed sandbox for an untrusted
// Dockerfile RUN step: user, mount, PID, IPC, UTS, and network namespaces,
// followed by chroot, capability drop, no_new_privs, and seccomp in the
// build-exec helper.
func newSandboxedBuildCommand(rootfs, workdir string, command []string, env []string) (*exec.Cmd, error) {
	if len(command) == 0 {
		return nil, fmt.Errorf("empty RUN command")
	}
	rootfs, err := filepath.Abs(rootfs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(rootfs)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("invalid build rootfs %q", rootfs)
	}
	if workdir == "" {
		workdir = "/"
	}
	if !filepath.IsAbs(workdir) {
		return nil, fmt.Errorf("build working directory must be absolute: %q", workdir)
	}
	cleanWorkdir := filepath.Clean(workdir)
	if cleanWorkdir == ".." || strings.HasPrefix(cleanWorkdir, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("build working directory escapes root: %q", workdir)
	}

	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	args := []string{
		"--user", "--map-root-user",
		"--fork", "--kill-child",
		"--pid", "--mount", "--mount-proc", "--ipc", "--uts", "--net",
		"--", self, "build-exec", "--root", rootfs, "--workdir", cleanWorkdir, "--",
	}
	args = append(args, command...)
	cmd := exec.Command("unshare", args...)
	cmd.Dir = "/"
	cmd.Env = env
	return cmd, nil
}
