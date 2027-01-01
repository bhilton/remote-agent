//go:build linux || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/fileio"
)

type observation struct{ Submit, Marker, Running, Read, Stop, Exit, Final float64 }

type witness struct {
	pid int
	ms  float64
	err error
}

func marker(ctx context.Context, path string, start tlsInstant) witness {
	for ctx.Err() == nil {
		data, err := fileio.ReadFile(path)
		if err == nil {
			pid, e := strconv.Atoi(string(data))
			return witness{pid, ms(start.elapsed()), e}
		}
		if !errors.Is(err, os.ErrNotExist) {
			return witness{err: err}
		}
		time.Sleep(time.Millisecond)
	}
	return witness{err: ctx.Err()}
}

func sample(parent context.Context, a agent, helper, dir, id string) (o observation, err error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	path := filepath.Join(dir, id)
	// Outside runAgent's temporary tree so even an ambiguous late start
	// sees the release marker until this disposable runner is retired.
	gate := filepath.Join(filepath.Dir(helper), id+".gate")
	var known string
	defer func() {
		if err == nil {
			return
		}
		err = errors.Join(err, os.WriteFile(gate, nil, 0600))
		if known != "" {
			cleanup, stop := context.WithTimeout(context.Background(), 75*time.Second)
			defer stop()
			end, e := a.Process(cleanup, known, client.ProcessOptions{Wait: true, WaitTimeout: 70 * time.Second})
			if e != nil {
				err = errors.Join(err, e)
			} else if end.State != client.StateFinished {
				err = errors.Join(err, errors.New("cleanup not confirmed"))
			}
		}
	}()
	req := client.StartRequest{RequestID: id, ExpectedInstanceID: a.ready.InstanceID, Argv: []string{helper, "steps", "-await-timeout=90s", "pid:" + path, "await:" + gate}, TimeoutSeconds: 60, GraceSeconds: client.Seconds(0)}
	found := make(chan witness, 1)
	start := tlsNow()
	go func() { found <- marker(ctx, path, start) }()
	p, created, err := a.StartProcess(ctx, req, client.ProcessOptions{})
	o.Submit = ms(start.elapsed())
	if err != nil {
		return o, err
	}
	if !created || p.RequestID != id {
		return o, errors.New("unexpected submission")
	}
	known = p.ID
	m := <-found
	if m.err != nil {
		return o, m.err
	}
	o.Marker = m.ms
	running := tlsNow()
	for {
		read := tlsNow()
		live, e := a.Process(ctx, p.ID, client.ProcessOptions{})
		o.Read = ms(read.elapsed())
		if e != nil {
			return o, e
		}
		if live.State == client.StateAccepted {
			time.Sleep(time.Millisecond)
			continue
		}
		if live.State != client.StateRunning || live.PID != m.pid || live.RequestID != id || m.pid <= 0 {
			return o, errors.New("unexpected running snapshot")
		}
		break
	}
	o.Running = ms(running.elapsed())
	wait, err := pin(m.pid)
	if err != nil {
		return o, err
	}
	exited := make(chan witness, 1)
	stop := tlsNow()
	go func() { e := wait(); exited <- witness{ms: ms(stop.elapsed()), err: e} }()
	reply, requested, err := a.StopProcess(ctx, p.ID)
	o.Stop = ms(stop.elapsed())
	if err != nil {
		return o, err
	}
	if !requested || reply.Stop == nil || reply.Stop.Reason != client.StopReasonClient || reply.RequestID != id {
		return o, errors.New("stop not acknowledged")
	}
	final, err := a.Process(ctx, p.ID, client.ProcessOptions{Wait: true})
	o.Final = ms(stop.elapsed())
	x := <-exited
	if err != nil || x.err != nil {
		return o, errors.Join(err, x.err)
	}
	o.Exit = x.ms
	if final.State != client.StateFinished || final.Outcome != client.OutcomeStopped || final.PID != m.pid || final.RequestID != id || final.Stop == nil || !final.Stop.RequestedAt.Equal(reply.Stop.RequestedAt) {
		return o, errors.New("bad stopped record")
	}
	if min(o.Submit, o.Read, o.Marker, o.Stop, o.Exit, o.Final) <= 0 {
		return o, errors.New("invalid duration")
	}
	return o, a.DeleteProcess(ctx, p.ID)
}

type block struct {
	Mode    string
	Round   int
	Writes  int64
	Seconds float64
	Rows    []observation
}

func measureBlock(ctx context.Context, a agent, helper string, round, count int, mode string) (b block, err error) {
	b.Mode, b.Round = mode, round
	dir, e := os.MkdirTemp(a.root, "markers")
	if e != nil {
		return b, e
	}
	if mode != "idle" {
		loadDir, e := os.MkdirTemp(a.root, "load")
		if e != nil {
			return b, e
		}
		finish, e := beginLoad(ctx, a, loadDir, mode == "blocked")
		if e != nil {
			return b, e
		}
		defer func() { n, e := finish(); b.Writes = n; err = errors.Join(err, e) }()
	}
	start := time.Now()
	for i := range count {
		row, e := sample(ctx, a, helper, dir, fmt.Sprintf("%s-%d-%d", mode, round, i))
		if e != nil {
			return b, fmt.Errorf("%s round %d sample %d: %w", mode, round, i, e)
		}
		b.Rows = append(b.Rows, row)
	}
	b.Seconds = time.Since(start).Seconds()
	return b, nil
}

// TestPressure measures independently observed exit and controller latency.
func TestPressure(t *testing.T) {
	root, err := filepath.Abs("../../trial")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 22*time.Minute)
	defer cancel()
	e := experiment{agent: filepath.Join(root, "agent.exe"), helper: filepath.Join(root, "helper.exe"), scratch: root}
	out, err := os.Create(filepath.Join(root, "rows.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	err = e.runAgent(ctx, true, func(ctx context.Context, a agent) error {
		want := client.ContainmentJobObject
		if runtime.GOOS == "linux" {
			want = client.ContainmentProcessGroup
		}
		if !a.ready.ProcessContainmentAvailable || a.ready.ProcessContainment != want {
			return errors.New("containment")
		}
		enc := json.NewEncoder(out)
		modes := []string{"idle", "pressure", "blocked"}
		// Round zero warms up each condition. Then use each permutation once.
		schedule := []struct {
			order string
			count int
		}{
			{"012", 5}, {"021", 17}, {"120", 17}, {"102", 16}, {"201", 17}, {"210", 17}, {"012", 16},
		}
		for round, phase := range schedule {
			for _, index := range phase.order {
				b, err := measureBlock(ctx, a, e.helper, round, phase.count, modes[index-'0'])
				if err != nil {
					return err
				}
				if err := enc.Encode(b); err != nil {
					return err
				}
				t.Log(b.Mode, round, b.Writes, b.Seconds)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
