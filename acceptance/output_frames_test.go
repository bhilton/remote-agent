package acceptance

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A reconnect counts complete output payloads, excluding headers and any
// further frames that were buffered when the caller closed the response.
func TestResumeOutputFrames(t *testing.T) {
	covers(t, "LOG-1", "LOG-3", "ADR 0046")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		a := mode.start(t)
		argv := steps("err:before")
		var want []byte
		for range 600 {
			argv = append(argv, "bytes:")
			for i := range 256 {
				want = append(want, byte(i))
			}
		}
		gate := newGate(t)
		argv = append(argv, "await:"+gate.path, "err:after")
		p := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: argv})
		ctx, cancel := context.WithTimeout(caseContext(t), requestLimit.or(processTimeout))
		defer cancel()
		live, stop := context.WithCancel(ctx)
		defer stop()
		stderr, err := a.Client.FollowOutput(live, p.ID, client.Stderr, client.FollowOutputOptions{HeartbeatSeconds: 300})
		if err != nil {
			t.Fatal(err)
		}
		defer stderr.Close()
		var got []byte
		for len(got) < 6 {
			e, err := stderr.Next()
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, e.Data...)
		}
		if string(got) != "before" {
			t.Fatalf("stderr: %q", got)
		}
		stop()
		if e, err := stderr.Next(); e != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("after cancel: %+v (%v)", e, err)
		}
		gate.open()
		requireExited(t, waitFinished(t, a, p.ID), 0)

		_, err = a.Client.FollowOutput(ctx, p.ID, client.Stdout, client.FollowOutputOptions{Offset: int64(len(want) + 1)})
		requireErrorCode(t, err, http.StatusRequestedRangeNotSatisfiable, "offset_out_of_range")

		open := func(offset int64) *client.OutputStream {
			s, err := a.Client.FollowOutput(ctx, p.ID, client.Stdout, client.FollowOutputOptions{Offset: offset})
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		s := open(0)
		first, err := s.Next()
		s.Close()
		if err != nil || first.Event != client.OutputData || first.Offset != 0 || len(first.Data) == 0 || len(first.Data) > 65536 {
			t.Fatalf("first frame: %v", err)
		}
		got = first.Data
		s = open(int64(len(got)))
		defer s.Close()
		for {
			e, err := s.Next()
			if err == io.EOF {
				break
			}
			if err != nil || e.Event != client.OutputData || e.Offset != int64(len(got)) || len(e.Data) == 0 || len(e.Data) > 65536 {
				t.Fatalf("frame after %d bytes: %v", len(got), err)
			}
			got = append(got, e.Data...)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("resumed output differs, got %d bytes, want %d", len(got), len(want))
		}
	})
}
