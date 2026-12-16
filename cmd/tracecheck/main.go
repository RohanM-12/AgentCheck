package main

import (
	"fmt"
	"os"

	"github.com/RohanM-12/AgentCheck/internal/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "tracecheck:", err)
		os.Exit(1)
	}
}
