//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// A send and a personal address that finish on approval, through both backends over one synthetic core: a desktop app
// on `ur daemon` gets the answers an app with its own core gets (owner decision 1099).

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The core's three calls: each action waits for its approval's answer. It is a sidecar.MailOnApprovalClient too.
type testMailApprovalCore struct {
	stateLock sync.Mutex
	// the actions that wait, and how each is answered
	approvalIdAnswers map[sidecar.Id]chan error
	sent              []*sidecar.MailSendArgs
	addresses         []string
	memberIds         []sidecar.Id
	// answers at once instead of waiting
	atOnce error
}

func newTestMailApprovalCore() *testMailApprovalCore {
	return &testMailApprovalCore{approvalIdAnswers: map[sidecar.Id]chan error{}}
}

func (self *testMailApprovalCore) wait(ctx context.Context, pending func(sidecar.Id)) error {
	approvalId, answer := sidecar.NewId(), make(chan error, 1)
	atOnce := func() error {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.atOnce == nil {
			self.approvalIdAnswers[approvalId] = answer
		}
		return self.atOnce
	}()
	if atOnce != nil {
		return atOnce
	}
	pending(approvalId)
	select {
	case err := <-answer:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ends the action that waits for approvalId, false for none.
func (self *testMailApprovalCore) answer(approvalId sidecar.Id, err error) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	answer := self.approvalIdAnswers[approvalId]
	delete(self.approvalIdAnswers, approvalId)
	if answer == nil {
		return false
	}
	answer <- err
	return true
}

func (self *testMailApprovalCore) setAtOnce(err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.atOnce = err
}

func (self *testMailApprovalCore) waitingCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.approvalIdAnswers)
}

func (self *testMailApprovalCore) made() ([]*sidecar.MailSendArgs, []string, []sidecar.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.sent), slices.Clone(self.addresses), slices.Clone(self.memberIds)
}

func (self *testMailApprovalCore) SendOnApproval(ctx context.Context, args *sidecar.MailSendArgs, pending func(sidecar.Id)) (*sidecar.MailSendResult, error) {
	if err := self.wait(ctx, pending); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sent = append(self.sent, args)
	result := &sidecar.MailSendResult{SendId: sidecar.NewId()}
	outcome := sidecar.MailSendQueued
	if args.Subject == "refused by all" {
		outcome = sidecar.MailSendNoDepositRight
	}
	for _, address := range args.To {
		result.Recipients = append(result.Recipients, &sidecar.MailSendRecipient{Address: address, Outcome: outcome})
	}
	return result, nil
}

func (self *testMailApprovalCore) CreateAddressOnApproval(ctx context.Context, localPart string, pending func(sidecar.Id)) (*sidecar.MailAddressLookup, error) {
	if err := self.wait(ctx, pending); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addresses = append(self.addresses, localPart)
	return &sidecar.MailAddressLookup{Address: localPart + "@net.example"}, nil
}

func (self *testMailApprovalCore) SendOnApprovalFor(ctx context.Context, memberId sidecar.Id, args *sidecar.MailSendArgs, pending func(sidecar.Id)) (*sidecar.MailSendResult, error) {
	self.note(memberId)
	return self.SendOnApproval(ctx, args, pending)
}

func (self *testMailApprovalCore) CreateAddressOnApprovalFor(ctx context.Context, memberId sidecar.Id, localPart string, pending func(sidecar.Id)) (*sidecar.MailAddressLookup, error) {
	self.note(memberId)
	return self.CreateAddressOnApproval(ctx, localPart, pending)
}

func (self *testMailApprovalCore) note(memberId sidecar.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.memberIds = append(self.memberIds, memberId)
}

func (self *testMailApprovalCore) WithdrawApproval(approvalId sidecar.Id) bool {
	return self.answer(approvalId, sidecar.ErrApprovalCancelled)
}

