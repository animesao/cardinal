//go:build linux

package container

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"

	"github.com/creack/pty"
)

// Exec runs a command in the container.
func (c *Container) Exec(cmd []string) error {
	return c.ExecOpts(cmd, true, false)
}

func (c *Container) ExecOpts(cmd []string, interactive, tty bool) error {
	return c.ExecOptsIO(cmd, interactive, tty, os.Stdin, os.Stdout, os.Stderr)
}

// ExecOptsIO runs a command in the container with caller-supplied I/O. Every
// command enters all container namespaces and passes through the read-only
// helper, which applies the host-owned policy before exec.
func (c *Container) ExecOptsIO(cmd []string, interactive, tty bool, stdin io.Reader, stdout, stderr io.Writer) (err error) {
	defer func() {
		LogAuditEvent(AuditEventExec, c.ID, c.Name, err == nil, &AuditDetails{Command: append([]string(nil), cmd...)}, err)
	}()
	if len(cmd) == 0 {
		return os.ErrInvalid
	}
	ecmd, cleanup, err := c.newContainerExecCommand(context.Background(), cmd)
	if err != nil {
		return err
	}
	defer cleanup()

	if interactive && tty {
		ptmx, err := pty.Start(ecmd)
		if err != nil {
			return err
		}
		defer ptmx.Close() //nolint:errcheck

		done := make(chan struct{}, 2)
		if stdin != nil {
			go func() { _, _ = io.Copy(ptmx, stdin); done <- struct{}{} }()
		} else {
			done <- struct{}{}
		}
		if stdout != nil {
			go func() { _, _ = io.Copy(stdout, ptmx); done <- struct{}{} }()
		} else {
			done <- struct{}{}
		}

		<-done
		<-done
		return ecmd.Wait()
	}

	if interactive && stdin != nil {
		ecmd.Stdin = stdin
	}
	if stdout != nil {
		ecmd.Stdout = stdout
	}
	if stderr != nil {
		ecmd.Stderr = stderr
	}
	return ecmd.Run()
}

// newContainerExecCommand creates an nsenter command with a host-owned exec
// profile inherited as fd 3. The returned cleanup must be called after Wait.
func (c *Container) newContainerExecCommand(ctx context.Context, command []string) (*exec.Cmd, func(), error) {
	if err := c.validateNamespaceTarget(); err != nil {
		return nil, nil, err
	}
	if len(command) == 0 {
		return nil, nil, os.ErrInvalid
	}
	if err := c.ensureExecHelper(); err != nil {
		return nil, nil, err
	}
	profile, err := newExecProfileFile(c)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = profile.Close() }

	inner := []string{"exec-helper", "--profile-fd", strconv.Itoa(ExecProfileFD), "--"}
	inner = append(inner, command...)
	args := []string{
		"-t", strconv.Itoa(c.PID),
		"-m", "-p", "-i", "-n", "-r",
		"--", ExecHelperPath,
	}
	args = append(args, inner...)

	cmd := exec.CommandContext(ctx, "nsenter", args...)
	// Never inherit daemon credentials such as CARDINAL_TOKEN or backup keys.
	cmd.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root",
		"TERM=xterm",
	}
	cmd.ExtraFiles = []*os.File{profile}
	return cmd, cleanup, nil
}

func validateContainerCommand(command []string) error {
	if len(command) == 0 {
		return fmt.Errorf("empty container command")
	}
	return nil
}
