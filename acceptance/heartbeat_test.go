package acceptance

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestStreamHeartbeats holds a command open until quiet streams have
// reported progress, then checks that the final binary output survives.
func TestStreamHeartbeats(t *testing.T) {
	covers(t, "LOG-1", "LOG-2", "LOG-3", "PROC-4", "ADR 0046")
	t.Parallel()
	bothModes(t, streamHeartbeats)
}

func streamHeartbeats(t *testing.T, mode agentMode) {
	a := mode.start(t)
	hold := newGate(t)
	ready := filepath.Join(t.TempDir(), "ready")
	p := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("out:abc", "mark:"+ready, "await:"+hold.path, "bytes:")})
	awaitFile(t, ready)
	ctx, cancel := context.WithTimeout(caseContext(t), requestLimit.or(10*time.Second))
	defer cancel()
	output, err := a.Client.FollowOutput(ctx, p.ID, client.Stdout, client.FollowOutputOptions{Offset: 1, HeartbeatSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	logs, err := a.Client.Follow(ctx, client.FollowOptions{Paths: []string{ready}, HeartbeatSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	var got bytes.Buffer
	for {
		e, err := output.Next()
		if err != nil {
			t.Fatal(err)
		}
		if e.Event == client.OutputHeartbeat {
			if got.String() != "bc" || len(e.Data) != 0 {
				t.Fatalf("unexpected heartbeat after %q: %+v", got.String(), e)
			}
			break
		}
		if e.Event != client.OutputData || e.Offset != int64(1+got.Len()) {
			t.Fatalf("unexpected event %+v", e)
		}
		got.Write(e.Data)
	}
	first, err := logs.Next()
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := logs.Next()
	if err != nil || first.Cursor == "" || quiet.Cursor != first.Cursor || len(quiet.Events) != 0 {
		t.Fatalf("expected repeated quiet cursor, got %+v (%v)", quiet, err)
	}
	hold.open()
	for {
		e, err := output.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if e.Event == client.OutputHeartbeat {
			continue
		}
		if e.Event != client.OutputData || e.Offset != int64(1+got.Len()) {
			t.Fatalf("unexpected event %+v", e)
		}
		got.Write(e.Data)
	}
	want := []byte("bc")
	for i := range 256 {
		want = append(want, byte(i))
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("wrong output, got %d bytes", got.Len())
	}
	requireExited(t, waitFinished(t, a, p.ID), 0)
}
