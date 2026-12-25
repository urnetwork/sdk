//go:build !ios_extension && !js

// When a desktop app hands its VPN component the daemon's Community pages again (sidecar_remote_forward_community.go;
// §18.6's community row; D-SDK-35): a local core tells the witness loop at once that the component may lack something,
// and here that core is `ur daemon`'s, so the app waits in a call of it (bridge.forwarding.changes) and wakes the loop
// when it answers. Without it a name given or a rule changed on another device reached the component at the next
// witness, up to WitnessInterval later.
//
//	when      from the first hand whose component follows a Community network until the Sidecar closes, on a control
//	          session of its own, since the shared one carries the app's other calls meanwhile
//	again     a session that ended is dialed again after a wait, and one that began anew wakes the loop once, for what
//	          it may have missed
//	older     a daemon from before the method is asked once, and its component waits for each witness as it did
//
// Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"
)

// The daemon's method, by the name it registers it under.
const sidecarControlMethodForwardingChanges = "bridge.forwarding.changes"

// bridge.forwarding.changes' params and reply: the change last answered, and the one now.
type sidecarControlForwardingChangesParams struct {
	Network string `json:"network,omitempty"`
	After   uint64 `json:"after,omitempty"`
}

type sidecarControlForwardingChangesReply struct {
	Change uint64 `json:"change"`
}

// Starts the wait for the daemon's changes (the file's when row), once until ctx ends. ctx is the witness loop's.
func (self *Sidecar) followForwardingCommunity(ctx context.Context) {
	forwarding := self.forwardingState()
	backend, err := self.remoteForwarding()
	if err != nil {
		return
	}
	forwarding.stateLock.Lock()
	defer forwarding.stateLock.Unlock()
	if forwarding.communityFollowed || forwarding.stopped || ctx.Err() != nil {
		return
	}
	forwarding.communityFollowed = true
	go func() {
		defer func() {
			forwarding.stateLock.Lock()
			defer forwarding.stateLock.Unlock()
			forwarding.communityFollowed = false
		}()
		backend.followForwardingChanges(ctx, forwarding.wakeLoop)
	}()
}

// Calls changed at each moment the daemon's sidecar may hold something the component lacks, until ctx or the backend ends
// or the daemon turns out not to know the method.
func (self *sidecarRemoteBackend) followForwardingChanges(ctx context.Context, changed func()) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	backoff := self.settings.EventReconnectMinTimeout
	var session sidecarControlChannel
	defer func() {
		if session != nil {
			session.close()
		}
	}()
	after, known := uint64(0), false
	wait := func() error {
		callCtx, cancel := context.WithTimeout(ctx, self.settings.EventWaitTimeout+self.settings.CallTimeout)
		defer cancel()
		if session == nil {
			dialed, err := self.dialOwn(callCtx)
			if err != nil {
				return err
			}
			// a change may have come while no session waited, and another daemon counts anew
			session, after, known = dialed, 0, false
		}
		reply := &sidecarControlForwardingChangesReply{}
		if err := session.call(callCtx, sidecarControlMethodForwardingChanges, &sidecarControlForwardingChangesParams{Network: self.network(), After: after},
			false, reply); err != nil {
			return err
		}
		if !known || reply.Change != after {
			changed()
		}
		after, known = reply.Change, true
		return nil
	}
	for ctx.Err() == nil {
		err := wait()
		if err == nil {
			backoff = self.settings.EventReconnectMinTimeout
			continue
		}
		var refusal *sidecarControlError
		if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
			return
		}
		if session != nil {
			session.close()
			session = nil
		}
		reconnect := connect.NewPacedReconnect(backoff)
		backoff = min(2*backoff, max(self.settings.EventReconnectMaxTimeout, time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-reconnect.After():
		}
	}
}
