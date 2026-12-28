// Command mcp-ssh is an alias for mssh, used where the name "mssh" is
// already taken by another program on the target system (Q149).
package main

import (
	"os"

	"mssh/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
