//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The observer opens one stream at a time. Keep TLS end to end and cut
// only the first stream, after Python has saved the split record's cursor.
func workloadRelay(t *testing.T, address, dir string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	context.AfterFunc(ctx, func() { listener.Close() })
	var relay sync.WaitGroup
	connections := 0
	relay.Go(func() {
		defer listener.Close()
		for {
			reader, err := listener.Accept()
			if err != nil {
				if ctx.Err() == nil {
					t.Error(err)
				}
				return
			}
			connections++
			first := connections == 1
			if err := relayObservation(ctx, reader, address, dir, first); err != nil {
				t.Error(err)
				return
			}
			if first {
				// Acknowledge only once both sockets are closed.
				if err := os.WriteFile(filepath.Join(dir, "cut-done"), nil, 0600); err != nil {
					t.Error(err)
					return
				}
			}
		}
	})
	t.Cleanup(func() {
		cancel()
		relay.Wait()
		if connections < 2 {
			t.Errorf("expected live reconnect, got %d connections", connections)
		}
	})
	return "https://" + listener.Addr().String()
}

func relayObservation(ctx context.Context, reader net.Conn, address, dir string, first bool) error {
	var copies sync.WaitGroup
	defer copies.Wait()
	defer reader.Close()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	agent, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer agent.Close()
	ended := make(chan struct{}, 2)
	forward := func(dst, src net.Conn) {
		io.Copy(dst, src)
		ended <- struct{}{}
	}
	copies.Go(func() { forward(agent, reader) })
	copies.Go(func() { forward(reader, agent) })

	if !first {
		select {
		case <-ctx.Done():
		case <-ended:
		}
		return nil
	}
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ended:
			return errors.New("first follow connection closed before requested cut")
		case <-poll.C:
			if _, err := os.Stat(filepath.Join(dir, "cut")); !os.IsNotExist(err) {
				return err
			}
		}
	}
}
