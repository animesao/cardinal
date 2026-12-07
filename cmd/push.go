//go:build linux

package cmd

import (
	"flag"
	"fmt"
	"os"

	"cardinal/internal/image"
)

func Push(args []string) {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	username := fs.String("u", "", "Registry username")
	password := fs.String("p", "", "Registry password")

	mustParse(fs, args, "push")

	freeArgs := fs.Args()
	if len(freeArgs) < 1 {
		fmt.Println("Usage: cardinal push [-u username] [-p password] <image>[:<tag>]")
		fmt.Println("  -u username  Registry username (or saved credentials)")
		fmt.Println("  -p password  Registry password (or saved credentials)")
		exitFunc(1)
	}

	ref := freeArgs[0]

	if err := image.Push(ref, *username, *password); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		exitFunc(1)
	}
}
