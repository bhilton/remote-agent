package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// processTimeout is how long a case waits for a process that is expected to
// finish soon. It is long because a hosted CI machine can take seconds to
// start a program.
const processTimeout = 60 * time.Second

// steps returns the argument list that makes the helper program carry out
// the given steps. The steps are described in testprog/main.go.
func steps(list ...string) []string {
	return append([]string{helperBinary, "steps"}, list...)
}

// startProcess starts a process and fails the case when the agent refuses.
func startProcess(t *testing.T, agent *Agent, request client.StartRequest) *client.Process {
	t.Helper()
	p, created, err := agent.Client.StartProcess(context.Background(), request, client.ProcessOptions{})
	if err != nil {
		t.Fatalf("starting a process: %v", err)
	}
	if !created {
		t.Fatalf("the agent says process %s was started by an earlier request", p.ID)
	}
	return p
}

// waitFinished waits for a process the way a client is meant to: one waiting
// request after another until the state is finished.
func waitFinished(t *testing.T, agent *Agent, id string) *client.Process {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), processTimeout)
	defer cancel()
	for {
		p, err := agent.Client.Process(ctx, id, client.ProcessOptions{Wait: true, WaitTimeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("waiting for process %s: %v", id, err)
		}
		if p.State == client.StateFinished {
			return p
		}
	}
}

// waitRunning waits until the command of a process has been started.
func waitRunning(t *testing.T, agent *Agent, id string) *client.Process {
	t.Helper()
	deadline := time.Now().Add(processTimeout)
	for {
		p, err := agent.Client.Process(context.Background(), id, client.ProcessOptions{})
		if err != nil {
			t.Fatalf("reading process %s: %v", id, err)
		}
		if p.State != client.StateAccepted {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %s was still not started after %s", id, processTimeout)
		}
		time.Sleep(pollInterval)
	}
}

// requireExited fails the case unless the process ended by itself with the
// given exit code.
func requireExited(t *testing.T, p *client.Process, exitCode int64) {
	t.Helper()
	if p.State != client.StateFinished || p.Outcome != client.OutcomeExited || p.ExitCode == nil || *p.ExitCode != exitCode {
		t.Fatalf("process %s: state %q, outcome %q, exit code %s, detail %q; want it to have exited with code %d",
			p.ID, p.State, p.Outcome, describeExitCode(p.ExitCode), p.Detail, exitCode)
	}
}

func describeExitCode(code *int64) string {
	if code == nil {
		return "none"
	}
	return strconv.FormatInt(*code, 10)
}

// readOutput reads a captured stream to its end.
func readOutput(t *testing.T, agent *Agent, id string, stream client.Stream, opts client.OutputOptions) string {
	t.Helper()
	reader, err := agent.Client.ProcessOutput(context.Background(), id, stream, opts)
	if err != nil {
		t.Fatalf("reading %s of process %s: %v", stream, id, err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading %s of process %s: %v", stream, id, err)
	}
	return string(data)
}

// requireErrorCode fails the case unless err is the agent's error response
// with the given status and code.
func requireErrorCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	var response *client.Error
	if !errors.As(err, &response) || response.StatusCode != status || response.Code != code {
		t.Fatalf("got %v, want the agent's error %s with status %d", err, code, status)
	}
}

// gate is a file that a helper program waits for with its await step. A case
// opens the gate to let the program go on.
type gate struct {
	t    *testing.T
	path string
}

// newGate returns a closed gate. It is opened when the case ends, whatever
// happened, so that a failed case leaves no program waiting: on Windows a
// running program keeps the case's temporary directory from being removed.
func newGate(t *testing.T) *gate {
	t.Helper()
	g := &gate{t: t, path: filepath.Join(t.TempDir(), "gate")}
	t.Cleanup(g.open)
	return g
}

func (g *gate) open() {
	if err := os.WriteFile(g.path, nil, 0o600); err != nil {
		g.t.Errorf("opening the gate: %v", err)
	}
}

// sendRaw sends a request that the client package has no call for, such as
// one the agent must refuse, and returns the status and the error code of
// the answer. A body is declared as JSON, as a client declares it.
func sendRaw(t *testing.T, agent *Agent, method, path, body string) (status int, code string) {
	t.Helper()
	return sendRawWith(t, agent, method, path, body, func(request *http.Request) {
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
	})
}

