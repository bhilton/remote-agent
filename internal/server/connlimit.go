package server

import (
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"
)

// limitWarningInterval is the least time between two warnings that the
// limit on open connections is reached (ADR 0035).
const limitWarningInterval = time.Minute

// LimitConnections returns a listener that has at most max connections
// from listener open at a time (ADR 0035). max must be at least 1.
//
// At the limit, Accept waits until a connection is closed before it accepts
// the next one. A client that connects meanwhile is not refused: the
// operating system holds its connection in the queue of the listening
// socket. Accept therefore takes a place before it accepts, and never
// accepts a connection that it would then have to hold or close.
//
// When Accept finds the limit reached it writes a warning to log, and no
// more than one a minute while the agent stays there.
//
// Close closes listener and ends an Accept that waits for a place. It does
// not close the connections that are open.
func LimitConnections(listener net.Listener, max int, log *slog.Logger) net.Listener {
	if max < 1 {
		// A limit of 0 would make Accept wait for ever without a word.
		panic("server: LimitConnections needs a limit of at least 1")
	}
	return &limitedListener{
		Listener:  listener,
		max:       max,
		places:    make(chan struct{}, max),
		closed:    make(chan struct{}),
		log:       log,
		warnEvery: limitWarningInterval,
	}
}

// limitedListener is the listener of LimitConnections. Each open connection
// holds one value in places.
type limitedListener struct {
	net.Listener
	max       int
	places    chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	log       *slog.Logger
	// warnEvery is limitWarningInterval; a test shortens it.
	warnEvery time.Duration

	mu sync.Mutex
	// warned is when the last warning was written, with the monotonic
	// reading that time.Now gives: a system under test can set its clock
	// back (ADR 0023), and the interval must not follow it. It is the zero
	// time until the first warning.
	warned time.Time
}

// Accept waits for a free place, then accepts the next connection.
func (l *limitedListener) Accept() (net.Conn, error) {
	if err := l.takePlace(); err != nil {
		return nil, err
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		l.givePlace()
		return nil, err
	}
	return &limitedConn{Conn: conn, release: l.givePlace}, nil
}

// Close closes the inner listener and ends an Accept that waits for a
// place. It may be called more than once.
func (l *limitedListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.closed) })
	return err
}

// takePlace takes a place for one connection, and waits for one while none
// is free. It fails once the listener is closed.
func (l *limitedListener) takePlace() error {
	select {
	case l.places <- struct{}{}:
		return nil
	default:
	}
	l.warnAtLimit()
	select {
	case l.places <- struct{}{}:
		return nil
	case <-l.closed:
		// The error that the inner listener gives once it is closed, so
		// that http.Server treats it the same way.
		return &net.OpError{Op: "accept", Net: l.Addr().Network(), Addr: l.Addr(), Err: net.ErrClosed}
	}
}

// givePlace gives back the place of one connection.
func (l *limitedListener) givePlace() {
	<-l.places
}

// warnAtLimit writes the warning that the limit is reached, unless one was
// written within the interval.
func (l *limitedListener) warnAtLimit() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.warned.IsZero() && time.Since(l.warned) < l.warnEvery {
		return
	}
	l.warned = time.Now()
	l.log.Warn("the limit on open connections is reached; further connections wait until one is closed",
		"max_open", l.max)
}

// limitedConn is a connection that gives its place back when it is closed.
// It embeds the accepted connection so that deadlines, which the stall
// guard sets, reach it.
//
// Embedding the interface hides every method of the accepted connection
// that net.Conn does not list. The one the HTTP server looks for is
// CloseWrite, so that one is passed on.
type limitedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

// Close closes the connection and gives its place back, once however often
// it is called. The place is given back after the close, so that the
// connection's descriptor is free before another one is accepted.
func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// CloseWrite ends the sending side of the connection and leaves the
// receiving side open.
//
// The HTTP server calls it before it closes a connection whose request body
// it has not read to the end, which is how a stalled upload ends (ADR 0035).
// The client then sees the end of the response and has time to read it; a
// plain close with unread data resets the connection, and a reset can
// discard a response that the client has not read yet.
func (c *limitedConn) CloseWrite() error {
	half, ok := c.Conn.(interface{ CloseWrite() error })
	if !ok {
		return errors.ErrUnsupported
	}
	return half.CloseWrite()
}
