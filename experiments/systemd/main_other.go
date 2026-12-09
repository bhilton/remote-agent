//go:build !linux

package main

import (
	"fmt"
	"os"
)

// The experiment measures systemd, so it runs on Linux only. This file
// keeps the package buildable for every target, and with it the tests of
// the parts that do not depend on the operating system.
func main() {
	fmt.Fprintln(os.Stderr, "systemd experiment: runs on Linux only")
	os.Exit(2)
}