// Whose sidecar a daemon says that it holds, and the ordinary sends and addresses it was asked for.
type testMailApprovalDaemon struct {
	stateLock sync.Mutex
	// the enrollment's answer, by its keys
	enrollment map[string]any
	ordinary   []string
	// runs once, as the next enrollment is asked for
	onEnrollment func()
}

func (self *testMailApprovalDaemon) atNextEnrollment(run func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.onEnrollment = run
}

func (self *testMailApprovalDaemon) takeOnEnrollment() func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	run := self.onEnrollment
	self.onEnrollment = nil
	return run
}

// Changes what the daemon says of its enrollment. A nil value leaves the key out, as an older daemon does.
func (self *testMailApprovalDaemon) say(key string, value any) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if value == nil {
		delete(self.enrollment, key)
		return
	}
	self.enrollment[key] = value
}

func (self *testMailApprovalDaemon) ordinaryCalls() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.ordinary)
}

// The enrollment read, and the ordinary send and address, each of which waits for an ordinary approval.
func (self *testMailApprovalDaemon) methods() []*sidecar.DaemonMethod {
	enrollment := &sidecar.DaemonMethod{Name: sidecar.DaemonMethodSidecarEnrollment, Network: true,
		Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			if run := self.takeOnEnrollment(); run != nil {
				run()
			}
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return maps.Clone(self.enrollment), nil
		}}
	methods := []*sidecar.DaemonMethod{enrollment}
	for _, name := range []string{sidecar.DaemonMethodMailSend, sidecarControlMethodIdCreate} {
		methods = append(methods, &sidecar.DaemonMethod{Name: name, Network: true,
			Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.ordinary = append(self.ordinary, name)
				return map[string]any{"approval_id": sidecar.NewId()}, nil
			}})
	}
	return methods
}

// A desktop app on a daemon whose mail is the synthetic core, and an app with that core.
type testMailApprovalWorld struct {
	*testMemberReviewBothWorld
	core   *testMailApprovalCore
	daemon *testMailApprovalDaemon
	remote *sidecarMailRemoteBackend
	// each backend's completion by name
	nameCompletions map[string]sidecarMailCompletionBackend
}

func newTestMailApprovalWorld(t *testing.T, ctx context.Context) *testMailApprovalWorld {
	t.Helper()
	core, daemon := newTestMailApprovalCore(), &testMailApprovalDaemon{enrollment: map[string]any{}}
	world := newTestMemberReviewBothWorld(t, ctx, append(sidecar.DaemonMailOnApprovalMethods(&sidecar.DaemonMailOnApprovalArgs{
		UnderHarness: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
		Mail:         func(*sidecar.Sidecar) (sidecar.MailOnApprovalClient, error) { return core, nil },
	}), daemon.methods()...))
	daemon.say("v", sidecar.SidecarEnrollmentVersion)
	daemon.say("enrolled", true)
	daemon.say("generation", world.owner.local.Core().Identity().Generation)
	daemon.say("member_id", world.owner.memberId)
	// the daemon holds a start to its own signed enrollment, which this fixture's core is still reading as it opens
	memberId := sidecar.Id(world.owner.memberId)
	testUntilSettled(t, ctx, []error{sidecar.ErrMemberTeamScopeRefused}, func() error {
		_, err := world.owner.local.Core().CaptureMemberTeamScope(ctx, memberId)
		return err
	})
	remote := &sidecarMailRemoteBackend{remote: world.backend}
	return &testMailApprovalWorld{
		testMemberReviewBothWorld: world, core: core, daemon: daemon, remote: remote,
		nameCompletions: map[string]sidecarMailCompletionBackend{
			"local":  &sidecarMailCoreCompletion{client: core},
			"daemon": sidecarMailCompletionOf(remote, memberId),
		},
	}
}

// What an app is told of one action.
type testMailApprovalEnd struct {
	value string
	err   error
}

// A failed test names the error, which a struct's own print leaves a pointer.
func (self testMailApprovalEnd) String() string {
	return fmt.Sprintf("%q, %v", self.value, self.err)
}

