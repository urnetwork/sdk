//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_agents_link.go -- how an app attached to ur daemon uses teammates' sessions (DESIGN-UI.md D-UI-81; COMPUTE
// §7.10). ur asks for this computer's unlock before the first link to a device, which may take the person minutes, and keeps
// their yes for the control session that asked alone. So one session beside the app's own, whose calls take turns, has them
// all: the app's other calls go on meanwhile, and leaving a page and coming back asks nobody again. It ends with the Sidecar.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The control session with ur daemon that teammates' sessions are used on (the file header).
type sidecarTeamAgentsLink struct {
	// one call at a time on the session
	turn    chan struct{}
	session *sidecarRemoteSession

	stateLock sync.Mutex
	// the devices that a call on this session reached, to which the way is open
	open map[sidecar.Id]bool
	// a call runs in which the person may be asked
	asks bool
}

// The Sidecar's session for remote, made at its first use.
func (self *Sidecar) teamAgentsLinkOf(remote sidecarBackend) *sidecarTeamAgentsLink {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.teamAgentsLink == nil || self.teamAgentsLink.session.remote != remote {
		link := &sidecarTeamAgentsLink{turn: make(chan struct{}, 1), session: newSidecarRemoteSession(remote), open: map[sidecar.Id]bool{}}
		context.AfterFunc(self.ctx, link.end)
		if former := self.teamAgentsLink; former != nil {
			go former.end()
		}
		self.teamAgentsLink = link
	}
	return self.teamAgentsLink
}

// Closes the session, after a call that is under way.
func (self *sidecarTeamAgentsLink) end() {
	self.turn <- struct{}{}
	defer func() { <-self.turn }()
	self.session.close()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.open)
}

// remote for a call about a teammate's session on device: on the session beside the app's one, timeout how long it is waited
// for and askTimeout where the person may be asked. A list, of the zero device, is read there too while the way to a device
// is open: what a session does is said on the session alone that it is open for.
func (self *Sidecar) teamAgentsRemote(remote sidecarBackend, device sidecar.Id, timeout time.Duration, askTimeout time.Duration) sidecarBackend {
	if device == (sidecar.Id{}) && !self.teamAgentsLinkHears(remote) {
		return remote
	}
	return &sidecarTeamAgentsBackend{
		sidecarBackend: remote, link: self.teamAgentsLinkOf(remote), device: device, life: self.ctx, timeout: timeout, askTimeout: askTimeout,
	}
}

// Whether the Sidecar has a session with remote that the way to a device is open for, and nobody is asked on it now.
func (self *Sidecar) teamAgentsLinkHears(remote sidecarBackend) bool {
	self.stateLock.Lock()
	link := self.teamAgentsLink
	self.stateLock.Unlock()
	if link == nil || link.session.remote != remote {
		return false
	}
	link.stateLock.Lock()
	defer link.stateLock.Unlock()
	return 0 < len(link.open) && !link.asks
}

// Whether a call about device may ask the person, noted until the call is over; never one about no device.
func (self *sidecarTeamAgentsLink) begin(device sidecar.Id) (asks bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asks = device != (sidecar.Id{}) && !self.open[device]
	return self.asks
}

// Notes what came of the call about device, whether it reached the device.
func (self *sidecarTeamAgentsLink) ended(device sidecar.Id, reached bool, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asks = false
	switch {
	case err == nil && reached && device != (sidecar.Id{}):
		self.open[device] = true
	case err != nil && !sidecarRemoteRefused(err):
		// the session closed, and the person's yes with it
		clear(self.open)
	}
}

// Whether result, of a call without an error, came from the session's device. Of one that is away, and of access that is over,
// ur daemon says so itself: nobody was asked, and the person still may be.
func sidecarTeamAgentReached(result any) bool {
	use, ok := result.(*sidecar.TeamAgentUse)
	return !ok || use.Work == sidecar.TeamAgentWorks || use.Work == sidecar.TeamAgentWaits
}

// ur daemon as the calls about one teammate's device reach it, or those about none.
type sidecarTeamAgentsBackend struct {
	sidecarBackend
	link   *sidecarTeamAgentsLink
	device sidecar.Id
	// ends with the Sidecar
	life context.Context
	// how long a call is waited for, and one in which the person may be asked
	timeout    time.Duration
	askTimeout time.Duration
}

// See sidecarBackendNetwork.
func (self *sidecarTeamAgentsBackend) network() string {
	return sidecarBackendNetwork(self.sidecarBackend)
}

// See sidecarBackend. Only a call in which the person may be asked ends with ctx, which takes the prompt off their screen:
// any other is short, and one cut off would cost their yes.
func (self *sidecarTeamAgentsBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	select {
	case self.link.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-self.link.turn }()
	asks := self.link.begin(self.device)
	during, timeout := self.life, self.timeout
	if asks {
		during, timeout = ctx, self.askTimeout
	}
	callCtx, cancel := context.WithTimeout(during, timeout)
	defer cancel()
	err := self.link.session.call(callCtx, method, params, confirmed, result)
	self.link.ended(self.device, sidecarTeamAgentReached(result), err)
	var refusal *sidecarControlError
	switch {
	case err == nil:
		return ctx.Err()
	case errors.As(err, &refusal):
		if _, refused := sidecar.HarnessLinkRefusalIn(refusal.Message); refused {
			return errors.Join(errSidecarTeamAgentNotOpened, err)
		}
	case asks && ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded):
		return errors.Join(errSidecarTeamAgentNotOpened, err)
	}
	return err
}