// sendRawWith is sendRaw for a request that differs from a client's in its
// headers. prepare changes the request before it is sent; nothing is set
// for it.
func sendRawWith(t *testing.T, agent *Agent, method, path, body string, prepare func(*http.Request)) (status int, code string) {
	t.Helper()
	request, err := http.NewRequest(method, agent.BaseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	prepare(request)
	response, err := agent.HTTP.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	// A body that is not an error has no code, which the caller then sees.
	_ = json.Unmarshal(data, &parsed)
	return response.StatusCode, parsed.Error.Code
}

// exitStopped is the exit code of a helper program that ended because it
// was asked to stop, after a handle step.
const exitStopped = 21

// awaitFile waits until the file at path exists, which is how a helper
// program tells a case how far it has come.
func awaitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(processTimeout)
	for !exists(path) {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear within %s", path, processTimeout)
		}
		time.Sleep(pollInterval)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// helperAnswerWait is how long a case waits for a helper program to accept a
// connection, and then for its answer.
const helperAnswerWait = 10 * time.Second

// running reports whether the helper program that wrote addressFile in its
// listen step is still running. For exactly as long as it runs, whatever
// ends it, its port accepts a connection and answers with the path of that
// file.
//
// A connection that is accepted does not show it alone. The operating
// system gives the port of a program that has ended to the next program
// that asks for any port, and the cases run in parallel, each with an agent
// and helper programs that listen. A case that looked only for a connection
// found a program running that was gone.
func running(t *testing.T, addressFile string) bool {
	t.Helper()
	address, err := os.ReadFile(addressFile)
	if err != nil {
		t.Fatalf("reading the address of a helper program: %v", err)
	}
	return answersWith(string(address), addressFile, helperAnswerWait)
}

// answersWith reports whether whatever listens at the address answers a
// connection with exactly the given text. The wait has an end because
// something else that listens there may say nothing: an agent waits for a
// request.
func answersWith(address, text string, wait time.Duration) bool {
	connection, err := net.DialTimeout("tcp", address, wait)
	if err != nil {
		return false
	}
	defer connection.Close()
	if err := connection.SetReadDeadline(time.Now().Add(wait)); err != nil {
		return false
	}
	// One byte more than the text is asked for, so that a longer answer is
	// not taken for it.
	answer, _ := io.ReadAll(io.LimitReader(connection, int64(len(text))+1))
	return string(answer) == text
}

// requireStopped fails the case unless the process finished with the given
// outcome because of a stop for the given reason, with or without force.
func requireStopped(t *testing.T, p *client.Process, outcome, reason string, forced bool) {
	t.Helper()
	if p.State != client.StateFinished || p.Outcome != outcome || p.Stop == nil || p.Stop.Reason != reason || p.Stop.Forced != forced {
		t.Fatalf("process %s: state %q, outcome %q, stop %+v, detail %q; want outcome %q after a stop for the reason %q, forced: %v",
			p.ID, p.State, p.Outcome, p.Stop, p.Detail, outcome, reason, forced)
	}
}

// stopProcess asks for a process to be stopped and fails the case unless
// the agent says that the stop is asked for.
func stopProcess(t *testing.T, agent *Agent, id string) *client.Process {
	t.Helper()
	p, requested, err := agent.Client.StopProcess(context.Background(), id)
	if err != nil {
		t.Fatalf("stopping process %s: %v", id, err)
	}
	if !requested {
		t.Fatalf("the agent says process %s had already finished: %+v", id, p)
	}
	return p
}

// killRunner ends the runner of a process at once, as a crash of the runner
// would. The runner is the process that started the command, and the helper
// program wrote its ID to pidFile in a ppid step.
func killRunner(t *testing.T, pidFile string) {
	t.Helper()
	content, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(content))
	if err != nil {
		t.Fatalf("%s holds %q, which is not a process ID", pidFile, content)
	}
	runner, err := os.FindProcess(pid)
	if err != nil {
		t.Fatalf("finding the runner: %v", err)
	}
	if err := runner.Kill(); err != nil {
		t.Fatalf("killing the runner: %v", err)
	}
	_ = runner.Release()
}
