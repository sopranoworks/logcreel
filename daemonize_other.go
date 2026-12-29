//go:build !linux && !darwin

package main

import (
	"fmt"
	"io"
)

const daemonUnsupported = "logcreel: --daemon is supported on Linux and macOS only"

// reportReady has nothing to report to: start --daemon does not run here.
func reportReady(getenv func(string) string, line string) {}

// startDetached is refused outside Linux and macOS (§14.1).
func startDetached(configFlag string, getenv func(string) string, stderr io.Writer) int {
	fmt.Fprintln(stderr, daemonUnsupported)
	return 2
}

// stopCommand is refused outside Linux and macOS (§14.1).
func stopCommand(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, daemonUnsupported)
	return 2
}
