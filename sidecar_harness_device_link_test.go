//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The person's other devices from a SidecarHarness: what both backends answer over one core, and an app's own session
// with a real ur daemon socket for each device, with a scripted device behind it.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

// ur daemon's side of one device, as the core keeps it: a permission and its view are one connection's.
type testLinkDevice struct {
	networkId sidecar.Id
	memberId  sidecar.Id
	agent     sidecar.HarnessManageAgent

	stateLock sync.Mutex
	// how many times the person was asked, and why they were asked in vain
	asked  int
	reason string
	// the prompt stands until it closes, nil for a person who answers at once
	answered chan struct{}
	// a prompt is on the screen, and one was taken off it unanswered
	standing  chan struct{}
	takenBack chan struct{}
	// each connection's view, by the channel that closes with it
	permitted map[<-chan struct{}]string
	// the views that a join opened: every answer of a view says whether it is one
	joined   map[string]bool
	commands []string
	wrong    []string
}

func newTestLinkDevice(networkId sidecar.Id) *testLinkDevice {
	return &testLinkDevice{
		networkId: networkId,
		memberId:  sidecar.NewId(),
		agent:     sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()},
		standing:  make(chan struct{}, 8),
		takenBack: make(chan struct{}, 8),
		permitted: map[<-chan struct{}]string{},
		joined:    map[string]bool{},
	}
}

func (self *testLinkDevice) method() *sidecar.DaemonMethod {
	return &sidecar.DaemonMethod{Name: sidecar.HarnessDaemonMethodRemote, Network: true, Confirm: true, Handler: self.serve}
}

func (self *testLinkDevice) refuse(why string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.wrong = append(self.wrong, why)
	return sidecar.ErrHarnessRpcRefused
}

func (self *testLinkDevice) serve(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
	params := &sidecar.HarnessRemoteParams{}
	if err := json.Unmarshal(call.Params, params); err != nil {
		return nil, err
	}
	if params.Network != self.networkId.String() || !strings.HasPrefix(params.Harness, sidecarSessionHolderDevice) {
		return nil, self.refuse(params.Operation + " elsewhere")
	}
	if params.View == "" && params.Operation != "unmanage" {
		if params.ExpectedMemberId == nil {
			return nil, self.refuse(params.Operation + " for nobody named")
		}
		if *params.ExpectedMemberId != self.memberId {
			return nil, sidecar.ErrMemberTeamScopeRefused
		}
	}
	if params.Operation == sidecar.HarnessRemotePermit {
		return self.permit(ctx, call)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	view, permitted := self.permitted[call.SessionDone]
	if !permitted {
		return nil, sidecar.ErrHarnessRpcRefused
	}
	reply := &sidecar.HarnessRemoteReply{Joined: self.joined[view]}
	switch params.Operation {
	case "join":
		view = sidecar.NewId().String()
		self.permitted[call.SessionDone], self.joined[view] = view, true
		reply.Joined = true
		reply.View, reply.Agent, reply.Agents = view, self.agent.Id.String(), []sidecar.HarnessManageAgent{self.agent}
	case "attach":
		var body struct {
			Session string `json:"session"`
		}
		if json.Unmarshal(params.Body, &body) != nil || body.Session != self.agent.Run.String() {
			return nil, sidecar.ErrHarnessRpcRefused
		}
		if params.View == "" {
			view = sidecar.NewId().String()
			self.permitted[call.SessionDone] = view
		}
		reply.Joined, reply.View, reply.Agent, reply.Agents = false, view, self.agent.Id.String(), []sidecar.HarnessManageAgent{self.agent}
	case "manage":
		view = sidecar.NewId().String()
		self.permitted[call.SessionDone] = view
		reply.Joined, reply.View, reply.Agents = false, view, []sidecar.HarnessManageAgent{self.agent}
	case "command":
		command := &sidecar.HarnessRemoteCommand{}
		if params.View == "" || params.View != view || json.Unmarshal(params.Body, command) != nil {
			return nil, sidecar.ErrHarnessRpcRefused
		}
		self.commands = append(self.commands, command.Text)
	case "watch", "events":
		if params.View == "" || params.View != view {
			return nil, sidecar.ErrHarnessRpcRefused
		}
	case "unmanage":
		self.permitted[call.SessionDone] = ""
	}
	return reply, nil
}

// Asks the person unless they said yes on this connection, and takes the prompt back when it goes.
func (self *testLinkDevice) permit(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
	known, answered := func() (bool, chan struct{}) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		_, known := self.permitted[call.SessionDone]
		if !known {
			self.asked += 1
		}
		return known, self.answered
	}()
	if known {
		return &sidecar.HarnessRemoteReply{}, nil
	}
	if answered != nil {
		self.standing <- struct{}{}
		select {
		case <-answered:
		case <-call.SessionDone:
			self.takenBack <- struct{}{}
			return nil, sidecar.ErrHarnessRpcRefused
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.reason != "" {
		return nil, &sidecar.HarnessLinkRefusal{Reason: self.reason}
	}
	self.permitted[call.SessionDone] = ""
	return &sidecar.HarnessRemoteReply{}, nil
}

func (self *testLinkDevice) set(change func(device *testLinkDevice)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testLinkDevice) askedCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.asked
}

// The one connection that a permission stands on.
func (self *testLinkDevice) connection(t *testing.T) <-chan struct{} {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for done := range self.permitted {
		select {
		case <-done:
		default:
			return done
		}
	}
	t.Fatal("no connection stands")
	return nil
}

func awaitTestLink(t *testing.T, ctx context.Context, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("no end of the wait for " + what)
	}
}

