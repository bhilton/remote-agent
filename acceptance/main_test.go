//go:build !acceptance_bundle

package acceptance

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// helperPackage is the import path of the program that cases ask agents to
// run.
const helperPackage = "github.com/bhilton/remote-agent/acceptance/testprog"

func (c *releaseCandidate) register(fs *flag.FlagSet) {
	// An explicitly empty flag must not select the development build.
	for name, target := range map[string]*string{
		"candidate-agent":   &c.agent,
		"candidate-wheel":   &c.wheel,
		"candidate-version": &c.version,
	} {
		fs.Func(name, "release qualification only", func(value string) error {
			c.enabled = true
			*target = value
			return nil
		})
	}
}

func (c releaseCandidate) validate() error {
	if !c.enabled {
		return nil
	}
	if !filepath.IsAbs(c.agent) || !filepath.IsAbs(c.wheel) || strings.TrimSpace(c.version) == "" {
		return fmt.Errorf("qualification requires absolute -candidate-agent and -candidate-wheel paths and -candidate-version")
	}
	for _, path := range []string{c.agent, c.wheel} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("candidate %q is not a regular file", path)
		}
	}
	return nil
}

func TestMain(m *testing.M) {
	candidate.register(flag.CommandLine)
	flag.Parse()
	os.Exit(runSuite(m))
}

// runSuite prepares the programs and removes any local builds. It is
// separate from TestMain so that the deferred cleanup runs before os.Exit.
func runSuite(m *testing.M) int {
	if err := candidate.validate(); err != nil {
		fmt.Fprintln(os.Stderr, "acceptance:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "remote-agent-acceptance-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "acceptance:", err)
		return 1
	}
	defer os.RemoveAll(dir)

	setPrograms(dir)
	if candidate.enabled {
		agentBinary = candidate.agent
	} else if err := build(agentBinary, agentPackage); err != nil {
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
func build(output, pkg string, flags ...string) error {
	args := append([]string{"build", "-o", output}, flags...)
	build := exec.Command("go", append(args, pkg)...)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	build.Stdout = os.Stderr
	build.Stderr = os.Stderr
	return build.Run()
}
