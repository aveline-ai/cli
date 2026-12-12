// Command aveline is the CLI for Aveline v2 agents.
package main

import (
	"os"

	"github.com/aveline-ai/cli/internal/cmd"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "1.0.0-dev"

func main() {
	os.Exit(cmd.Run(version, os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}