// An app on a real ur daemon socket, with a device behind it.
type testLinkWorld struct {
	device  *testLinkDevice
	backend *sidecarRemoteBackend
	harness *SidecarHarness
	name    string
	run     string
	// ends the app's Sidecar
	end context.CancelFunc
}

func newTestLinkWorld(t *testing.T, ctx context.Context) *testLinkWorld {
	t.Helper()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	core := owner.local.Core()
	device := newTestLinkDevice(*core.NetworkId())
	_, backend := newTestDaemonPair(t, core, []*sidecar.DaemonMethod{device.method()})
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	life, end := context.WithCancel(ctx)
	t.Cleanup(end)
	return &testLinkWorld{
		device:  device,
		backend: backend,
		harness: newSidecarHarnessOver(&sidecarComputeArgs{ctx: life, remote: backend}, nil, &sidecarHarnessHost{}, nil),
		name:    sidecarSessionHolderDevice + sidecar.NewId().String(),
		run:     device.agent.Run.String(),
		end:     end,
	}
}

func (self *testLinkWorld) member() *sidecarHarnessMember {
	return &sidecarHarnessMember{id: self.device.memberId}
}

// Runs act until it says anything but that the member isn't allowed, or ctx ends. The member's scope is read without
// waiting for a lock, and refused where the configuration changes at that instant, as a new enrollment's still does.
func testUntilAllowed(ctx context.Context, act func() error) error {
	for {
		err := act()
		if sidecarErrorIdOf(err) != SidecarReadNotAllowed || sidecarViewWait(ctx, testTeamEnrolledReadPause) != nil {
			return err
		}
	}
}

func TestSidecarHarnessDeviceLinksAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	core := owner.local.Core()
	_, backend := newTestDaemonPair(t, core, sidecar.HarnessDaemonMethods(func() []sidecar.DaemonNetwork {
		return []sidecar.DaemonNetwork{{NetworkId: *core.NetworkId(), Sidecar: core}}
	}))
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string]*sidecarComputeArgs{"local": {ctx: ctx, local: core}, "daemon": {ctx: ctx, remote: backend}} {
		harness := newSidecarHarnessOver(args, nil, &sidecarHarnessHost{}, nil)
		device, run := sidecarSessionHolderDevice+sidecar.NewId().String(), sidecar.NewId().String()
		// somebody else's app on this computer
		_, err := harness.joinFor(ctx, &sidecarHarnessMember{id: sidecar.NewId()}, device, run)
		if id := sidecarErrorIdOf(err); id != SidecarReadNotAllowed {
			t.Errorf("%s: another member's join says %q, %v", name, id, err)
		}
		if err := harness.ManageForMember(sidecar.NewId().String(), device); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
			t.Errorf("%s: another member's management: %v", name, err)
		}
		if _, err := harness.AttachForMember(sidecar.NewId().String(), device, run); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
			t.Errorf("%s: another member's session: %v", name, err)
		}
		// a device that is not the member's
		agent := ""
		err = testUntilAllowed(ctx, func() (err error) {
			agent, err = harness.joinFor(ctx, &sidecarHarnessMember{id: owner.memberId}, device, run)
			return err
		})
		if agent != "" || err == nil || sidecarErrorIdOf(err) != "" {
			t.Errorf("%s: a join of no device of theirs: %q, %v", name, agent, err)
		}
		err = testUntilAllowed(ctx, func() error { return harness.ManageForMember(owner.memberId.String(), device) })
		if err == nil || sidecarErrorIdOf(err) != "" {
			t.Errorf("%s: the management of no device of theirs: %v", name, err)
		}
		if err := harness.ManageForMember("", device); !errors.Is(err, errSidecarHarnessRequest) {
			t.Errorf("%s: nobody's management: %v", name, err)
		}
		if _, err := harness.AttachForMember("", device, run); !errors.Is(err, errSidecarHarnessRequest) {
			t.Errorf("%s: nobody's session: %v", name, err)
		}
	}
}

