//go:build linux

package container

import (
	"bytes"
	"context"
	"fmt"
)

const maxTopOutput = 8 << 20

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		return 0, fmt.Errorf("top output exceeds %d bytes", b.max)
	}
	return b.buf.Write(p)
}

func (c *Container) Top() error {
	out, err := c.TopString("aux")
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

func (c *Container) TopString(psArgs string) (string, error) {
	cmd, cleanup, err := c.newContainerExecCommand(context.Background(), []string{"ps", psArgs})
	if err != nil {
		return "", err
	}
	defer cleanup()
	var out limitedBuffer
	out.max = maxTopOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.buf.String(), nil
}
