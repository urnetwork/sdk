//go:build !ios_extension && !js && !sidecar_http

// Native terminals (DESIGN-COMPUTE §12.8 and §15.3). Each review
// and its session use one UI control until the connection closes.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// Each event is a JSON object. Bytes in data are base64. An exit
// status or a closed notification ends the stream.
type SidecarSshListener interface {
	OnEvent(eventJson string)
}

// One person's terminal. Methods are safe for concurrent use.
type SidecarSshSession struct {
	control *sidecarSshControl
	view    string
}

// The terminal never borrows a management view or reconnects. A
// changed primary pairing also invalidates its private connection.
type sidecarSshControl struct {
	ctx       context.Context
	stop      context.CancelFunc
	local     sidecarSshCore
	paired    *sidecarPairedRoster
	channel   sidecarControlChannel
	lock      sync.Mutex
	reference string
	user      string
	expiry    *time.Timer
}

// This device's own core, as its *sidecar.HarnessRemoteControl answers a terminal's operations.
type sidecarSshCore interface {
	Call(ctx context.Context, p *sidecar.HarnessRemoteParams) (*sidecar.HarnessRemoteReply, error)
}

// Keep input and polling on one authenticated channel. A private
// control prevents another terminal from superseding this review.
func newSidecarSshControl(args *sidecarComputeArgs) (*sidecarSshControl, error) {
	if args == nil || args.ctx == nil || args.ctx.Err() != nil {
		return nil, sidecar.ErrSshCommandRefused
	}
	ctx, stop := context.WithCancel(args.ctx)
	control := &sidecarSshControl{ctx: ctx, stop: stop}
	if args.local != nil {
		control.local = args.local.NewHarnessRemoteControl(ctx)
		return control, nil
	}
	scope, err := newSidecarRemoteHarnesses(args).pairedRoster("")
	if err != nil {
		stop()
		return nil, err
	}
	dial, cancel := context.WithTimeout(ctx, scope.backend.settings.CallTimeout)
	defer cancel()
	channel, err := scope.backend.dialOwn(dial)
	if err != nil || channel == nil {
		stop()
		return nil, sidecar.ErrSshCommandRefused
	}
	control.paired = scope
	control.channel = channel
	context.AfterFunc(ctx, channel.close)
	return control, nil
}

// Validate the original, still-live paired account before and after
// every operation, including reads and release.
func (self *sidecarSshControl) current() bool {
	if self.ctx.Err() != nil {
		return false
	}
	if self.local != nil {
		return true
	}
	scope := self.paired
	scope.backend.callLock.Lock()
	defer scope.backend.callLock.Unlock()
	return scope.current() == nil
}

// Requests contain no origin, peer, network override or grant selector.
func (self *sidecarSshControl) call(operation, view string, body any) (*sidecar.HarnessRemoteReply, error) {
	timeout := time.Duration(0)
	if self.paired != nil {
		timeout = self.paired.backend.settings.CallTimeout
	}
	return self.callWithin(timeout, operation, view, body)
}

// call, of which a paired host's answer may take timeout.
func (self *sidecarSshControl) callWithin(timeout time.Duration, operation, view string, body any) (*sidecar.HarnessRemoteReply, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if !self.current() {
		self.stop()
		return nil, sidecar.ErrSshCommandRefused
	}
	p := &sidecar.HarnessRemoteParams{Operation: operation, View: view}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, sidecar.ErrSshCommandRefused
		}
		p.Body = raw
	}
	if self.local != nil {
		return self.local.Call(self.ctx, p)
	}
	p.Network = self.paired.network
	ctx, cancel := context.WithTimeout(self.ctx, timeout)
	defer cancel()
	result := &sidecar.HarnessRemoteReply{}
	if err := self.channel.call(ctx, sidecar.HarnessDaemonMethodRemote, p, true, result); err != nil || !self.current() {
		self.stop()
		return nil, sidecarSshUnlockRefusal(err)
	}
	return result, nil
}

// Prevent signed or wrapped screen sizes from changing on the wire.
func sidecarSshSize(cols, rows int) bool {
	return cols > 0 && rows > 0 && cols <= 65535 && rows <= 65535
}