// The person is asked on the device's own session, once: the app's other calls go on meanwhile, and leaving the page
// and coming back asks nobody.
func TestSidecarHarnessDeviceLinkAsksOnceBesideTheAppsCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestLinkWorld(t, ctx)
	answered := make(chan struct{})
	world.device.answered = answered
	joined := make(chan error, 1)
	go func() {
		_, err := world.harness.joinFor(ctx, world.member(), world.name, world.run)
		joined <- err
	}()
	awaitTestLink(t, ctx, "the prompt", world.device.standing)
	if err := world.backend.refresh(ctx); err != nil {
		t.Errorf("the app's own call while the person is asked: %v", err)
	}
	close(answered)
	if err := <-joined; err != nil {
		t.Fatal(err)
	}
	agent := world.device.agent.Id.String()
	if err := world.harness.Prompt(agent, "run the tests"); err != nil {
		t.Errorf("a prompt: %v", err)
	}
	if err := world.harness.Watch(world.name, "{}"); err != nil {
		t.Errorf("a watch: %v", err)
	}
	connection := world.device.connection(t)
	world.harness.Unmanage(world.name)
	if err := world.harness.Prompt(agent, "late"); err == nil {
		t.Error("a prompt after the person left")
	}
	if err := world.harness.ManageForMember(world.device.memberId.String(), world.name); err != nil {
		t.Errorf("the device again: %v", err)
	}
	if count := world.device.askedCount(); count != 1 {
		t.Errorf("the person was asked %d times", count)
	}
	if connection != world.device.connection(t) {
		t.Error("another session was opened for the device")
	}
	if !slices.Equal(world.device.commands, []string{"run the tests"}) || len(world.device.wrong) != 0 {
		t.Errorf("the device got %q, refused %q", world.device.commands, world.device.wrong)
	}
	world.end()
	awaitTestLink(t, ctx, "the session's end with the Sidecar", connection)
}

// A whole session of a device opens as a join does: in the member's name, and after the person was asked, once for the
// device. A caller that names nobody, or whose person said no, gets nothing.
func TestSidecarHarnessDeviceSessionAttachesWithThePersonsPermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestLinkWorld(t, ctx)
	member := world.device.memberId.String()
	if _, err := world.harness.Attach(world.name, world.run); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
		t.Errorf("a session opened in nobody's name: %v", err)
	}
	if _, err := world.harness.AttachForMember(sidecar.NewId().String(), world.name, world.run); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
		t.Errorf("a session opened in another member's name: %v", err)
	}
	world.device.set(func(device *testLinkDevice) { device.reason = sidecar.HarnessLinkUnlockPrefix + "timed_out" })
	if agent, err := world.harness.AttachForMember(member, world.name, world.run); agent != "" || sidecarErrorIdOf(err) != SidecarUnlockTimedOut {
		t.Errorf("a session the person was asked for in vain: %q, %v", agent, err)
	}
	world.device.set(func(device *testLinkDevice) { device.reason = "" })
	asked := world.device.askedCount()
	agent, err := world.harness.AttachForMember(member, world.name, world.run)
	if err != nil || agent != world.device.agent.Id.String() {
		t.Fatalf("the person's own session: %q, %v", agent, err)
	}
	if err := world.harness.Prompt(agent, "run the tests"); err != nil {
		t.Errorf("a prompt: %v", err)
	}
	if again, err := world.harness.AttachForMember(member, world.name, world.run); err != nil || again != agent {
		t.Errorf("the same session again: %q, %v", again, err)
	}
	if count := world.device.askedCount(); count != asked+1 {
		t.Errorf("the person was asked %d times more", count-asked)
	}
	if !slices.Equal(world.device.commands, []string{"run the tests"}) {
		t.Errorf("the device got %q", world.device.commands)
	}
	world.end()
}

