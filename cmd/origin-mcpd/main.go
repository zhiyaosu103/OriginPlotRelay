package main

import (
	"fmt"
	"os"

	"origin-mcp/internal/daemoncmd"
)

func main() {
	if err := daemoncmd.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