// Starts act and answers the approval it waits for, and where its end arrives.
func startTestMailApproval(t *testing.T, act func(pending func(sidecar.Id)) (string, error)) (sidecar.Id, <-chan testMailApprovalEnd) {
	t.Helper()
	waiting, ended := make(chan sidecar.Id, 2), make(chan testMailApprovalEnd, 1)
	go func() {
		value, err := act(func(approvalId sidecar.Id) { waiting <- approvalId })
		ended <- testMailApprovalEnd{value: value, err: err}
	}()
	select {
	case approvalId := <-waiting:
		return approvalId, ended
	case end := <-ended:
		t.Fatal("it ended with no approval", end)
	case <-time.After(testSidecarTimeout):
		t.Fatal("it neither waits nor ended")
	}
	return sidecar.Id{}, nil
}

func awaitTestMailApproval(t *testing.T, ended <-chan testMailApprovalEnd) testMailApprovalEnd {
	t.Helper()
	select {
	case end := <-ended:
		return end
	case <-time.After(testSidecarTimeout):
		t.Fatal("the action did not end")
		return testMailApprovalEnd{}
	}
}

// Whether value is a send's id.
func testMailApprovalSendId(value string) bool {
	id, err := sidecar.ParseId(value)
	return err == nil && id != (sidecar.Id{})
}

func TestSidecarMailCompletionAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMailApprovalWorld(t, ctx)
	draft := testMailApprovalDraft()
	refusedByAll := testMailApprovalDraft()
	refusedByAll.Subject = "refused by all"
	for name, backend := range world.nameCompletions {
		send := func(pending func(sidecar.Id)) (string, error) { return backend.sendOnApproval(ctx, draft, pending) }
		address := func(pending func(sidecar.Id)) (string, error) {
			return backend.createAddressOnApproval(ctx, "letters", pending)
		}
		// approved: one send of what was written, one address
		sentBefore, addressesBefore, _ := world.core.made()
		approvalId, ended := startTestMailApproval(t, send)
		if !world.core.answer(approvalId, nil) {
			t.Fatal(name, "waits for no approval of the core")
		}
		if end := awaitTestMailApproval(t, ended); end.err != nil || !testMailApprovalSendId(end.value) {
			t.Fatal(name, "the approved send answered", end)
		}
		if backend.withdrawApproval(approvalId) {
			t.Error(name, "took back a send that was made")
		}
		approvalId, ended = startTestMailApproval(t, address)
		world.core.answer(approvalId, nil)
		if end := awaitTestMailApproval(t, ended); end.err != nil || end.value != "letters@net.example" {
			t.Fatal(name, "the approved address answered", end)
		}
		sent, addresses, _ := world.core.made()
		if len(sent) != len(sentBefore)+1 || len(addresses) != len(addressesBefore)+1 {
			t.Fatalf("%s: %d sends and %d addresses", name, len(sent)-len(sentBefore), len(addresses)-len(addressesBefore))
		}
		last := sent[len(sent)-1]
		if last.From != draft.From || !slices.Equal(last.To, draft.To.getAll()) || !slices.Equal(last.Cc, draft.Cc.getAll()) ||
			!slices.Equal(last.Bcc, draft.Bcc.getAll()) || last.Subject != draft.Subject || last.Text != draft.Body {
			t.Errorf("%s sent other than what was written: %+v", name, last)
		}
		if last.InReplyTo != draft.InReplyTo || last.ReplySubject != draft.ReplySubject || !slices.Equal(last.References, draft.References.getAll()) || last.DraftId != draft.filesId() ||
			!reflect.DeepEqual(last.Files, draft.files) {
			t.Errorf("%s sent another thread or other files: %+v", name, last)
		}
		// each other end is the same error, so a screen shows the same id
		for _, refusal := range []error{sidecar.ErrApprovalDenied, sidecar.ErrApprovalExpired, sidecar.ErrApprovalRefused} {
			for _, act := range []func(func(sidecar.Id)) (string, error){send, address} {
				approvalId, ended := startTestMailApproval(t, act)
				world.core.answer(approvalId, refusal)
				end := awaitTestMailApproval(t, ended)
				if !errors.Is(end.err, refusal) || sidecarMailCodeOf(end.err) != sidecarMailCodeRefused {
					t.Errorf("%s: %v ended as %v", name, refusal, end)
				}
			}
		}
		approvalId, ended = startTestMailApproval(t, send)
		if backend.withdrawApproval(sidecar.NewId()) || !backend.withdrawApproval(approvalId) || backend.withdrawApproval(approvalId) {
			t.Error(name, "did not take back the waiting send once")
		}
		if end := awaitTestMailApproval(t, ended); !errors.Is(end.err, sidecar.ErrApprovalCancelled) {
			t.Error(name, "the withdrawn send answered", end)
		}
		approvalId, ended = startTestMailApproval(t, func(pending func(sidecar.Id)) (string, error) {
			return backend.sendOnApproval(ctx, refusedByAll, pending)
		})
		world.core.answer(approvalId, nil)
		if end := awaitTestMailApproval(t, ended); end.err == nil || end.value != "" {
			t.Error(name, "a send no recipient accepted answered", end)
		}
		// an ordinary approval is the pending error it is in process
		pendingError := &sidecar.ApprovalPendingError{ApprovalId: sidecar.NewId()}
		world.core.setAtOnce(pendingError)
		_, err := send(func(sidecar.Id) { t.Error(name, "said that an ordinary approval finishes the send") })
		world.core.setAtOnce(nil)
		var pending *sidecar.ApprovalPendingError
		if !errors.As(err, &pending) || pending.ApprovalId != pendingError.ApprovalId {
			t.Error(name, "an ordinary approval answered", err)
		}
	}
	if _, _, memberIds := world.core.made(); len(memberIds) == 0 || slices.ContainsFunc(memberIds, func(memberId sidecar.Id) bool {
		return memberId != sidecar.Id(world.owner.memberId)
	}) {
		t.Errorf("the daemon asked its core for %v", memberIds)
	}
	if offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, sidecar.Id(world.owner.memberId)); err != nil || !offered {
		t.Errorf("a daemon that finishes on approval offers it %t, %v", offered, err)
	}
	if calls := world.daemon.ordinaryCalls(); len(calls) != 0 {
		t.Errorf("the daemon was asked for %v too", calls)
	}
}

