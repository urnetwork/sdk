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
	// the devices that a call on this session reached, to which the way is open (openWithLock)
	open map[sidecar.Id]bool
	// how often the daemon's keys had locked as open was last looked at, and as the call under way began
	lockCount, callLockCount uint64
	// a call runs in which the person may be asked
	asks bool
	// the calls that wait for their turn
	waiting map[*sidecarTeamAgentsWait]bool
}

// A call about device that waits for its turn on the link.
type sidecarTeamAgentsWait struct {
	device sidecar.Id
	// the person's no to the way to device while the call waited, nil for none
	refused error
}

// The Sidecar's session for remote, made at its first use.
func (self *Sidecar) teamAgentsLinkOf(remote sidecarBackend) *sidecarTeamAgentsLink {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.teamAgentsLink == nil || self.teamAgentsLink.session.remote != remote {
		link := &sidecarTeamAgentsLink{turn: make(chan struct{}, 1), session: newSidecarRemoteSession(remote), open: map[sidecar.Id]bool{}, waiting: map[*sidecarTeamAgentsWait]bool{}}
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
// for.
func (self *Sidecar) teamAgentsRemote(remote sidecarBackend, device sidecar.Id, timeout time.Duration) sidecarBackend {
	return &sidecarTeamAgentsBackend{sidecarBackend: remote, link: self.teamAgentsLinkOf(remote), device: device, life: self.ctx, timeout: timeout}
}

// remote for the list of the team's sessions. While the way to a device is open it is read on the session beside the app's
// one too: what a session does is said on the session alone that it is open for. turnWait is how long the list waits for a
// call that is under way there. It may be one to a device that is gone, or one that asks the person anew, and the app's one
// session has the list then.
func (self *Sidecar) teamAgentsListRemote(remote sidecarBackend, timeout time.Duration, turnWait time.Duration) sidecarBackend {
	if !self.teamAgentsLinkHears(remote) {
		return remote
	}
	return &sidecarTeamAgentsBackend{sidecarBackend: remote, link: self.teamAgentsLinkOf(remote), life: self.ctx, timeout: timeout, turnWait: turnWait}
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
	return 0 < len(link.openWithLock()) && !link.asks
}

// The devices to which the way is open. A lock of the daemon's keys ended the person's yes. Caller holds stateLock.
func (self *sidecarTeamAgentsLink) openWithLock() map[sidecar.Id]bool {
	if remote, ok := self.session.remote.(interface{ lockCountNow() uint64 }); ok {
		if lockCount := remote.lockCountNow(); lockCount != self.lockCount {
			self.lockCount = lockCount
			clear(self.open)
		}
	}
	return self.open
}

// Whether a call about device may ask the person now; never one about no device.
func (self *sidecarTeamAgentsLink) mayAsk(device sidecar.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return device != (sidecar.Id{}) && !self.openWithLock()[device]
}

// Notes a call about device that waits for its turn, until waited.
func (self *sidecarTeamAgentsLink) wait(device sidecar.Id) *sidecarTeamAgentsWait {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	wait := &sidecarTeamAgentsWait{device: device}
	self.waiting[wait] = true
	return wait
}

// The wait is over. The person's no that came meanwhile is the call's answer: they would be asked the same again at once.
func (self *sidecarTeamAgentsLink) waited(wait *sidecarTeamAgentsWait) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.waiting, wait)
	return wait.refused
}

// Whether a call about device may ask the person, noted until the call is over; never one about no device.
func (self *sidecarTeamAgentsLink) begin(device sidecar.Id) (asks bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asks = device != (sidecar.Id{}) && !self.openWithLock()[device]
	self.callLockCount = self.lockCount
	return self.asks
}

// Notes what came of the call about device: whether the way to it is open, and the person's no to that, nil for none.
func (self *sidecarTeamAgentsLink) ended(device sidecar.Id, opened bool, refused error, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asks = false
	open := self.openWithLock()
	switch {
	case err == nil && opened && device != (sidecar.Id{}):
		if self.callLockCount == self.lockCount {
			open[device] = true
		}
	case refused != nil:
		// an earlier yes had ended
		delete(open, device)
		for wait := range self.waiting {
			if wait.device == device {
				wait.refused = refused
			}
		}
	case err != nil && !sidecarRemoteRefused(err):
		// the session closed, and the person's yes with it
		clear(open)
	}
}

// Whether result, of a call without an error, says that the way to the session's device is open: it came from the device, or
// the person opened the way to one that is away. Otherwise ur daemon says itself that one is away or that access is over:
// nobody was asked, and the person still may be.
func sidecarTeamAgentOpened(result any) bool {
	use, ok := result.(*sidecar.TeamAgentUse)
	return !ok || use.Opened || use.Work == sidecar.TeamAgentWorks || use.Work == sidecar.TeamAgentWaits
}

// ur daemon as the calls about one teammate's device reach it, or a list, about none.
type sidecarTeamAgentsBackend struct {
	sidecarBackend
	link   *sidecarTeamAgentsLink
	device sidecar.Id
	// ends with the Sidecar
	life    context.Context
	timeout time.Duration
	// how long a call waits for its turn before the app's one session has it, 0 for as long as it takes
	turnWait time.Duration
}

// See sidecarBackendNetwork.
func (self *sidecarTeamAgentsBackend) network() string {
	return sidecarBackendNetwork(self.sidecarBackend)
}

// See sidecarBackend. Only a call to a device that the way is not open to ends with ctx, which takes the prompt off the
// person's screen: any other is short, and one cut off would cost their yes.
func (self *sidecarTeamAgentsBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	var late <-chan time.Time
	if 0 < self.turnWait {
		timer := time.NewTimer(self.turnWait)
		defer timer.Stop()
		late = timer.C
	}
	wait := self.link.wait(self.device)
	select {
	case self.link.turn <- struct{}{}:
	case <-late:
		self.link.waited(wait)
		return self.sidecarBackend.call(ctx, method, params, confirmed, result)
	case <-ctx.Done():
		self.link.waited(wait)
		return ctx.Err()
	}
	defer func() { <-self.link.turn }()
	if err := self.link.waited(wait); err != nil {
		return err
	}
	asks := self.link.begin(self.device)
	during := self.life
	if asks {
		during = ctx
	}
	callCtx, cancel := context.WithTimeout(during, self.timeout)
	defer cancel()
	// the app can hear of a lock only once the person is asked anew
	stop := context.AfterFunc(ctx, func() {
		if self.link.mayAsk(self.device) {
			cancel()
		}
	})
	defer stop()
	err := self.link.session.call(callCtx, method, params, confirmed, result)
	var refusal *sidecarControlError
	var refused error
	if errors.As(err, &refusal) {
		if _, ok := sidecar.HarnessLinkRefusalIn(refusal.Message); ok {
			refused = errors.Join(errSidecarTeamAgentNotOpened, err)
		}
	}
	self.link.ended(self.device, sidecarTeamAgentOpened(result), refused, err)
	switch {
	case err == nil:
		return ctx.Err()
	case refused != nil:
		return refused
	case refusal == nil && asks && ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded):
		return errors.Join(errSidecarTeamAgentNotOpened, err)
	}
	return err
}