// Leaving takes the prompt off the screen, and the next time asks again.
func TestSidecarHarnessDeviceLinkLeftWhileThePersonIsAsked(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestLinkWorld(t, ctx)
	world.device.answered = make(chan struct{})
	for name, leave := range map[string]func(leaveJoin context.CancelFunc){
		"the page's end": func(leaveJoin context.CancelFunc) { leaveJoin() },
		"Unmanage":       func(context.CancelFunc) { world.harness.Unmanage(world.name) },
	} {
		joinCtx, leaveJoin := context.WithCancel(ctx)
		joined := make(chan error, 1)
		go func() {
			_, err := world.harness.joinFor(joinCtx, world.member(), world.name, world.run)
			joined <- err
		}()
		awaitTestLink(t, ctx, "the prompt", world.device.standing)
		leave(leaveJoin)
		if err := <-joined; err == nil {
			t.Errorf("%s: joined", name)
		}
		awaitTestLink(t, ctx, name+" to take the prompt back", world.device.takenBack)
		leaveJoin()
	}
	world.device.set(func(device *testLinkDevice) { device.answered = nil })
	if _, err := world.harness.joinFor(ctx, world.member(), world.name, world.run); err != nil {
		t.Error(err)
	}
	if count := world.device.askedCount(); count != 3 {
		t.Errorf("the person was asked %d times", count)
	}
}

// A thread's own link asks on the same session as the page that manages the device, and only once for both. Its end takes
// the prompt back, which another screen's Unmanage does not.
func TestSidecarHarnessDeviceThreadLinkAsksToo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestLinkWorld(t, ctx)
	caller := world.harness.caller()
	if _, err := caller.openThreadLink(ctx, world.name, world.run, nil, nil); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
		t.Errorf("a thread for nobody: %v", err)
	}
	if world.device.askedCount() != 0 || len(world.device.wrong) != 0 {
		t.Errorf("the daemon was asked by nobody: %q", world.device.wrong)
	}
	caller.member = world.member()

	answered := make(chan struct{})
	world.device.answered = answered
	threadCtx, leave := context.WithCancel(ctx)
	defer leave()
	opened := make(chan error, 1)
	open := func(ctx context.Context) {
		link, err := caller.openThreadLink(ctx, world.name, world.run, nil, nil)
		if link != nil {
			link.close()
		}
		opened <- err
	}
	go open(threadCtx)
	awaitTestLink(t, ctx, "the prompt", world.device.standing)
	leave()
	if err := <-opened; err == nil {
		t.Error("a thread that was left is open")
	}
	awaitTestLink(t, ctx, "the thread's end to take the prompt back", world.device.takenBack)

	go open(ctx)
	awaitTestLink(t, ctx, "the prompt again", world.device.standing)
	world.harness.Unmanage(world.name)
	close(answered)
	if err := <-opened; err != nil {
		t.Errorf("the thread, after another screen let go of the device: %v", err)
	}
	if err := world.harness.ManageForMember(world.device.memberId.String(), world.name); err != nil {
		t.Errorf("the device's page after the thread: %v", err)
	}
	if count := world.device.askedCount(); count != 2 {
		t.Errorf("the person was asked %d times", count)
	}

	// a refusal says why, by the thread's words for it
	world.end()
	world = newTestLinkWorld(t, ctx)
	world.device.reason = sidecar.HarnessLinkUnlockPrefix + "timed_out"
	caller = world.harness.caller()
	caller.member = world.member()
	_, err := caller.openThreadLink(ctx, world.name, world.run, nil, nil)
	if id := caller.threadLinkErrorId(ctx, world.name, "", world.run, err); id != SidecarUnlockTimedOut {
		t.Errorf("a refused thread says %q, %v", id, err)
	}
}

