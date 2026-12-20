package agent

import (
	"regexp"
	"testing"

	"github.com/bhilton/remote-agent/internal/server"
)

func TestWindowsContext(t *testing.T) {
	var info server.AgentInfo
	platformContext(&info)
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(info.OSVersion) {
		t.Errorf("version %q, want major.minor.build", info.OSVersion)
	}
	if tokenElevation(0) != nil {
		t.Error("invalid token returned a known elevation")
	}
}
