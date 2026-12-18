package main

import (
	"os"

	"github.com/flotilla-paas/flotilla-core/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