// An app that leaves takes its waiting send back: the daemon must not send what no app can show.
func TestSidecarMailCompletionEndsWithTheApp(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMailApprovalWorld(t, ctx)
	appCtx, leave := context.WithCancel(ctx)
	_, ended := startTestMailApproval(t, func(pending func(sidecar.Id)) (string, error) {
		return world.nameCompletions["daemon"].sendOnApproval(appCtx, testMailApprovalDraft(), pending)
	})
	leave()
	if end := awaitTestMailApproval(t, ended); !errors.Is(end.err, context.Canceled) {
		t.Fatal("an app that left was told", end)
	}
	for world.core.waitingCount() != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("the daemon still holds the send of an app that left")
		case <-time.After(time.Millisecond):
		}
	}
	if sent, _, _ := world.core.made(); len(sent) != 0 {
		t.Fatal("the send was made")
	}
}

// A team is one network of several people, so an app may be another member's than the daemon it reaches. Its send and its
// address are refused, with nothing sent the ordinary way either, and it is not offered the choice. Neither gate stands
// in for the other: the app asks whose the daemon is, and the daemon holds a start to its own signed member.
func TestSidecarMailCompletionRefusedForAnotherMember(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMailApprovalWorld(t, ctx)
	otherId := sidecar.NewId()
	other := sidecarMailCompletionOf(world.remote, otherId)
	refused := func(name string) {
		if _, err := other.sendOnApproval(ctx, testMailApprovalDraft(), func(sidecar.Id) { t.Error(name, "waits") }); !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
			t.Error(name, "answered another member's send with", err)
		}
		if _, err := other.createAddressOnApproval(ctx, "letters", func(sidecar.Id) { t.Error(name, "waits") }); !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
			t.Error(name, "answered another member's address with", err)
		}
	}
	refused("the app")
	if offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, otherId); err != nil || offered {
		t.Errorf("another member's app is offered it %t, %v", offered, err)
	}
	// a daemon that says it is anyone's still starts only its own member's
	world.daemon.say("member_id", otherId)
	refused("the daemon")
	if sidecarMailCompletionOf(world.remote, sidecar.Id{}) != nil || sidecarMailCompletionOf(&testMailBackend{}, sidecar.NewId()) != nil {
		t.Error("an app that names no member, or a backend that holds nothing, finishes on approval")
	}
	sent, addresses, memberIds := world.core.made()
	if calls := world.daemon.ordinaryCalls(); len(sent)+len(addresses)+len(memberIds)+len(calls) != 0 {
		t.Errorf("%d sends, %d addresses, %v started, and the daemon was asked for %v", len(sent), len(addresses), memberIds, calls)
	}
}

