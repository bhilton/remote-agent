package acceptance

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// Captured output is read as plain bytes from any offset. The content is
// not re-encoded, so every byte value comes back as it was written.
func TestOutputIsReadByOffset(t *testing.T) {
	covers(t, "PROC-3", "LOG-1", "ADR 0012")
	t.Parallel()
	agent := startAgent(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("bytes:", "out:the end")})
	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 0)

	var want []byte
	for value := range 256 {
		want = append(want, byte(value))
	}
	want = append(want, "the end"...)
	size := int64(len(want))
	if finished.Stdout == nil || finished.Stdout.Size != size {
		t.Fatalf("the record reports stdout %+v, want %d bytes", finished.Stdout, size)
	}
	for _, offset := range []int64{0, 1, 255, 256, size - 1, size} {
		got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{Offset: offset})
		if got != string(want[offset:]) {
			t.Errorf("from offset %d: got %d bytes %q, want the %d bytes from there to the end", offset, len(got), got, size-offset)
		}
	}
	_, err := agent.Client.ProcessOutput(context.Background(), started.ID, client.Stdout, client.OutputOptions{Offset: size + 1})
	requireErrorCode(t, err, http.StatusRequestedRangeNotSatisfiable, "offset_out_of_range")
	_, err = agent.Client.ProcessOutput(context.Background(), started.ID, client.Stdout, client.OutputOptions{Offset: size + 1, Follow: true})
	requireErrorCode(t, err, http.StatusRequestedRangeNotSatisfiable, "offset_out_of_range")
}

// requireNext reads exactly the wanted text from a followed stream.
func requireNext(t *testing.T, reader io.Reader, want string) {
	t.Helper()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(reader, got); err != nil || string(got) != want {
		t.Fatalf("the followed output delivered %q (%v), want %q", got, err, want)
	}
}

// Followed output arrives while the process is still running, and the
// response ends by itself once the process has finished and everything was
// sent. A client that lost the connection resumes from the last byte it
// received.
func TestOutputIsFollowed(t *testing.T) {
	covers(t, "LOG-1", "LOG-3", "PROC-3", "ADR 0012")
	t.Parallel()
	bothModes(t, outputIsFollowed)
}

func outputIsFollowed(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("line:first", "await:"+hold.path, "line:second", "out:third")})

	// The follow starts right after the start request, most likely before
	// the process has written anything or even has an output file.
	reader, err := agent.Client.ProcessOutput(context.Background(), started.ID, client.Stdout, client.OutputOptions{Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	requireNext(t, reader, "first\n")
	if p, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{}); err != nil || p.State != client.StateRunning {
		t.Fatalf("after the first line arrived the process is %+v (%v), want it still running", p, err)
	}

	hold.open()
	rest, err := io.ReadAll(reader)
	if err != nil || string(rest) != "second\nthird" {
		t.Errorf("the rest of the followed output is %q (%v), want the remaining lines and a normal end", rest, err)
	}
	requireExited(t, waitFinished(t, agent, started.ID), 0)

	// Resuming: the client says how many bytes it has.
	for offset, want := range map[int64]string{0: "first\nsecond\nthird", 6: "second\nthird", 18: ""} {
		got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{Offset: offset, Follow: true})
		if got != want {
			t.Errorf("following the finished process from offset %d delivered %q, want %q", offset, got, want)
		}
	}
}
