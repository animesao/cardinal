//go:build linux

package container

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func (c *Container) CopyFromContainer(srcPath string, w io.Writer) error {
	cmd, cleanup, err := c.newContainerExecCommand(context.Background(),
		[]string{"tar", "-cf", "-", "-C", "/", strings.TrimPrefix(srcPath, "/")})
	if err != nil {
		return err
	}
	defer cleanup()
	cmd.Stdout = w
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (c *Container) CopyToContainer(dstPath string, r io.Reader) error {
	// If dstPath looks like a file path, extract to its parent so tar can
	// create or overwrite the file rather than treating it as a directory.
	extractDir := dstPath
	if !strings.HasSuffix(dstPath, "/") {
		ext := filepath.Ext(dstPath)
		if ext != "" || strings.Contains(filepath.Base(dstPath), ".") {
			extractDir = filepath.Dir(dstPath)
		}
	}
	if extractDir == "" || extractDir == "." {
		extractDir = "/"
	}

	shCmd := fmt.Sprintf("mkdir -p -- %s && tar -x -C %s", escapePath(extractDir), escapePath(extractDir))
	cmd, cleanup, err := c.newContainerExecCommand(context.Background(), []string{"sh", "-c", shCmd})
	if err != nil {
		return err
	}
	defer cleanup()
	cmd.Stdin = r
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func escapePath(p string) string {
	return "'" + strings.ReplaceAll(p, "'", "'\\''") + "'"
}
