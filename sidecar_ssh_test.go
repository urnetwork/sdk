//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A single synthetic daemon channel with no actual guest or socket.
type testSdkSshChannel struct {
	network string
	user    string
	opens   atomic.Int32
	preview atomic.Int32
	input   atomic.Bool
	resized atomic.Bool
	emitted bool
	end     atomic.Bool
	closed  atomic.Bool
	lost    bool
	replace bool
	// why ur daemon opened no login as root, "" for one that it opened
	refused string
}

// Check the scope of every message rather than trusting the listener.
func (self *testSdkSshChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	p := params.(*sidecar.HarnessRemoteParams)
	out := result.(*sidecar.HarnessRemoteReply)
	if ctx.Err() != nil || self.closed.Load() || method != sidecar.HarnessDaemonMethodRemote || p.Network != self.network || p.Harness != "" || !confirmed {
		return sidecar.ErrSshCommandRefused
	}
	switch p.Operation {
	case "ssh_preview":
		var args struct {
			Host string
			User string
			Cols int
			Rows int
		}
		if p.View != "" || json.Unmarshal(p.Body, &args) != nil || args.User != self.user || args.Host != "guest" || args.Cols != 90 || args.Rows != 35 {
			return sidecar.ErrSshCommandRefused
		}
		self.preview.Add(1)
		out.SshReview = &sidecar.SshReview{Host: "guest", User: self.user, Cols: 90, Rows: 35, Network: self.network, Reference: "one", EnclaveId: "enclave", Fingerprint: "SHA256:synthetic", Incarnation: 2}
		if self.replace {
			out.SshReview.User = "root"
		}
	case "ssh_open":
		var c sidecar.HarnessRemoteKeyConfirmation
		if p.View != "" || json.Unmarshal(p.Body, &c) != nil || !c.Confirmed || c.Reference != "one" || self.opens.Add(1) != 1 {
			return sidecar.ErrSshCommandRefused
		}
		if self.lost {
			return io.ErrUnexpectedEOF
		}
		if self.refused != "" {
			return &sidecarControlError{Message: (&sidecar.HarnessLinkRefusal{Reason: self.refused}).Error()}
		}
		out.View = "bound"
	default:
		if p.View != "bound" || self.opens.Load() != 1 {
			return sidecar.ErrSshCommandRefused
		}
		switch p.Operation {
		case "ssh_read":
			if !self.emitted {
				self.emitted = true
				out.SshEvent = &sidecar.SshTerminalEvent{Data: []byte{0, 255, 10}}
			} else if self.end.Load() {
				exit := uint32(0)
				out.SshEvent = &sidecar.SshTerminalEvent{Exit: &exit}
			}
		case "ssh_write":
			var body struct{ Data []byte }
			if json.Unmarshal(p.Body, &body) != nil || string(body.Data) != "test" {
				return sidecar.ErrSshCommandRefused
			}
			self.input.Store(true)
		case "ssh_resize":
			var body struct{ Cols, Rows int }
			if json.Unmarshal(p.Body, &body) != nil || body.Cols != 120 || body.Rows != 26 {
				return sidecar.ErrSshCommandRefused
			}
			self.resized.Store(true)
		default:
			return sidecar.ErrSshCommandRefused
		}
	}
	return nil
}

// Report release even on a lost reply.
func (self *testSdkSshChannel) close() { self.closed.Store(true) }

// A pre-enrolled pair with one permitted private channel.
func newTestSdkSsh(t *testing.T, user string) (*Sidecar, *sidecarRemoteBackend, *testSdkSshChannel) {
	t.Helper()
	_, backend, _ := testPairedRemoteHarnesses(t)
	channel := &testSdkSshChannel{network: backend.networkId.String(), user: user}
	var dials atomic.Int32
	backend.dial = func(context.Context) (sidecarControlChannel, error) {
		if dials.Add(1) != 1 {
			t.Error("attempted reconnect")
			return nil, io.EOF
		}
		return channel, nil
	}
	client := &Sidecar{ctx: t.Context(), remote: backend}
	return client, backend, channel
}

// The native UI receives only its own bytes and terminal status.
type testSdkSshListener chan string

// Preserve delivery order for the assertion.
func (self testSdkSshListener) OnEvent(eventJson string) { self <- eventJson }

// A test does not block indefinitely if the stream is interrupted.
func (self testSdkSshListener) receive(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-self:
		if got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	case <-time.After(time.Minute):
		t.Fatal("missing terminal event")
	}
}

// A direct OpenSsh root call, a replay, a substituted preview or a
// changed pairing cannot confer command authority.
func TestOpenSshRootNeedsAppConfirmation(t *testing.T) {
	for _, mode := range []string{"ok", "decline", "replace", "stale", "lost"} {
		client, backend, channel := newTestSdkSsh(t, "root")
		listener := make(testSdkSshListener, 4)
		for _, user := range []string{"root", "edit", ""} {
			if session, err := client.OpenSsh("guest", user, 90, 35, listener); err == nil || session != nil || channel.preview.Load() != 0 {
				t.Fatal("unchecked user")
			}
		}
		data, err := client.PreviewRootSsh("guest", 90, 35)
		var review sidecar.SshReview
		if err != nil || json.Unmarshal([]byte(data), &review) != nil || review.Reference != "one" || review.User != "root" || review.Incarnation != 2 || review.Fingerprint != "SHA256:synthetic" {
			t.Fatal("root review", err, data)
		}
		if mode == "replace" {
			review.Reference = "different"
		}
		if mode == "stale" {
			backend.channelEpoch++
		}
		channel.lost = mode == "lost"
		session, err := client.OpenConfirmedRootSsh(review.Reference, mode != "decline", listener)
		if (session != nil) != (mode == "ok") || (err == nil) != (mode == "ok") {
			t.Fatal("wrong submission", mode, err)
		}
		if session != nil {
			session.Close()
		}
		if _, err := client.OpenConfirmedRootSsh("one", true, listener); err == nil {
			t.Fatal("replayed reference")
		}
		if (channel.opens.Load() == 1) != (mode == "ok" || mode == "lost") {
			t.Fatal("unexpected command", mode)
		}
	}
}

