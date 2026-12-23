package acceptance

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// shellScript is shell text for the platform's shell. Cases write their
// scripts with bare line feeds, as a client on another system sends them.
type shellScript struct {
	// text is the script.
	text string
	// fileName is the name the agent gives the script file.
	fileName string
	// fileText is the content the script file must have.
	fileText string
}

// script returns the windows text on Windows and the posix text elsewhere.
func script(posix, windows string) shellScript {
	if runtime.GOOS == "windows" {
		// On Windows the agent writes every line end as a carriage return
		// and a line feed, which is what the command interpreter expects.
		return shellScript{text: windows, fileName: "script.bat", fileText: strings.ReplaceAll(windows, "\n", "\r\n")}
	}
	return shellScript{text: posix, fileName: "script.sh", fileText: posix}
}

// A command given as shell text is passed to the platform's shell unparsed,
// by way of a script file: pipes and redirection work, the exit code is the
// shell's, and the file stays in the state location as evidence of what ran.
func TestScriptRunsThroughTheShell(t *testing.T) {
	covers(t, "PROC-10", "PROC-3", "REL-1", "ADR 0017")
	t.Parallel()
	agent := startAgent(t)
	cwd := t.TempDir()
	shell := script(
		"echo one two three | tr a-z A-Z > piped.txt\necho to stdout\necho to stderr 1>&2\nexit 3\n",
		"@echo off\necho one two three | find \"two\" > piped.txt\necho to stdout\necho to stderr 1>&2\nexit /b 3\n",
	)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Script: shell.text, Cwd: cwd})
	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 3)

	piped, err := os.ReadFile(filepath.Join(cwd, "piped.txt"))
	if err != nil {
		t.Fatalf("the script's redirection left no file: %v", err)
	}
	if got := strings.ToLower(strings.TrimSpace(string(piped))); got != "one two three" {
		t.Errorf("the pipe wrote %q, want the three words", piped)
	}
	if got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{}); strings.TrimSpace(got) != "to stdout" {
		t.Errorf("stdout = %q, want %q", got, "to stdout")
	}
	if got := readOutput(t, agent, started.ID, client.Stderr, client.OutputOptions{}); strings.TrimSpace(got) != "to stderr" {
		t.Errorf("stderr = %q, want %q", got, "to stderr")
	}

	want := filepath.Join(agent.StateDir, "processes", started.ID, shell.fileName)
	if finished.ScriptFile != want || len(finished.Argv) != 0 {
		t.Errorf("the record names script file %q and argv %q, want %q and no argv", finished.ScriptFile, finished.Argv, want)
	}
	if content, err := os.ReadFile(want); err != nil || string(content) != shell.fileText {
		t.Errorf("the script file holds %q (%v), want %q", content, err, shell.fileText)
	}
}

// Shell text can be longer than any command line: here it is several
// hundred kilobytes, where Windows limits a command line to 32767
// characters.
func TestScriptOfAnyLength(t *testing.T) {
	covers(t, "PROC-10", "ADR 0017")
	t.Parallel()
	agent := startAgent(t)
	const lines = 4000
	filler := strings.Repeat("x", 80)
	var body strings.Builder
	for line := 1; line <= lines; line++ {
		fmt.Fprintf(&body, "echo %d %s\n", line, filler)
	}
	shell := script(body.String()+"exit 5\n", "@echo off\n"+body.String()+"exit /b 5\n")
	if len(shell.text) < 300_000 {
		t.Fatalf("the script has only %d bytes; it is meant to be long", len(shell.text))
	}

	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Script: shell.text})
	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 5)
	printed := strings.Fields(readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{}))
	// Each line prints its number and the filler.
	if len(printed) != 2*lines || printed[0] != "1" || printed[len(printed)-2] != fmt.Sprint(lines) {
		t.Errorf("the script printed %d words, want %d lines numbered 1 to %d", len(printed), lines, lines)
	}
}

// Shell text outside ASCII reaches the shell as it was sent: a file the
// script creates has the name that was written, and what the script prints
// is captured in UTF-8.
func TestScriptTextOutsideASCII(t *testing.T) {
	covers(t, "PROC-10", "ADR 0017", "ADR 0026")
	t.Parallel()
	agent := startAgent(t)
	cwd := t.TempDir()
	const name, text = "wörk-日本.txt", "grüße-日本"
	shell := script(
		"printf '%s' '"+text+"' > '"+name+"'\necho '"+text+"'\n",
		"@echo off\necho "+text+">\""+name+"\"\necho "+text+"\n",
	)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Script: shell.text, Cwd: cwd})
	requireExited(t, waitFinished(t, agent, started.ID), 0)

	content, err := os.ReadFile(filepath.Join(cwd, name))
	if err != nil {
		t.Fatalf("the script did not create %s: %v; the directory holds %q", name, err, fileNames(t, cwd))
	}
	if strings.TrimSpace(string(content)) != text {
		t.Errorf("%s holds %q, want %q", name, content, text)
	}
	if got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{}); strings.TrimSpace(got) != text {
		t.Errorf("stdout = %q, want %q in UTF-8", got, text)
	}
}
