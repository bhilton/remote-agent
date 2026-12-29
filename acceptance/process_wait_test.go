package acceptance

import (
	"context"
	"fmt"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A client that waits for a process learns that it finished within one
// second of the end, through one request that stays open in the meantime.
func TestWaitingClientLearnsOfTheEndWithinOneSecond(t *testing.T) {
	covers(t, "PROC-9", "ADR 0016")
	t.Parallel()
	if os.Getenv("PROBE_IO") != "" {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(t.Context())
		var writers sync.WaitGroup
		t.Cleanup(writers.Wait)
		t.Cleanup(cancel)
		block := make([]byte, 1<<20)
		for i := range block {
			block[i] = byte(i)
		}
		for i := range 32 {
			writers.Go(func() {
				f, err := os.Create(filepath.Join(dir, fmt.Sprint(i)))
				if err != nil {
					t.Error(err)
					return
				}
				defer f.Close()
				for range 6 {
					if ctx.Err() != nil {
						return
					}
					t0 := time.Now()
					for range 12 {
						if _, err := f.Write(block); err != nil {
							t.Error(err)
							return
						}
					}
					t1 := time.Now()
					if err := f.Sync(); err != nil {
						t.Error(err)
						return
					}
					t.Logf("LOAD start=%d flush=%d done=%d", t0.UnixMicro(), t1.UnixMicro(), time.Now().UnixMicro())
					if _, err := f.Seek(0, 0); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
	}
	n, _ := strconv.Atoi(os.Getenv("PROBE_N"))
	for i := 0; i < max(n, 1); i++ {
		t.Run(fmt.Sprintf("trial%d", i), func(t *testing.T) {
			if os.Getenv("PROBE_PAR") != "" {
				t.Parallel()
			}
			bothModes(t, waitingClientLearnsOfTheEndWithinOneSecond)
		})
	}
}

func waitingClientLearnsOfTheEndWithinOneSecond(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:5")})
	waitRunning(t, agent, started.ID)

	type answer struct {
		process *client.Process
		err     error
		at      time.Time
	}
	answered := make(chan answer, 1)
	var first time.Time
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotFirstResponseByte: func() { first = time.Now() }})
	asked := time.Now()
	go func() {
		p, err := agent.Client.Process(ctx, started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
		answered <- answer{p, err, time.Now()}
	}()
	// The request must be waiting at the agent when the process ends.
	select {
	case early := <-answered:
		t.Fatalf("the wait answered while the process was still running: %+v, %v", early.process, early.err)
	case <-time.After(500 * time.Millisecond):
	}
	gate := time.Now()
	hold.open()

	var got answer
	var readStart, readEnd int64
	var seen bool
	var inspect, opening, opened, read, closed int64
	var workers sync.WaitGroup
	select {
	case got = <-answered:
	case <-time.After(200 * time.Millisecond):
		readStart = time.Now().UnixMicro()
		workers.Go(func() {
			_, err := agent.Client.Agent(context.Background())
			if err == nil {
				inspect = time.Now().UnixMicro()
			}
		})
		workers.Go(func() {
			opening = time.Now().UnixMicro()
			f, err := os.Open(filepath.Join(agent.StateDir, "processes", started.ID, "runner.ndjson"))
			if err != nil {
				return
			}
			opened = time.Now().UnixMicro()
			var buf [4096]byte
			_, err = f.Read(buf[:])
			if err == nil {
				read = time.Now().UnixMicro()
			}
			f.Close()
			closed = time.Now().UnixMicro()
		})
		p, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{})
		readEnd = time.Now().UnixMicro()
		seen = err == nil && p.FinishedAt != nil
		got = <-answered
		workers.Wait()
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	requireExited(t, got.process, 5)
	delay := got.at.Sub(*got.process.FinishedAt)
	runner, _ := os.ReadFile(filepath.Join(agent.StateDir, "processes", started.ID, "runner.log"))
	t.Logf("PROBE %s delay=%d gate=%d finish=%d %s %sfirst=%d got=%d elapsed=%d readStart=%d readEnd=%d seen=%t inspect=%d opening=%d opened=%d read=%d fileClose=%d", t.Name(), delay.Microseconds(), gate.UnixMicro(), got.process.FinishedAt.UnixMicro(), runner, traceStderr(agent.Stderr()), first.UnixMicro(), got.at.UnixMicro(), got.at.Sub(gate).Microseconds(), readStart, readEnd, seen, inspect, opening, opened, read, closed)
	t.Logf("the answer arrived %s after the process finished, %s after the wait began", delay, got.at.Sub(asked))
	if delay > time.Second {
		t.Errorf("the answer arrived %s after the process finished, want within one second", delay)
	}
}

// When the timeout of a wait passes first, the answer is the process as it
// is, still running, and the client asks again. A wait for a process that
// has already finished answers at once.
func TestWaitAnswersAtItsTimeout(t *testing.T) {
	covers(t, "PROC-9", "ADR 0016")
	t.Parallel()
	bothModes(t, waitAnswersAtItsTimeout)
}

func waitAnswersAtItsTimeout(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:" + hold.path)})
	waitRunning(t, agent, started.ID)

	asked := time.Now()
	p, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(asked); p.State != client.StateRunning || took < 900*time.Millisecond || took > 10*time.Second {
		t.Errorf("the wait answered after %s with state %q, want the running process after one second", took, p.State)
	}

	hold.open()
	requireExited(t, waitFinished(t, agent, started.ID), 0)
	asked = time.Now()
	p, err = agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(asked); p.State != client.StateFinished || took > 5*time.Second {
		t.Errorf("the wait for a finished process answered after %s with state %q, want an answer at once", took, p.State)
	}
}

func traceStderr(text string) string {
	var out string
	for _, f := range strings.Fields(text) {
		for _, k := range []string{"reap=", "enter=", "return=", "load=", "signal="} {
			if strings.HasPrefix(f, k) {
				out += f + " "
			}
		}
	}
	return out
}
