package acceptance

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// listenAs listens on a port of the loopback address and hands every
// connection to react. It stands in for whatever was given the port of a
// helper program that has ended. Without react it accepts nothing: the
// operating system still completes a connection to it, and nothing is ever
// said on that connection.
func listenAs(t *testing.T, react func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if react != nil {
		go func() {
			for {
				connection, err := listener.Accept()
				if err != nil {
					return
				}
				react(connection)
				_ = connection.Close()
			}
		}()
	}
	return listener.Addr().String()
}

// The synthetic silent listener deliberately expires its read window.
func answersWith(address, text string, wait time.Duration) bool {
	ok, _ := probe(context.Background(), address, text, 0, wait)
	return ok
}

// The cases that stop a process show that its program is gone by asking
// whether the program still answers on its port. This proves that the check
// tells the program from anything else that listens on that port, which the
// operating system may have given to another case's agent or helper program
// in the meantime. A check that only connects reports a program that is
// gone as running.
func TestOnlyTheProgramItselfCountsAsRunning(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	t.Parallel()
	const file = "/scratch/001/address"
	// Long enough for an answer on the loopback address, short enough for
	// the listener that never gives one.
	const wait = 500 * time.Millisecond

	others := map[string]func(net.Conn){
		"something that says nothing":         nil,
		"something that closes at once":       func(net.Conn) {},
		"the helper program of another case":  func(c net.Conn) { _, _ = io.WriteString(c, "/scratch/002/address") },
		"something that says more than that":  func(c net.Conn) { _, _ = io.WriteString(c, file+".partial") },
		"something that says only part of it": func(c net.Conn) { _, _ = io.WriteString(c, file[:len(file)-1]) },
	}
	for name, react := range others {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if answersWith(listenAs(t, react), file, wait) {
				t.Error("taken for the program, which it is not")
			}
		})
	}

	t.Run("the program itself", func(t *testing.T) {
		t.Parallel()
		itself := func(c net.Conn) { _, _ = io.WriteString(c, file) }
		if !answersWith(listenAs(t, itself), file, wait) {
			t.Error("the program was not recognised by its answer")
		}
	})

	t.Run("nothing listens", func(t *testing.T) {
		t.Parallel()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		if answersWith(address, file, wait) {
			t.Error("a port that nothing listens on was taken for the program")
		}
	})
}