// A control of its own holding the review of a shell on host, which it stops where the review is refused.
func previewSidecarSsh(args *sidecarComputeArgs, host, user string, cols, rows int) (*sidecarSshControl, *sidecar.SshReview, error) {
	if host == "" || !sidecarSshSize(cols, rows) {
		return nil, nil, sidecar.ErrSshCommandRefused
	}
	control, err := newSidecarSshControl(args)
	if err != nil {
		return nil, nil, err
	}
	review, err := control.preview(host, user, cols, rows)
	if err != nil {
		control.stop()
		return nil, nil, err
	}
	return control, review, nil
}

// The preview is a read, even for agent. Its response cannot replace
// the requested user, host, shell or screen dimensions.
func (self *sidecarSshControl) preview(host, user string, cols, rows int) (*sidecar.SshReview, error) {
	reply, err := self.call("ssh_preview", "", map[string]any{"host": host, "user": user, "cols": cols, "rows": rows})
	if err != nil || reply == nil || reply.SshReview == nil {
		return nil, sidecarSshRefusal(self.local != nil, err)
	}
	r := reply.SshReview
	if r.User != user || r.Host != host || r.Command != "" || int(r.Cols) != cols || int(r.Rows) != rows || r.EnclaveId == "" || r.Reference == "" ||
		r.Incarnation == 0 || r.Fingerprint == "" || r.Network == "" || self.paired != nil && r.Network != self.paired.network {
		return nil, sidecar.ErrSshCommandRefused
	}
	self.reference, self.user = r.Reference, r.User
	self.expiry = time.AfterFunc(sidecar.DefaultSshSettings().CommandReviewTimeout, self.stop)
	return r, nil
}

// What an app reads where ur daemon opened no login as root, since the
// person at its computer didn't unlock it: a SidecarUnlock* id, as for a
// link to another device. Nothing else of a paired host's is passed on.
func sidecarSshUnlockRefusal(err error) error {
	var refused *sidecarControlError
	if errors.As(err, &refused) {
		if refusal, ok := sidecar.HarnessLinkRefusalIn(refused.Message); ok && strings.HasPrefix(refusal.Reason, sidecar.HarnessLinkUnlockPrefix) {
			return &sidecarReadError{id: sidecarHarnessLinkId(refusal.Reason)}
		}
	}
	return sidecar.ErrSshCommandRefused
}

// What the app shows of a refused review. This device's own core words a
// refusal for its person, with what they can do about it. Of a paired
// host's nothing is passed on.
func sidecarSshRefusal(local bool, err error) error {
	if local && errors.Is(err, sidecar.ErrSshCommandRefused) {
		return err
	}
	return sidecar.ErrSshCommandRefused
}

// OpenSsh is deliberately limited to a native agent shell. Even a
// person must use the separate root confirmation path.
func openSidecarSsh(args *sidecarComputeArgs, host, user string, cols, rows int, listener SidecarSshListener) (*SidecarSshSession, error) {
	if user != "agent" || listener == nil {
		return nil, sidecar.ErrSshCommandRefused
	}
	control, review, err := previewSidecarSsh(args, host, user, cols, rows)
	if err != nil {
		return nil, err
	}
	return control.open(review.Reference, true, listener)
}

// Preview the measured target for a root shell in the app's own UI.
// The next preview, a decision or a disconnect retires the reference.
func (self *Sidecar) PreviewRootSsh(host string, cols int, rows int) (string, error) {
	return traceWithReturnError(func() (string, error) {
		owner := self.Enclaves()
		owner.stateLock.Lock()
		previous := owner.terminal
		owner.terminal = nil
		owner.stateLock.Unlock()
		if previous != nil {
			previous.stop()
		}
		control, review, err := previewSidecarSsh(owner.args, host, "root", cols, rows)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(review)
		if err != nil {
			control.stop()
			return "", err
		}
		owner.stateLock.Lock()
		previous = owner.terminal
		owner.terminal = control
		owner.stateLock.Unlock()
		if previous != nil {
			previous.stop()
		}
		return string(data), nil
	})
}

