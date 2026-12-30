//go:build !acceptance_bundle

package acceptance

import (
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

func TestCandidateFlags(t *testing.T) {
	covers(t, "QA-1", "OPS-2", "ADR 0054")
	dir := t.TempDir()
	wheel := filepath.Join(dir, "client.whl")
	if err := os.WriteFile(wheel, nil, 0600); err != nil {
		t.Fatal(err)
	}
	agentArg, wheelArg, versionArg := "-candidate-agent="+agentBinary, "-candidate-wheel="+wheel, "-candidate-version=1.2.3rc1"
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{nil, true},
		{[]string{agentArg, wheelArg, versionArg}, true},
		{[]string{"-candidate-agent="}, false},
		{[]string{agentArg, wheelArg}, false},
		{[]string{wheelArg, versionArg}, false},
		{[]string{agentArg, versionArg}, false},
		{[]string{agentArg, wheelArg, "-candidate-version="}, false},
		{[]string{"-candidate-agent=relative", wheelArg, versionArg}, false},
		{[]string{agentArg, "-candidate-wheel=" + dir, versionArg}, false},
		{[]string{agentArg, "-candidate-wheel=" + wheel + ".missing", versionArg}, false},
	} {
		var c releaseCandidate
		fs := flag.NewFlagSet("candidate", flag.ContinueOnError)
		c.register(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if err := c.validate(); (err == nil) != tc.ok || c.enabled != (len(tc.args) > 0) {
			t.Errorf("%v: enabled %v, validation %v", tc.args, c.enabled, err)
		}
	}
}

func TestCandidateIdentity(t *testing.T) {
	covers(t, "QA-1", "OPS-2", "ADR 0054")
	const pin = "1.2.3rc1"
	c := releaseCandidate{enabled: true, version: pin}
	good := client.AgentInfo{Version: pin, OS: runtime.GOOS, Arch: runtime.GOARCH}
	if err := c.checkAgent(&good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []client.AgentInfo{
		{Version: "dev", OS: good.OS, Arch: good.Arch},
		{Version: pin, OS: "other", Arch: good.Arch},
		{Version: pin, OS: good.OS, Arch: "other"},
	} {
		if c.checkAgent(&bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
