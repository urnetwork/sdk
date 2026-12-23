//go:build !ios_extension && !js && !sidecar_http

// A paired roster can only narrow the original confirmed UI's own
// account. A reconnect ends this subscription (QD-2102).
package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

// One selected account and authenticated control. No rows, credentials
// or grant state are kept on the subscription.
type sidecarPairedRoster struct {
	backend    *sidecarRemoteBackend
	owner      *SidecarRemoteHarnesses
	network    string
	generation int64
	revision   uint64
	epoch      uint64
	expected   string
}

// A malformed account cannot disappear into the member-less read. An
// offline or unsigned network has no such view. Nor has the member-less
// read of an unpaired one: ur itself refuses an account that is not its
// own, so with an account named the network is the one ur says it is on.
func (self *SidecarRemoteHarnesses) pairedRoster(expected string) (*sidecarPairedRoster, error) {
	backend, ok := self.args.remote.(*sidecarRemoteBackend)
	if !ok || backend == nil {
		return nil, ErrSidecarComputeNotBuilt
	}
	if self.isClosed() {
		return nil, sidecar.ErrSidecarClosed
	}
	if expected != "" {
		id, err := sidecar.ParseId(expected)
		if err != nil || id == (sidecar.Id{}) || id.String() != expected {
			return nil, errSidecarRemoteHarnessesRequest
		}
	}
	backend.callLock.Lock()
	defer backend.callLock.Unlock()
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	network := sidecarRosterNetworkWithLock(backend, expected)
	if network == nil || backend.status.sidecarId == nil || backend.closed || backend.ctx.Err() != nil || backend.channel == nil ||
		backend.status.state != sidecarRemoteStateOnline || backend.status.generation <= 0 || backend.status.generation < backend.generationFloor {
		return nil, sidecar.ErrMemberTeamScopeRefused
	}
	return &sidecarPairedRoster{backend: backend, owner: self, network: network.String(), generation: backend.status.generation, revision: backend.identityRevision, epoch: backend.channelEpoch, expected: expected}, nil
}

// The network that a roster of expected is read on, with the backend's state lock held.
func sidecarRosterNetworkWithLock(backend *sidecarRemoteBackend, expected string) *Id {
	if expected == "" {
		return backend.networkId
	}
	return backend.followedWithLock()
}

// Checked under the backend's call lock both before dispatch and after
// its reply. Generation and epoch also reject a logout followed by a
// new session on the very same network.
func (self *sidecarPairedRoster) current() error {
	b := self.backend
	if self.owner.isClosed() {
		return sidecar.ErrSidecarClosed
	}
	b.stateLock.Lock()
	defer b.stateLock.Unlock()
	network := sidecarRosterNetworkWithLock(b, self.expected)
	if b.channel == nil || b.channelEpoch != self.epoch || b.closed || b.ctx.Err() != nil || b.identityRevision != self.revision || network == nil || network.String() != self.network ||
		b.status.generation != self.generation || b.generationFloor > self.generation || b.status.state != sidecarRemoteStateOnline || b.status.sidecarId == nil {
		return sidecar.ErrMemberTeamScopeRefused
	}
	return nil
}

// The equality check is the only optional parameter. This method
// cannot request live management or an arbitrary remote operation.
func (self *sidecarPairedRoster) read(parent context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(parent, self.owner.settings.ReadTimeout)
	defer cancel()
	request := &sidecar.HarnessRemoteParams{Network: self.network, Operation: "list"}
	if self.expected != "" {
		raw, err := json.Marshal(map[string]string{"expected_member_id": self.expected})
		if err != nil {
			return "", err
		}
		request.Body = raw
	}
	reply := &sidecar.HarnessRemoteReply{}
	if err := self.backend.callBoundedWhile(ctx, self.backend.settings.CallTimeout, sidecar.HarnessDaemonMethodRemote, request, true, reply, self.current, self.current); err != nil {
		return "", sidecarRemoteKnown(err, sidecar.ErrMemberTeamScopeRefused)
	}
	if reply.List == nil || ctx.Err() != nil || self.owner.isClosed() {
		return "", sidecar.ErrMemberTeamScopeRefused
	}
	raw, err := json.Marshal(reply.List)
	return string(raw), err
}

// One new observation. No remembered list is used on error.
func (self *SidecarRemoteHarnesses) pairedList(expected string) (string, error) {
	view, err := self.pairedRoster(expected)
	if err != nil {
		return "", err
	}
	return view.read(self.ctx())
}

// The screen explicitly owns this subscription. Each refresh runs to
// completion before the next interval begins, even on a slow peer.
func (self *SidecarRemoteHarnesses) watchPaired(expected string, listener SidecarRemoteHarnessesListener) Sub {
	view, err := self.pairedRoster(expected)
	if err != nil {
		return newSub(func() {})
	}
	ctx, stop := context.WithCancel(self.ctx())
	go view.watch(ctx, listener, time.After)
	return newSub(stop)
}

// A lost channel, membership or authority clears the last observation
// in the UI and ends the subscription. The caller can reopen the screen.
func (self *sidecarPairedRoster) watch(ctx context.Context, listener SidecarRemoteHarnessesListener, after func(time.Duration) <-chan time.Time) {
	interval := sidecar.DefaultSshSettings().RemoteHarnessProbeInterval
	if interval <= 0 {
		return
	}
	var previous [sha256.Size]byte
	for {
		select {
		case <-ctx.Done():
			return
		case <-after(interval):
		}
		summary, err := self.read(ctx)
		if ctx.Err() != nil || self.owner.isClosed() {
			return
		}
		if err != nil {
			listener.OnChange(`{"refusal":{"code":"refused"}}`)
			return
		}
		digest := sha256.Sum256([]byte(summary))
		if digest != previous {
			previous = digest
			listener.OnChange(summary)
		}
	}
}
