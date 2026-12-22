//go:build !linux

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"

	"github.com/bhilton/remote-agent/internal/process"
)

// ForContainment returns the platform runner, or nil for an unsupported mechanism.
func ForContainment(name string) func(process.Dir, io.Writer) error {
	if runtime.GOOS == "windows" && name == "job_object" || runtime.GOOS != "windows" && name == "process_group" {
		return Run
	}
	return nil
}

// CheckContainment validates the mechanism. Neither native mechanism needs delegation.
func CheckContainment(_ context.Context, _, name string) error {
	if ForContainment(name) == nil {
		return fmt.Errorf("unsupported containment %q", name)
	}
	return nil
}

// ProbeHelper is only used to verify Linux cgroup delegation.
func ProbeHelper(io.Writer) error { return errors.New("cgroup probe requires Linux") }
