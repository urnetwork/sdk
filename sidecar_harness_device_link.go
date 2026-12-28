//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_harness_device_link.go -- the person's other devices from a SidecarHarness (DESIGN-UI.md T2 and T9; COMPUTE
// §7.10). An app attached to ur daemon has one control session of its own with it for each device that it opened. ur
// asks the person for this computer's unlock before the first link to a device, which may take them minutes, and keeps
// the answer for that session alone: so the app's other calls go on meanwhile, and leaving a page and coming back asks
// nobody again. The session ends with the sign-in it was opened under and with the Sidecar.
//
// An app that runs the sidecar itself asks nobody: the person's tap is enough there. Whose device it is, both check.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The longest that a call waits in which ur asks the person: the prompt's own 2 minutes, and what comes before and
// after it.
const sidecarHarnessPermitTimeout = 150 * time.Second

// The longest that any other call of a device's session takes, as the app's other calls (SidecarRemoteSettings).
const sidecarHarnessDeviceCallTimeout = 30 * time.Second

// How long after a sign-out a session with nothing left to do is still open.
const sidecarHarnessDeviceMemberInterval = 5 * time.Second

// The member in whose name a device is opened.
type sidecarHarnessMember struct {
	id sidecar.Id
	// whether they are signed in here still, nil for one that the caller watches
	current func() bool
}

func (self *sidecarHarnessMember) stands() bool {
	return self.current == nil || self.current()
}

// Whether harness is one of the person's devices.
func sidecarHarnessIsDevice(harness string) bool {
	return strings.HasPrefix(harness, sidecarSessionHolderDevice)
}

// One device's own control session with ur daemon.
type sidecarHarnessDeviceLink struct {
	member  *sidecarHarnessMember
	network string
	// one call at a time, for the two below
	turn    chan struct{}
	session *sidecarRemoteSession
	ended   bool
	// closed with it
	done chan struct{}
}

func (self *sidecarHarnessDeviceLink) call(ctx context.Context, timeout time.Duration, request *sidecar.HarnessRemoteParams, reply *sidecar.HarnessRemoteReply) error {
	select {
	case self.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-self.turn }()
	if self.ended || !self.member.stands() {
		self.endInTurn()
		return errSidecarViewLeft
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return self.session.call(callCtx, sidecar.HarnessDaemonMethodRemote, request, true, reply)
}

func (self *sidecarHarnessDeviceLink) endInTurn() {
	if !self.ended {
		self.ended = true
		self.session.close()
		close(self.done)
	}
}

// Closes it, after a call that is under way.
func (self *sidecarHarnessDeviceLink) end() {
	self.turn <- struct{}{}
	defer func() { <-self.turn }()
	self.endInTurn()
}

// Ends link with the sign-in it was opened under, or with the Sidecar.
func (self *SidecarHarness) watchDeviceLink(link *sidecarHarnessDeviceLink) {
	defer link.end()
	for link.member.stands() {
		select {
		case <-self.ctx().Done():
			return
		case <-link.done:
			return
		case <-self.clock.After(sidecarHarnessDeviceMemberInterval):
		}
	}
}

// The network that ur is on, which an app that never paired this ur knows from its status alone.
func (self *SidecarHarness) followedNetwork() string {
	backend, ok := self.remote().(*sidecarRemoteBackend)
	if !ok {
		return self.network()
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if followed := backend.followedWithLock(); followed != nil {
		return followed.String()
	}
	return ""
}

// The session for view's device: the one that is open, else a new one, in place of one of another sign-in or network.
func (self *SidecarHarness) deviceLink(state *sidecarManagedHarnesses, view *sidecarManagedHarness) *sidecarHarnessDeviceLink {
	network := self.followedNetwork()
	state.lock.Lock()
	defer state.lock.Unlock()
	link := state.devices[view.name]
	if link != nil && link.member.id == view.member.id && link.network == network && link.member.stands() {
		select {
		case <-link.done:
		default:
			return link
		}
	}
	if link != nil {
		go link.end()
	}
	link = &sidecarHarnessDeviceLink{
		member:  view.member,
		network: network,
		turn:    make(chan struct{}, 1),
		session: newSidecarRemoteSession(self.remote()),
		done:    make(chan struct{}),
	}
	state.devices[view.name] = link
	go self.watchDeviceLink(link)
	return link
}

// One call for a view of a device over ur daemon. Only the asking ends with ctx, which closes the session and so takes
// the prompt off the screen: any other call is short, and one cut off would cost the person's permission.
func (self *SidecarHarness) deviceCall(ctx context.Context, view *sidecarManagedHarness, request *sidecar.HarnessRemoteParams, reply *sidecar.HarnessRemoteReply) error {
	if view.member == nil {
		return &sidecarReadError{id: SidecarReadNotAllowed}
	}
	state := self.management()
	if request.Operation == sidecar.HarnessRemotePermit {
		view.device = self.deviceLink(state, view)
	}
	if view.device == nil {
		return errSidecarHarnessAgent
	}
	request.Network = view.device.network
	if request.Operation == sidecar.HarnessRemotePermit {
		return view.device.call(ctx, sidecarHarnessPermitTimeout, request, reply)
	}
	err := view.device.call(self.ctx(), sidecarHarnessDeviceCallTimeout, request, reply)
	if err == nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Asks for the person's permission to open view's device, in the name of the member it is opened for, until ctx or the
// view ends. Nothing is locked meanwhile.
func (self *SidecarHarness) permit(ctx context.Context, view *sidecarManagedHarness) error {
	asking, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(view.life, cancel)
	defer stop()
	_, err := self.managedCall(asking, view, sidecar.HarnessRemotePermit, nil)
	if err == nil {
		err = asking.Err()
	}
	return err
}

// Asks as permit does, and Unmanage takes it back.
func (self *SidecarHarness) permitManaged(ctx context.Context, state *sidecarManagedHarnesses, view *sidecarManagedHarness) error {
	state.lock.Lock()
	state.asking[view] = true
	state.lock.Unlock()
	defer func() {
		state.lock.Lock()
		defer state.lock.Unlock()
		delete(state.asking, view)
	}()
	return self.permit(ctx, view)
}

// The member that a screen is shown for, nil where it knows nobody.
func sidecarHarnessMemberOf(member sidecarViewMember) *sidecarHarnessMember {
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		return &sidecarHarnessMember{id: signedIn.person.memberId, current: signedIn.current}
	}
	return nil
}

// Opens a thread's own view (sidecar_harness_thread_link.go), of a device with the person's permission. The thread's own
// end takes the question back, and no other screen's.
func (self *SidecarHarness) openThreadCall(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
	if view.member != nil {
		if err := self.permit(ctx, view); err != nil {
			return nil, sidecarHarnessLinkError(err)
		}
	}
	reply, err := self.managedCall(ctx, view, operation, body)
	return reply, sidecarHarnessLinkError(err)
}

// Takes back what the person is still asked about harness.
func (self *sidecarManagedHarnesses) dropAsking(harness string) {
	self.lock.Lock()
	defer self.lock.Unlock()
	for view := range self.asking {
		if view.name == harness {
			view.stop()
		}
	}
}

// Manage in the name of the member the app is signed in as. ur daemon opens a device for no app that does not say, since
// a team is one network of several people.
func (self *SidecarHarness) ManageForMember(expectedMemberId string, harness string) error {
	return traceWithError(func() error {
		id, err := sidecar.ParseId(expectedMemberId)
		if err != nil || id == (sidecar.Id{}) || id.String() != expectedMemberId {
			return errSidecarHarnessRequest
		}
		_, err = self.openManagedRoute(self.ctx(), &sidecarHarnessMember{id: id}, harness, "", false, nil)
		return err
	})
}

// Attach in the name of the member the app is signed in as, for the reason ManageForMember gives. The person unlocks this
// computer before the first link to a device, as for a join. While the session is open, the agents of this computer's own
// ur may start steps of their plans on that device.
func (self *SidecarHarness) AttachForMember(expectedMemberId string, harness string, sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		member, err := sidecar.ParseId(expectedMemberId)
		if err != nil || member == (sidecar.Id{}) || member.String() != expectedMemberId {
			return "", errSidecarHarnessRequest
		}
		session, err := sidecar.ParseId(sessionId)
		if err != nil || session == (sidecar.Id{}) || session.String() != sessionId {
			return "", errSidecarHarnessRequest
		}
		return self.openManagedRoute(self.ctx(), &sidecarHarnessMember{id: member}, harness, sessionId, false, nil)
	})
}

