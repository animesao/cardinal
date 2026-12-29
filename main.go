//go:build linux

package main

import (
	"os"

	"cardinal/cmd"
	"cardinal/internal/container"
)

func main() {
	if code := container.UsernsOwnershipHelperMain(os.Args); code >= 0 {
		os.Exit(code)
	}
	cmd.Execute()
}
