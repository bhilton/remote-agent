package acceptance

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// agentPackage is the import path of the agent's main package.
const agentPackage = "github.com/bhilton/remote-agent/cmd/remote-agent"

// helperPackage is the import path of the program that cases ask agents to
// run.
const helperPackage = "github.com/bhilton/remote-agent/acceptance/testprog"

// agentBinary is the path of the agent built for this run.
var agentBinary string

// helperBinary is the path of the program built for agents to run.
var helperBinary string

func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

// runSuite builds the agent once, runs the cases and removes the build. It is
// separate from TestMain so that the deferred cleanup runs before os.Exit.
func runSuite(m *testing.M) int {
	dir, err := os.MkdirTemp("", "remote-agent-acceptance-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "acceptance:", err)
		return 1
	}
	defer os.RemoveAll(dir)

	agentBinary = filepath.Join(dir, "remote-agent")
	helperBinary = filepath.Join(dir, "testprog")
	if runtime.GOOS == "windows" {
		agentBinary += ".exe"
		helperBinary += ".exe"
	}
	if err := build(agentBinary, agentPackage); err != nil {
		fmt.Fprintln(os.Stderr, "acceptance: building the agent:", err)
		return 1
	}
	if err := build(helperBinary, helperPackage); err != nil {
		fmt.Fprintln(os.Stderr, "acceptance: building the helper program:", err)
		return 1
	}
	return m.Run()
}

// build builds a program for the machine the suite runs on, the same way a
// release is built: without cgo (ADR 0011).
func build(output, pkg string) error {
	build := exec.Command("go", "build", "-o", output, pkg)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	build.Stdout = os.Stderr
	build.Stderr = os.Stderr
	return build.Run()
}