// Where the person at ur's computer did not unlock it, the app reads
// which it was, and nothing else that the computer says.
func TestOpenSshRootSaysWhyItWasNotUnlocked(t *testing.T) {
	for refused, want := range map[string]string{
		sidecar.HarnessLinkUnlockPrefix + "declined": SidecarUnlockDeclined,
		sidecar.HarnessLinkUnlockUnsupported:         SidecarUnlockUnsupported,
		"a path on that computer":                    sidecar.ErrSshCommandRefused.Error(),
	} {
		client, _, channel := newTestSdkSsh(t, "root")
		if _, err := client.PreviewRootSsh("guest", 90, 35); err != nil {
			t.Fatal(err)
		}
		channel.refused = refused
		session, err := client.OpenConfirmedRootSsh("one", true, make(testSdkSshListener, 4))
		if session != nil || err == nil || err.Error() != want {
			t.Errorf("%q reads as %v, want %q", refused, err, want)
		}
	}
}

// The SDK never sends invalid dimensions and cannot resume an exited
// view. Binary terminal bytes survive its language-neutral envelope.
func TestSidecarSshSessionResizeAndClose(t *testing.T) {
	client, _, channel := newTestSdkSsh(t, "agent")
	listener := make(testSdkSshListener, 4)
	session, err := client.OpenSsh("guest", "agent", 90, 35, listener)
	if err != nil {
		t.Fatal(err)
	}
	listener.receive(t, `{"data":"AP8K"}`)
	if session.Resize(65536, 1) == nil || session.Write(nil) == nil || session.Resize(120, 26) != nil || session.Write([]byte("test")) != nil ||
		!channel.input.Load() || !channel.resized.Load() {
		t.Fatal("invalid terminal input")
	}
	channel.end.Store(true)
	listener.receive(t, `{"exit":0}`)
	session.Close()
	session.Close()
	if err := session.Write([]byte("test")); !errors.Is(err, sidecar.ErrSshCommandRefused) {
		t.Fatal("write after close", err)
	}
	client, _, channel = newTestSdkSsh(t, "agent")
	channel.replace = true
	if _, err := client.OpenSsh("guest", "agent", 90, 35, listener); err == nil || channel.opens.Load() != 0 {
		t.Fatal("user substitution")
	}
}

// Keep the mobile boundary simple. Every type here must be bindable.
func TestSidecarSshGomobileShapes(t *testing.T) {
	var _ func(*Sidecar, string, int, int) (string, error) = (*Sidecar).PreviewRootSsh
	var _ func(*Sidecar, string, bool, SidecarSshListener) (*SidecarSshSession, error) = (*Sidecar).OpenConfirmedRootSsh
	var _ func(*SidecarSshSession, []byte) error = (*SidecarSshSession).Write
	var _ func(*SidecarSshSession, int, int) error = (*SidecarSshSession).Resize
	var _ func(*SidecarSshSession) = (*SidecarSshSession).Close
}

// The person reads why their own device opens no terminal, and nothing of what a paired host or another failure says.
func TestSidecarSshRefusalKeepsTheDevicesOwnWords(t *testing.T) {
	worded := fmt.Errorf("%w: enclave guest: confirm this device first", sidecar.ErrSshCommandRefused)
	if err := sidecarSshRefusal(true, worded); err != worded {
		t.Errorf("the device's own refusal became %v", err)
	}
	for _, err := range []error{sidecarSshRefusal(false, worded), sidecarSshRefusal(true, io.ErrUnexpectedEOF), sidecarSshRefusal(true, nil)} {
		if err != sidecar.ErrSshCommandRefused {
			t.Errorf("another refusal says %v", err)
		}
	}
}

// This device's core, which answers a terminal's preview with err or, where that is nil, a review of root's.
type testSshCore struct {
	err error
}

func (self *testSshCore) Call(ctx context.Context, p *sidecar.HarnessRemoteParams) (*sidecar.HarnessRemoteReply, error) {
	if self.err != nil {
		return nil, self.err
	}
	return &sidecar.HarnessRemoteReply{SshReview: &sidecar.SshReview{Host: "guest", User: "root", Cols: 90, Rows: 35, Network: "network",
		Reference: "one", EnclaveId: "enclave", Fingerprint: "SHA256:synthetic", Incarnation: 2}}, nil
}

// The preview hands on what this device's own core said of a refusal, and no other error's words.
func TestSidecarSshPreviewSaysWhyTheDeviceRefused(t *testing.T) {
	worded := fmt.Errorf("%w: enclave guest: confirm this device first", sidecar.ErrSshCommandRefused)
	for _, refused := range []struct {
		core *testSshCore
		want error
	}{
		{core: &testSshCore{err: worded}, want: worded},
		{core: &testSshCore{err: io.ErrUnexpectedEOF}, want: sidecar.ErrSshCommandRefused},
		// a review of another user than the one asked for
		{core: &testSshCore{}, want: sidecar.ErrSshCommandRefused},
	} {
		ctx, stop := context.WithCancel(t.Context())
		control := &sidecarSshControl{ctx: ctx, stop: stop, local: refused.core}
		review, err := control.preview("guest", "agent", 90, 35)
		stop()
		if review != nil || err != refused.want {
			t.Errorf("a core that said %v: %+v, %v", refused.core.err, review, err)
		}
	}
}
