package main

import (
	"os"

	"eucli-factorio-agent/internal/mcp"
)

func main() {
	os.Exit(mcp.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
