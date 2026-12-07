package boot

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// printVar makes the test binary print the boot identity instead of running
// the tests, so that a test can ask a second process for it.
const printVar = "BOOT_TEST_PRINT_ID"

func TestMain(m *testing.M) {
	if os.Getenv(printVar) != "" {
		id, err := ID()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(id)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestIDNamesTheOperatingSystemAndASession(t *testing.T) {
	id, err := ID()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the boot identity is %q", id)
	session, found := strings.CutPrefix(id, runtime.GOOS+":")
	if !found || session == "" || strings.ContainsAny(session, " \t\r\n\x00") {
		t.Errorf("the boot identity %q is not %q followed by a session", id, runtime.GOOS+":")
	}
}

// Every process on the machine must read the same identity for as long as
// the system runs: the agent compares the one it reads with one that an
// earlier agent wrote.
func TestIDIsTheSameForEveryProcess(t *testing.T) {
	mine, err := ID()
	if err != nil {
		t.Fatal(err)
	}
	other := exec.Command(os.Args[0])
	other.Env = append(os.Environ(), printVar+"=1")
	other.Stderr = os.Stderr
	theirs, err := other.Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(theirs) != mine {
		t.Errorf("another process reads %q, this one %q", theirs, mine)
	}
	if again, _ := ID(); again != mine {
		t.Errorf("a second read gives %q, the first gave %q", again, mine)
	}
}

func TestDetectedModeIsAKnownMode(t *testing.T) {
	if mode := DetectedMode(); mode != ModeNormal && mode != ModeSafe {
		t.Errorf("DetectedMode returned %q", mode)
	}
}