// Join in the name of member, until ctx ends.
func (self *SidecarHarness) joinFor(ctx context.Context, member *sidecarHarnessMember, harness string, sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if !sidecarHarnessJoinable(harness, sessionId) {
			return "", errSidecarHarnessRequest
		}
		return self.openManagedRoute(ctx, member, harness, sessionId, true, nil)
	})
}

// Whether a join names one device and one session, each by its id.
func sidecarHarnessJoinable(harness string, sessionId string) bool {
	id, err := sidecar.ParseId(sessionId)
	if err != nil || id == (sidecar.Id{}) || id.String() != sessionId {
		return false
	}
	device, ok := strings.CutPrefix(harness, sidecarSessionHolderDevice)
	holder, err := sidecar.ParseId(device)
	return ok && err == nil && holder != (sidecar.Id{}) && holder.String() == device
}

// Why ur daemon or this device opened no link to a device, as an id a screen has words for: a SidecarHarnessDeniedBy*
// or SidecarUnlock* value, SidecarErrorUnsupported from an older ur, or SidecarReadNotAllowed for a ur of another
// member's. Any other error stands as it is.
func sidecarHarnessLinkError(err error) error {
	var refusal *sidecar.HarnessLinkRefusal
	var refused *sidecarControlError
	if !errors.As(err, &refusal) && errors.As(err, &refused) {
		refusal, _ = sidecar.HarnessLinkRefusalIn(refused.Message)
	}
	switch {
	case err == nil:
		return nil
	case refusal != nil:
		if id := sidecarHarnessLinkId(refusal.Reason); id != "" {
			return &sidecarReadError{id: id}
		}
	case errors.Is(sidecarRemoteKnown(err, sidecar.ErrMemberTeamScopeRefused), sidecar.ErrMemberTeamScopeRefused):
		return &sidecarReadError{id: SidecarReadNotAllowed}
	case errors.Is(err, errSidecarRemoteNoMethod), refused != nil && strings.Contains(refused.Message, "do not decode"):
		return &sidecarReadError{id: SidecarErrorUnsupported}
	}
	return err
}

// The id of a core's reason, "" for one that this app does not know. An unlock's that it does not know reads as a prompt
// that failed.
func sidecarHarnessLinkId(reason string) string {
	unlock, ok := strings.CutPrefix(reason, sidecar.HarnessLinkUnlockPrefix)
	if !ok {
		return sidecarHarnessDeniedByOf(reason)
	}
	if id := "UNLOCK_" + strings.ToUpper(unlock); SidecarUnlockKindOf(id) != SidecarUnlockKindNone {
		return id
	}
	return SidecarUnlockFailed
}