// A daemon that does not say whose it is finishes nothing by itself: the send and the address wait for an ordinary
// approval, and the choice is not offered.
func TestSidecarMailCompletionKeepsTheOrdinaryApprovalOfAnUnnamedMember(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMailApprovalWorld(t, ctx)
	memberId := sidecar.Id(world.owner.memberId)
	for _, each := range []struct {
		name  string
		key   string
		value any
		after any
	}{
		{name: "an older daemon", key: "member_id", value: nil, after: memberId},
		{name: "a member it cannot read", key: "member_id", value: "", after: memberId},
		{name: "no enrollment", key: "enrolled", value: false, after: true},
		{name: "another version", key: "v", value: sidecar.SidecarEnrollmentVersion + 1, after: sidecar.SidecarEnrollmentVersion},
	} {
		world.daemon.say(each.key, each.value)
		before := len(world.daemon.ordinaryCalls())
		var pending *sidecar.ApprovalPendingError
		if _, err := world.nameCompletions["daemon"].sendOnApproval(ctx, testMailApprovalDraft(), func(sidecar.Id) { t.Error(each.name, "holds the send") }); !errors.As(err, &pending) {
			t.Error(each.name, "answered the send with", err)
		}
		if _, err := world.nameCompletions["daemon"].createAddressOnApproval(ctx, "letters", func(sidecar.Id) { t.Error(each.name, "holds the address") }); !errors.As(err, &pending) {
			t.Error(each.name, "answered the address with", err)
		}
		if calls := world.daemon.ordinaryCalls()[before:]; !slices.Equal(calls, []string{sidecar.DaemonMethodMailSend, sidecarControlMethodIdCreate}) {
			t.Error(each.name, "was asked for", calls)
		}
		if offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, memberId); err != nil || offered {
			t.Errorf("%s offers it %t, %v", each.name, offered, err)
		}
		world.daemon.say(each.key, each.after)
	}
	if offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, memberId); err != nil || !offered {
		t.Errorf("the member's own daemon offers it %t, %v", offered, err)
	}
	if sent, addresses, memberIds := world.core.made(); len(sent)+len(addresses)+len(memberIds) != 0 {
		t.Error("the daemon started", memberIds)
	}
}

