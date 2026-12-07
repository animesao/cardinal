//go:build linux

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"cardinal/internal/container"
)

// newBuildExecCommand is the post-namespace helper for Dockerfile RUN. It is
// hidden because it is only invoked by the builder after unshare.
func newBuildExecCommand() *cobra.Command {
	return &cobra.Command{
		Use:                "build-exec",
		Short:              "Execute a Dockerfile RUN command in the build sandbox (internal)",
		Hidden:             true,
		SilenceUsage:       true,
		SilenceErrors:      true,
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		Run: func(c *cobra.Command, args []string) {
			exitFunc(buildExecMain(args))
		},
	}
}

func buildExecMain(args []string) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("usage: cardinal build-exec --root <rootfs> --workdir <dir> -- <command> [args...]")
		return 0
	}
	var root, workdir string
	for len(args) > 0 {
		switch args[0] {
		case "--root":
			if len(args) < 2 {
				fmt.Fprintln(os.Stderr, "build-exec: --root requires a value")
				return 2
			}
			root, args = args[1], args[2:]
		case "--workdir":
			if len(args) < 2 {
				fmt.Fprintln(os.Stderr, "build-exec: --workdir requires a value")
				return 2
			}
			workdir, args = args[1], args[2:]
		case "--":
			args = args[1:]
			goto command
		default:
			fmt.Fprintf(os.Stderr, "build-exec: unknown option %q\n", args[0])
			return 2
		}
	}

command:
	if root == "" || !filepath.IsAbs(root) || len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: cardinal build-exec --root <rootfs> --workdir <dir> -- <command> [args...]")
		return 2
	}
	if workdir == "" {
		workdir = "/"
	}
	if !filepath.IsAbs(workdir) {
		fmt.Fprintln(os.Stderr, "build-exec: working directory must be absolute")
		return 2
	}
	if err := syscall.Chroot(root); err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: chroot: %v\n", err)
		return 1
	}
	if err := syscall.Chdir(workdir); err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: chdir: %v\n", err)
		return 1
	}
	if err := dropAllBuildCapabilities(); err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: drop capabilities: %v\n", err)
		return 1
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: no_new_privs: %v\n", err)
		return 1
	}
	if err := container.ApplyDefaultSeccompProfile(); err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: seccomp: %v\n", err)
		return 1
	}

	binary, err := resolveBuildCommand(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: %v\n", err)
		return 127
	}
	if err := syscall.Exec(binary, args, os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "build-exec: exec %s: %v\n", binary, err)
		return 127
	}
	return 0
}

func resolveBuildCommand(name string) (string, error) {
	if strings.ContainsRune(name, os.PathSeparator) {
		return name, nil
	}
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	for _, dir := range strings.Split(path, ":") {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode().Perm()&0111 != 0 {
			if !filepath.IsAbs(candidate) {
				candidate = "/" + candidate
			}
			return candidate, nil
		}
	}
	return "", fmt.Errorf("command %q not found in PATH", name)
}

func dropAllBuildCapabilities() error {
	if err := unix.Setgroups([]int{}); err != nil && err != unix.EPERM {
		return err
	}
	// Bounding-set drops require CAP_SETPCAP in the effective set. Do them
	// before clearing permitted/effective capabilities with capset.
	for capability := uintptr(0); capability < 64; capability++ {
		err := unix.Prctl(unix.PR_CAPBSET_DROP, capability, 0, 0, 0)
		if err == unix.EINVAL {
			break
		}
		if err != nil {
			return err
		}
	}
	var data [2]unix.CapUserData
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err := unix.Capset(&header, &data[0]); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil && err != unix.EINVAL {
		return err
	}
	return nil
}