// A sign-out ends the device's session, and nobody else's sign-in goes on with it.
func TestSidecarHarnessDeviceLinkEndsWithTheSignIn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestLinkWorld(t, ctx)
	signedIn := &atomic.Bool{}
	signedIn.Store(true)
	member := &sidecarHarnessMember{id: world.device.memberId, current: signedIn.Load}
	if _, err := world.harness.joinFor(ctx, member, world.name, world.run); err != nil {
		t.Fatal(err)
	}
	connection := world.device.connection(t)
	signedIn.Store(false)
	if err := world.harness.Prompt(world.device.agent.Id.String(), "late"); err == nil {
		t.Error("a prompt after the sign-out")
	}
	awaitTestLink(t, ctx, "the session's end with the sign-in", connection)
	world.harness.Unmanage(world.name)
	if _, err := world.harness.joinFor(ctx, member, world.name, world.run); err == nil {
		t.Error("joined after the sign-out")
	}
	if _, err := world.harness.joinFor(ctx, world.member(), world.name, world.run); err != nil {
		t.Errorf("the same person signed in again: %v", err)
	}
	if count := world.device.askedCount(); count != 2 {
		t.Errorf("the person was asked %d times", count)
	}
}

func TestSidecarHarnessDeviceLinkSaysWhyNot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestLinkWorld(t, ctx)
	for reason, id := range map[string]string{
		sidecar.RemoteHarnessDeniedByFeature:              SidecarHarnessDeniedByFeature,
		sidecar.RemoteHarnessDeniedByPolicy:               SidecarHarnessDeniedByPolicy,
		sidecar.HarnessLinkUnlockUnsupported:              SidecarUnlockUnsupported,
		sidecar.HarnessLinkUnlockChanged:                  SidecarUnlockChanged,
		sidecar.HarnessLinkUnlockPrefix + "declined":      SidecarUnlockDeclined,
		sidecar.HarnessLinkUnlockPrefix + "timed_out":     SidecarUnlockTimedOut,
		sidecar.HarnessLinkUnlockPrefix + "no_display":    SidecarUnlockNoDisplay,
		sidecar.HarnessLinkUnlockPrefix + "a_later_ur's":  SidecarUnlockFailed,
		sidecar.HarnessLinkUnlockPrefix + "a_later_thing": SidecarUnlockFailed,
		"device_not_standing":                             SidecarHarnessDeniedByDevice,
		// neither a setting that this app knows nor an unlock's
		"a_later_setting": "",
	} {
		world.device.set(func(device *testLinkDevice) { device.reason = reason })
		if _, err := world.harness.joinFor(ctx, world.member(), world.name, world.run); sidecarErrorIdOf(err) != id {
			t.Errorf("%s says %q, want %q", reason, sidecarErrorIdOf(err), id)
		}
		// the app's own process answers the error itself
		if err := sidecarHarnessLinkError(&sidecar.HarnessLinkRefusal{Reason: reason}); sidecarErrorIdOf(err) != id {
			t.Errorf("in process %s says %q, want %q", reason, sidecarErrorIdOf(err), id)
		}
	}
	if _, err := world.harness.joinFor(ctx, &sidecarHarnessMember{id: sidecar.NewId()}, world.name, world.run); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
		t.Errorf("another member's: %v", err)
	}
	// with nobody named nothing is sent
	asked := world.device.askedCount()
	if _, err := world.harness.Join(world.name, world.run); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
		t.Errorf("nobody's join: %v", err)
	}
	if err := world.harness.Manage(world.name); sidecarErrorIdOf(err) != SidecarReadNotAllowed {
		t.Errorf("nobody's management: %v", err)
	}
	if world.device.askedCount() != asked || len(world.device.wrong) != 0 {
		t.Errorf("the daemon was asked by nobody: %q", world.device.wrong)
	}
	// an older ur, with no such method, or whose method does not know the member's param
	for _, message := range []*sidecarControlError{
		{Code: sidecarControlCodeMethodNotFound, Message: "no such method"},
		{Code: sidecarControlCodeMethodNotFound + 1, Message: "harness.remote: the params do not decode"},
	} {
		if err := sidecarHarnessLinkError(sidecarRemoteError(message)); sidecarErrorIdOf(err) != SidecarErrorUnsupported {
			t.Errorf("%+v says %q", message, sidecarErrorIdOf(err))
		}
	}
}