// The status lock is taken for a moment by every update of the daemon's state. A send the person wants finished on
// approval waits for it, and does not become an ordinary one, which they would have to press Send for again. An
// enrollment that changed as the daemon was asked starts nothing at all, and says that nothing was sent.
func TestSidecarMailCompletionTellsABusyLockFromAChangedEnrollment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMailApprovalWorld(t, ctx)
	memberId := sidecar.Id(world.owner.memberId)
	backend, completion := world.backend, world.nameCompletions["daemon"]

	// The status lock is held from before the daemon's answer until the app has had time to act on it.
	holdLock := func() {
		backend.stateLock.Lock()
		time.AfterFunc(200*time.Millisecond, backend.stateLock.Unlock)
	}
	world.daemon.atNextEnrollment(holdLock)
	approvalId, ended := startTestMailApproval(t, func(pending func(sidecar.Id)) (string, error) {
		return completion.sendOnApproval(ctx, testMailApprovalDraft(), pending)
	})
	if !world.core.answer(approvalId, nil) {
		t.Fatal("the daemon holds no send")
	}
	if end := awaitTestMailApproval(t, ended); end.err != nil || !testMailApprovalSendId(end.value) {
		t.Error("the held send ended with", end)
	}
	world.daemon.atNextEnrollment(holdLock)
	if offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, memberId); err != nil || !offered {
		t.Errorf("a busy lock offers it %t, %v", offered, err)
	}

	// a connection that comes or goes is no other enrollment
	world.daemon.atNextEnrollment(func() {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		backend.identityRevision++
	})
	if offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, memberId); err != nil || !offered {
		t.Errorf("a connection that came back offers it %t, %v", offered, err)
	}

	generation := world.owner.local.Core().Identity().Generation
	moveApp := func(by int64) {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		backend.status.generation += by
	}
	for _, each := range []struct {
		name   string
		change func()
		after  func()
	}{
		{name: "the daemon's", change: func() { world.daemon.say("generation", generation+1) }, after: func() { world.daemon.say("generation", generation) }},
		{name: "the app's", change: func() { moveApp(1) }, after: func() { moveApp(-1) }},
	} {
		refused := func(act string, run func() error) {
			world.daemon.atNextEnrollment(each.change)
			if err := run(); !errors.Is(err, errSidecarRemoteNotSent) {
				t.Error(each.name, "enrollment changed, and", act, "answered", err)
			}
			each.after()
		}
		refused("the send", func() error {
			_, err := completion.sendOnApproval(ctx, testMailApprovalDraft(), func(sidecar.Id) { t.Error(each.name, "holds the send") })
			return err
		})
		refused("the address", func() error {
			_, err := completion.createAddressOnApproval(ctx, "letters", func(sidecar.Id) { t.Error(each.name, "holds the address") })
			return err
		})
		refused("the choice", func() error {
			offered, err := sidecarMailCompletesOnApproval(ctx, world.remote, memberId)
			if offered {
				t.Error(each.name, "offers it")
			}
			return err
		})
	}

	// an app that knew no enrollment has none that could have changed
	unknown := &sidecarDaemonEnrollment{backend: backend, network: world.owner.local.Core().Identity().NetworkId, member: memberId}
	if own, err := unknown.ownedByMember(ctx); err != nil || own {
		t.Errorf("an enrollment the app does not know is its own %t, %v", own, err)
	}
	if sent, addresses, _ := world.core.made(); len(sent) != 1 || len(addresses) != 0 {
		t.Errorf("%d sends and %d addresses were made", len(sent), len(addresses))
	}
	if calls := world.daemon.ordinaryCalls(); len(calls) != 0 {
		t.Error("the daemon was asked for", calls)
	}
}

// A daemon from before the methods offers no switch, and keeps the ordinary send.
func TestSidecarMailCompletionOnAnOlderDaemon(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	approvalId := sidecar.NewId()
	world := newTestMemberReviewBothWorld(t, ctx, []*sidecar.DaemonMethod{{
		Name: sidecar.DaemonMethodMailSend, Network: true,
		Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			return map[string]any{"approval_id": approvalId}, nil
		},
	}})
	remote := &sidecarMailRemoteBackend{remote: world.backend}
	if offered, err := sidecarMailCompletesOnApproval(ctx, remote, sidecar.Id(world.owner.memberId)); err != nil || offered {
		t.Errorf("an older daemon offers it %t, %v", offered, err)
	}
	_, err := sidecarMailCompletionOf(remote, sidecar.Id(world.owner.memberId)).sendOnApproval(ctx, testMailApprovalDraft(), func(sidecar.Id) {
		t.Error("an older daemon holds the send")
	})
	var pending *sidecar.ApprovalPendingError
	if !errors.As(err, &pending) || pending.ApprovalId != approvalId {
		t.Errorf("the ordinary send answered %v", err)
	}
}
