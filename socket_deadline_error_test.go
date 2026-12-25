package sdk

// An app that checks a device connection's errors as Go documents them did not
// recognize a passed deadline, or that it had closed the connection itself: a
// read and a write returned a timeout that was not os.ErrDeadlineExceeded, and
// a closed connection's read said that the peer had ended it.

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// Every way a device dials: each family's UDP and TCP, and UDP by name, which
// tries both families and has no peer before its first answer.
func testingSocketConns(t *testing.T, use func(network string, c net.Conn, datagram bool)) {
	t.Helper()
	n := newSocketTestNetwork(t)
	for _, network := range []string{"udp4", "udp6", "udp", "tcp4", "tcp6"} {
		datagram := network[:3] == "udp"
		address := "socket.test:8126"
		if network != "udp" {
			address = n.echo(t, network, 0)
		}
		c, err := n.device.Dial(network, address)
		if err != nil {
			t.Fatalf("%s: dial: %v", network, err)
		}
		use(network, c, datagram)
		_ = c.Close()
	}
}

func testingRequireDeadlineError(t *testing.T, what string, err error) {
	t.Helper()
	var netError net.Error
	if !errors.Is(err, os.ErrDeadlineExceeded) || !errors.As(err, &netError) || !netError.Timeout() {
		t.Fatalf("%s past its deadline: %v (%T), want os.ErrDeadlineExceeded and a timeout", what, err, err)
	}
}

func TestSocketPassedDeadlineIsADeadlineError(t *testing.T) {
	testingSocketConns(t, func(network string, c net.Conn, datagram bool) {
		_ = c.SetDeadline(time.Unix(1, 0))
		_, err := c.Write([]byte("late"))
		testingRequireDeadlineError(t, network+" write", err)
		_, err = c.Read(make([]byte, 1))
		testingRequireDeadlineError(t, network+" read", err)
		// the connection is as usable as before
		_ = c.SetDeadline(time.Time{})
		if network != "udp" {
			socketRoundTrip(t, c, []byte("in time"), datagram)
		}
	})
}

func TestSocketDeadlinePassedWhileAReadWaitsIsADeadlineError(t *testing.T) {
	testingSocketConns(t, func(network string, c net.Conn, _ bool) {
		read := make(chan error, 1)
		go func() {
			_, err := c.Read(make([]byte, 1))
			read <- err
		}()
		_ = c.SetReadDeadline(time.Unix(1, 0))
		testingRequireDeadlineError(t, network+" waiting read", <-read)
	})
}

func TestSocketUsedAfterItsCloseIsClosed(t *testing.T) {
	testingSocketConns(t, func(network string, c net.Conn, _ bool) {
		read := make(chan error, 1)
		go func() {
			_, err := c.Read(make([]byte, 1))
			read <- err
		}()
		if err := c.Close(); err != nil {
			t.Fatalf("%s close: %v", network, err)
		}
		if err := <-read; !errors.Is(err, net.ErrClosed) {
			t.Fatalf("%s read as it is closed: %v, want net.ErrClosed", network, err)
		}
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("%s read after its close: %v, want net.ErrClosed", network, err)
		}
		if _, err := c.Write([]byte("late")); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("%s write after its close: %v, want net.ErrClosed", network, err)
		}
	})
}

// A context whose deadline passes when the test says.
type testingDeadlineContext struct {
	context.Context
	passed chan struct{}
}

func (self *testingDeadlineContext) Done() <-chan struct{} {
	return self.passed
}

func (self *testingDeadlineContext) Err() error {
	select {
	case <-self.passed:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// A dial whose deadline passes while the peer stays silent is a timeout, as
// net.Dialer's is.
func TestSocketDialPastItsDeadlineIsATimeout(t *testing.T) {
	n := newSocketTestNetwork(t)
	n.nat.drop.Store(6)
	ctx := &testingDeadlineContext{Context: t.Context(), passed: make(chan struct{})}
	dialed := make(chan error, 1)
	go func() {
		c, err := n.device.DialContext(ctx, "tcp6", net.JoinHostPort(n.ip(true).String(), "8127"))
		if c != nil {
			_ = c.Close()
		}
		dialed <- err
	}()
	close(ctx.passed)
	err := <-dialed
	var netError net.Error
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &netError) || !netError.Timeout() {
		t.Fatalf("dial past its deadline: %v (%T), want context.DeadlineExceeded and a timeout", err, err)
	}
}
