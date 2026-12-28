// Command mssh is the MSSH client, daemon and MCP server in one binary.
package main

import (
	"os"

	"mssh/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
