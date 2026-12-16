// Package buildinfo reports the version metadata stamped into the binary at build time.
package buildinfo

import (
	"fmt"
	"runtime"
)

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// Summary renders the build metadata as a single line.
func Summary() string {
	return fmt.Sprintf("tracecheck %s (commit %s, built %s)", Version, Commit, Date)
}

// GoVersion reports the toolchain and platform the binary was compiled for.
func GoVersion() string {
	return runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH
}
