// Command dfs-cli is the PR1 Go migration candidate. It is invoked by absolute path
// outside the repository under test; it does not install itself on PATH.
package main

import (
	"os"

	"github.com/ROM4n2/defensive-cli/go/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr))
}