// Submit the user's decision on precisely the review still displayed. An
// app attached to ur daemon waits here for the person to unlock the
// computer, and reads a SidecarUnlock* id where they did not.
func (self *Sidecar) OpenConfirmedRootSsh(reference string, confirmed bool, listener SidecarSshListener) (*SidecarSshSession, error) {
	return traceWithReturnError(func() (*SidecarSshSession, error) {
		owner := self.Enclaves()
		owner.stateLock.Lock()
		control := owner.terminal
		owner.terminal = nil
		owner.stateLock.Unlock()
		if control == nil {
			return nil, sidecar.ErrSshCommandRefused
		}
		return control.open(reference, confirmed, listener)
	})
}

// Consume each review once. A refused or interrupted open never
// reissues the request.
func (self *sidecarSshControl) open(reference string, confirmed bool, listener SidecarSshListener) (*SidecarSshSession, error) {
	if !self.expiry.Stop() || listener == nil || !confirmed || self.reference != reference {
		self.stop()
		return nil, sidecar.ErrSshCommandRefused
	}
	confirmation := sidecar.HarnessRemoteKeyConfirmation{Reference: reference, Confirmed: true}
	open := self.call
	if self.user == "root" {
		// ur daemon asks the person for its computer's unlock meanwhile
		open = func(operation, view string, body any) (*sidecar.HarnessRemoteReply, error) {
			return self.callWithin(sidecarHarnessPermitTimeout, operation, view, body)
		}
	}
	reply, err := open("ssh_open", "", confirmation)
	if err != nil || reply == nil || reply.View == "" {
		self.stop()
		var unlock *sidecarReadError
		if errors.As(err, &unlock) {
			return nil, unlock
		}
		return nil, sidecar.ErrSshCommandRefused
	}
	result := &SidecarSshSession{control: self, view: reply.View}
	go result.watch(listener)
	return result, nil
}

// The app's terminal read cadence while idle.
type sidecarSshSettings struct{ ReadInterval time.Duration }

// Interactive streams need a shorter idle poll than an agent status view.
func defaultSidecarSshSettings() *sidecarSshSettings {
	return &sidecarSshSettings{ReadInterval: 25 * time.Millisecond}
}

// Deliver ordered terminal bytes, then exactly one exit or interruption
// notification. Never hold an SDK lock while calling back into the UI.
func (self *SidecarSshSession) watch(listener SidecarSshListener) {
	defer self.control.stop()
	settings := defaultSidecarSshSettings()
	for self.control.ctx.Err() == nil {
		result, err := self.control.call("ssh_read", self.view, nil)
		if err != nil || result == nil {
			break
		}
		event := result.SshEvent
		if event == nil {
			select {
			case <-self.control.ctx.Done():
			case <-time.After(settings.ReadInterval):
			}
			continue
		}
		data, err := json.Marshal(event)
		if err != nil || !self.control.current() {
			break
		}
		if err := trace(func() { listener.OnEvent(string(data)) }); err != nil || event.Exit != nil {
			return
		}
	}
	trace(func() { listener.OnEvent(`{"closed":true}`) })
}

// Write a bounded input segment exactly once.
func (self *SidecarSshSession) Write(data []byte) error {
	return traceWithError(func() error {
		if len(data) == 0 || len(data) > sidecar.DefaultSshSettings().ExecInputMaxByteCount {
			return sidecar.ErrSshCommandRefused
		}
		_, err := self.control.call("ssh_write", self.view, map[string][]byte{"data": data})
		return err
	})
}

// Apply the current component's terminal size to this shell only.
func (self *SidecarSshSession) Resize(cols, rows int) error {
	return traceWithError(func() error {
		if !sidecarSshSize(cols, rows) {
			return sidecar.ErrSshCommandRefused
		}
		_, err := self.control.call("ssh_resize", self.view, map[string]int{"cols": cols, "rows": rows})
		return err
	})
}

// Closing the dedicated control releases the view even during a blocked
// write. Never reconnect for a second attempt to close.
func (self *SidecarSshSession) Close() {
	trace(func() { self.control.stop() })
}
