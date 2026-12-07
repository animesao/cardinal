//go:build !linux

package builder

import (
	"fmt"
	"os/exec"
)

func newSandboxedBuildCommand(_, _ string, _ []string, _ []string) (*exec.Cmd, error) {
	return nil, fmt.Errorf("Dockerfile RUN is supported only on Linux")
}
