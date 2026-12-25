//go:build !ios_extension && !js

// The Community hand-off of a remote-mode app (sidecar_forward_setup.go's community row; STORAGE-814 T62; D-SDK-35;
// §18.6's community row): the network's store is ur daemon's, which reaches the app's VPN component through the app
// alone, so the app takes the daemon's pages one at a time, hands each to its component and answers where the component
// stands (bridge.forwarding.community), on a control session of its own, since a page may wait for the daemon's store
// and the shared session answers nothing else meanwhile. The app reads no page and keeps none.
//
//	follow    once a component follows a Community network, a second session waits in the daemon for the next moment the
//	          component may lack something (bridge.forwarding.changes) and wakes the witness loop at it, as a local core's
//	          callback does. It dials again after a wait where its session ended, and a session that began anew wakes the
//	          loop once, for what it may have missed
//	older     a daemon that knows neither method hands nothing, and the component waits as it did before them
//
// Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The daemon's Community methods, by the names it registers them under.
const (
	sidecarControlMethodForwardingCommunity = "bridge.forwarding.community"
	sidecarControlMethodForwardingChanges   = "bridge.forwarding.changes"
)

// bridge.forwarding.community's params: the run the last reply named, and where the component stands after its page,
// absent where the component did not take it.
type sidecarControlForwardingCommunityParams struct {
	Network  string                                     `json:"network,omitempty"`
	Run      string                                     `json:"run,omitempty"`
	Standing *sidecarControlForwardingCommunityStanding `json:"standing,omitempty"`
}

// A component's standing, as DeviceRemoteForwardingCommunityStanding holds it.
type sidecarControlForwardingCommunityStanding struct {
	Community        bool     `json:"community,omitempty"`
	Hosted           bool     `json:"hosted,omitempty"`
	Tip              []byte   `json:"tip,omitempty"`
	Heads            [][]byte `json:"heads,omitempty"`
	Wanted           []byte   `json:"wanted,omitempty"`
	NewestGeneration uint64   `json:"newest_generation,omitempty"`
	PageByteCount    int64    `json:"page_byte_count,omitempty"`
}

// One page, as DeviceRemoteForwardingCommunity holds it.
type sidecarControlForwardingCommunityPage struct {
	SignedGenesis []byte   `json:"signed_genesis,omitempty"`
	Entries       [][]byte `json:"entries,omitempty"`
	Rows          [][]byte `json:"rows,omitempty"`
	Heads         [][]byte `json:"heads,omitempty"`
	Gkm           [][]byte `json:"gkm,omitempty"`
	GkmGroup      []byte   `json:"gkm_group,omitempty"`
	Paired        [][]byte `json:"paired,omitempty"`
}

// bridge.forwarding.community's reply: a page to hand, or the run's end with the parts that did not go.
type sidecarControlForwardingCommunityReply struct {
	Run        string                                 `json:"run"`
	Page       *sidecarControlForwardingCommunityPage `json:"page,omitempty"`
	Done       bool                                   `json:"done,omitempty"`
	Incomplete []string                               `json:"incomplete,omitempty"`
}

// bridge.forwarding.changes' params and reply: the change last answered, and the one now.
type sidecarControlForwardingChangesParams struct {
	Network string `json:"network,omitempty"`
	After   uint64 `json:"after,omitempty"`
}

type sidecarControlForwardingChangesReply struct {
	Change uint64 `json:"change"`
}

// Whether err is a daemon's answer that it knows no such method.
func sidecarControlMethodUnknown(err error) bool {
	var refusal *sidecarControlError
	return errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound
}

// One run of the daemon's pages to channel for networkId (the file's comment), as Sidecar.HandForwardingCommunity's: a page
// the component did not take leaves the other parts to go, and its error comes with the result. Nil and no error from an
// older daemon.
func (self *Sidecar) relayForwardingCommunity(ctx context.Context, channel deviceForwardingCommunityChannel, networkId sidecar.Id) (*sidecar.ForwardingCommunityHandResult, error) {
	backend, err := self.remoteForwarding()
	if err != nil {
		return nil, err
	}
	runTimeout := sidecar.DefaultForwardingCommunityHandSettings().RunTimeout
	if settings := self.forwardingState().settings.Community; settings != nil {
		runTimeout = settings.RunTimeout
	}
	// the daemon ends its run at its own bound and says what did not go; past both it is not answering
	ctx, cancel := context.WithTimeout(ctx, runTimeout+backend.settings.CallTimeout)
	defer cancel()
	session, err := backend.dialOwn(ctx)
	if err != nil {
		return nil, errors.Join(errSidecarRemoteOffline, err)
	}
	// ends the daemon's run too, where it is still under way
	defer session.close()
	result := &sidecar.ForwardingCommunityHandResult{}
	params := &sidecarControlForwardingCommunityParams{Network: backend.network()}
	var untaken error
	for {
		reply := &sidecarControlForwardingCommunityReply{}
		if err := session.call(ctx, sidecarControlMethodForwardingCommunity, params, false, reply); err != nil {
			if sidecarControlMethodUnknown(err) {
				return nil, nil
			}
			return result, err
		}
		if reply.Done {
			result.Incomplete = reply.Incomplete
			if 0 < len(result.Incomplete) {
				return result, errors.Join(fmt.Errorf("%w: %v", sidecar.ErrForwardingCommunityIncomplete, result.Incomplete), untaken)
			}
			return result, nil
		}
		if reply.Page == nil || reply.Run == "" {
			return result, errors.New("the daemon answered neither a Community page nor its run's end")
		}
		page := reply.Page
		carried, err := channel.forwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: connect.Id(networkId), SignedGenesis: page.SignedGenesis,
			Entries: page.Entries, Rows: page.Rows, Heads: page.Heads, Gkm: page.Gkm, GkmGroup: page.GkmGroup, Paired: page.Paired})
		params = &sidecarControlForwardingCommunityParams{Network: params.Network, Run: reply.Run}
		if err == nil {
			var standing *sidecar.ForwarderCommunityStanding
			if standing, err = deviceForwardCommunityStandingOf(carried); err == nil {
				result.Standing = standing
				params.Standing = &sidecarControlForwardingCommunityStanding{Community: carried.Community, Hosted: carried.Hosted, Tip: carried.Tip,
					Heads: carried.Heads, Wanted: carried.Wanted, NewestGeneration: carried.NewestGeneration, PageByteCount: carried.PageByteCount}
			}
		}
		if err != nil {
			if result.Standing == nil {
				// it did not even say where it stands
				return result, err
			}
			untaken = err
		}
	}
}

// Starts the wait for the daemon's changes (the file's follow row), once until ctx ends. ctx is the witness loop's.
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
		if sidecarControlMethodUnknown(err) {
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
