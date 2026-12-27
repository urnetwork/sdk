//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// The sign-out of a computer over its services (sidecar_daemon_sign_out.go), against a fake daemon that runs in the app or
// as the person's own ur: what is asked in each, that nothing is signed out unasked or without an answer, and that the
// app's own services stop once it is answered, also where the app closed its hold.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The host of an app that has the services in it.
type testingSignOutHost struct {
	*testingSidecarDaemonHost
	inApp  atomic.Bool
	starts atomic.Int32
	stops  atomic.Int32
	// what goes on while they start, nil for nothing
	starting func()
}

func (self *testingSignOutHost) hasInApp() bool { return true }

func (self *testingSignOutHost) isInApp() bool { return self.inApp.Load() }

func (self *testingSignOutHost) startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error {
	self.starts.Add(1)
	if self.starting != nil {
		self.starting()
	}
	return errors.New("they can't start")
}

func (self *testingSignOutHost) stopInApp(ctx context.Context) bool {
	self.stops.Add(1)
	return true
}

type testingSignOutDaemon struct {
	*testingSidecarDaemon
	host *testingSignOutHost
	view *SidecarSignOutViewController
	// under the daemon's stateLock: whether the person's network is here, what a sign-out would take, and what logout does
	enrolled bool
	storage  sidecar.SidecarLogoutStorage
	unsaved  int
	logout   func() (refusal error, drops bool)
	logouts  []sidecarControlLogoutParams
	review   sidecarControlLogoutReviewReply
}

func newTestingSignOutDaemon(t *testing.T, inApp bool) *testingSignOutDaemon {
	t.Helper()
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	device := newTestBoundRemoteDeviceApi(t, daemon)
	test := newTestingSidecarDaemon(t, device.api, &SidecarDaemonSettings{InApp: true})
	daemon.networkId = test.daemon.networkId
	test.daemon = daemon
	test.hold.dial = sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)
	test.hold.tuning.SignOutTimeout = 200 * time.Millisecond
	self := &testingSignOutDaemon{
		testingSidecarDaemon: test, host: &testingSignOutHost{testingSidecarDaemonHost: test.host},
		enrolled: true, storage: sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageNone},
		review: sidecarControlLogoutReviewReply{ReviewSha256: "ab"},
	}
	self.host.inApp.Store(inApp)
	test.hold.host = self.host
	person := test.hold.person()
	daemon.set("online", "", 1)
	daemon.setMember(person.memberId.String())
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodStatus:
			if !self.enrolled {
				return map[string]any{"state": "unenrolled", "networks": []any{}}, nil, true
			}
		case sidecarControlMethodEnrollment:
			if !self.enrolled {
				return &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}, nil, true
			}
		case sidecarControlMethodLogoutStorage:
			storage := self.storage
			return &storage, nil, true
		case sidecarControlMethodLogoutReview:
			review := self.review
			return &review, nil, true
		case sidecarControlMethodNetworkUnsaved:
			return map[string]any{"session_count": self.unsaved}, nil, true
		case sidecarControlMethodLogout:
			params := sidecarControlLogoutParams{}
			if json.Unmarshal(request.Params, &params) != nil || !request.UrConfirmed || params.Network != daemon.networkId.String() {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "no"}, true
			}
			self.logouts = append(self.logouts, params)
			if self.logout == nil {
				self.enrolled = false
				return nil, nil, true
			}
			refusal, drops := self.logout()
			if drops {
				for _, conn := range daemon.conns {
					conn.Close()
				}
				return nil, nil, true
			}
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refusal.Error()}, true
		}
		return testingEmptyEvents(request)
	}
	self.view = test.hold.OpenSignOutViewController()
	self.view.Start()
	return self
}

func (self *testingSignOutDaemon) locked(act func()) {
	self.daemon.stateLock.Lock()
	defer self.daemon.stateLock.Unlock()
	act()
}

func (self *testingSignOutDaemon) untilStep(stepId string, errorId string) *SidecarSignOutSnapshot {
	self.t.Helper()
	var snapshot *SidecarSignOutSnapshot
	self.eventually("the step "+stepId+" "+errorId, func() bool {
		snapshot = self.view.GetSnapshot()
		return snapshot.StepId == stepId && snapshot.ErrorId == errorId
	})
	return snapshot
}

func (self *testingSignOutDaemon) called(method string) bool {
	return slices.Contains(self.daemon.seenMethods(), method)
}

// Done, and what follows from it: the app may sign out, and the services in it stop and stay stopped.
func (self *testingSignOutDaemon) untilDone() {
	self.t.Helper()
	self.untilStep(SidecarSignOutStepDone, "")
	if !self.hold.MaySignOut() {
		self.t.Error("the app may not sign out after the question")
	}
	self.eventually("the services stop", func() bool { return self.host.stops.Load() == 1 })
	starts := self.host.starts.Load()
	self.daemon.stop()
	self.eventually("the hold lets go", func() bool { return self.hold.GetSnapshot().Reason == SidecarDaemonReasonSignedOut })
	time.Sleep(20 * time.Millisecond)
	if self.host.starts.Load() != starts {
		self.t.Error("the services were started again for a person who signed out")
	}
}

// The app runs the services: the storage takes a yes of its own, and the computer leaves the network.
func TestSidecarDaemonSignOutLeavesTheNetwork(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	defer test.close()
	test.storage = sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, FolderCount: 2, StoreByteCount: 1 << 20}
	test.unsaved = 3
	test.daemon.start()
	test.hold.start()
	test.eventually("the hold", func() bool { return test.hold.GetSidecar() != nil })
	byJwt := test.api.GetByJwt()
	if test.hold.MaySignOut() || !sidecarAsksBeforeSignOut(byJwt) {
		t.Error("the app may sign out unasked")
	}
	test.view.AskIfAnythingIsLost()
	asked := test.untilStep(SidecarSignOutStepAsk, "")
	if asked.FolderCount != 2 || asked.ByteCount != 1<<20 || asked.UnsavedSessionCount != 3 {
		t.Errorf("the question says %+v", asked)
	}
	test.view.SignOut(asked.Version)
	storage := test.untilStep(SidecarSignOutStepStorage, "")
	time.Sleep(sidecarSignOutStorageGuard)
	if test.called(sidecarControlMethodLogout) || test.host.stops.Load() != 0 {
		t.Fatal("something was signed out before the storage's own yes")
	}
	test.view.DeleteStorageAndSignOut(storage.Version)
	test.untilDone()
	test.locked(func() {
		if len(test.logouts) != 1 || !test.logouts[0].DeleteStorage || test.logouts[0].KeepUnreadableStorage {
			t.Errorf("signed out with %+v", test.logouts)
		}
	})
	if sidecarAsksBeforeSignOut(byJwt) {
		t.Error("the person's own session still asks")
	}
}

// Where nothing is lost the app hears Done without a question, also where it closes its hold at once.
func TestSidecarDaemonSignOutThatLosesNothingAsksNothing(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	defer test.close()
	test.daemon.start()
	test.hold.start()
	closed := make(chan struct{}, 1)
	test.view.AddListener(testingSignOutListener(func() {
		if test.view.GetSnapshot().StepId == SidecarSignOutStepDone {
			test.hold.Close()
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}))
	test.view.AskIfAnythingIsLost()
	select {
	case <-closed:
	case <-time.After(testSidecarTimeout):
		t.Fatalf("no Done: %+v", test.view.GetSnapshot())
	}
	test.eventually("the services stop", func() bool { return test.host.stops.Load() == 1 })
	test.locked(func() {
		if len(test.logouts) != 1 || test.logouts[0].DeleteStorage || test.logouts[0].ReviewSha256 != "ab" {
			t.Errorf("signed out with %+v", test.logouts)
		}
	})
}

// The computer leaves by the review the person was shown: by a newer one unasked where it takes no more, and where it
// takes more they are asked again, with the shared inbox that goes along named.
func TestSidecarDaemonSignOutHoldsToWhatWasShown(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	defer test.close()
	test.review.Queued = 1
	stale := func(next sidecarControlLogoutReviewReply) func() (error, bool) {
		return func() (error, bool) {
			test.review, test.logout = next, nil
			return sidecar.ErrSidecarLogoutReviewStale, false
		}
	}
	repoId := newId([16]byte(sidecar.NewId()))
	test.logout = stale(sidecarControlLogoutReviewReply{ReviewSha256: "cd", InboxRows: []*sidecarTeamRevokeInbox{
		{RepoId: repoId, Inbox: SidecarInboxKindGroup, Keys: SidecarInboxKeysUnhanded, Notice: "Nobody else has its keys."},
	}})
	test.daemon.start()
	test.hold.start()
	test.view.AskIfAnythingIsLost()
	asked := test.untilStep(SidecarSignOutStepAsk, "")
	if asked.LostInboxes.Len() != 0 || asked.LossesUnread {
		t.Errorf("the question says %+v", asked)
	}
	test.view.SignOut(asked.Version)
	test.eventually("the inbox is asked about", func() bool {
		asked = test.view.GetSnapshot()
		return asked.StepId == SidecarSignOutStepAsk && asked.LostInboxes.Len() == 1
	})
	if loss := asked.LostInboxes.Get(0); *loss != (SidecarInboxKeysLoss{
		KindId: SidecarInboxKindGroup, RepoId: repoId.String(), KeysId: SidecarInboxKeysUnhanded, Notice: "Nobody else has its keys.",
	}) {
		t.Errorf("the inbox: %+v", loss)
	}
	// somebody has read it meanwhile
	test.locked(func() { test.logout = stale(sidecarControlLogoutReviewReply{ReviewSha256: "ef"}) })
	test.view.SignOut(asked.Version)
	test.untilDone()
	test.locked(func() {
		reviews := []string{}
		for _, logout := range test.logouts {
			reviews = append(reviews, logout.ReviewSha256)
		}
		if !slices.Equal(reviews, []string{"ab", "cd", "ef"}) {
			t.Errorf("signed out by %q", reviews)
		}
	})
}

type testingSignOutListener func()

func (self testingSignOutListener) SignOutChanged() { self() }

// The person's own ur stays in the network: the page says so before it asks of any storage, and leaves everything.
func TestSidecarDaemonSignOutLeavesTheirOwnUrAlone(t *testing.T) {
	test := newTestingSignOutDaemon(t, false)
	defer test.close()
	test.storage = sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn}
	test.daemon.start()
	test.hold.start()
	for _, ask := range []func(){test.view.Ask, test.view.AskIfAnythingIsLost, test.view.TryAgain} {
		before := test.view.GetSnapshot().Version
		ask()
		test.eventually("an answer to what was asked last", func() bool {
			snapshot := test.view.GetSnapshot()
			return before < snapshot.Version && snapshot.StepId == SidecarSignOutStepFailed
		})
		snapshot := test.untilStep(SidecarSignOutStepFailed, SidecarSignOutNotHere)
		if snapshot.UnsavedId != "" || test.hold.MaySignOut() {
			t.Errorf("it asks %+v", snapshot)
		}
	}
	test.view.SignOutAndLeave(test.view.GetSnapshot().Version)
	test.untilDone()
	if test.called(sidecarControlMethodLogoutStorage) || test.called(sidecarControlMethodLogout) {
		t.Error("their own ur was asked about a sign-out")
	}
}

// Services that don't answer sign nobody out: a state of its own, and a retry once they are there.
func TestSidecarDaemonSignOutWithoutAnAnswer(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	defer test.close()
	test.host.inApp.Store(false)
	test.hold.start()
	test.view.AskIfAnythingIsLost()
	test.untilStep(SidecarSignOutStepFailed, SidecarSignOutNoAnswer)
	if test.hold.MaySignOut() || test.host.stops.Load() != 0 {
		t.Error("nobody answered, and the app may sign out")
	}
	test.host.inApp.Store(true)
	test.locked(func() { test.unsaved = 1 })
	test.daemon.start()
	test.view.TryAgain()
	asked := test.untilStep(SidecarSignOutStepAsk, "")
	// an answer that got lost: they are asked what came of it
	test.locked(func() { test.logout = func() (error, bool) { return nil, true } })
	test.view.SignOut(asked.Version)
	failed := test.untilStep(SidecarSignOutStepFailed, SidecarSignOutNoAnswer)
	test.locked(func() { test.logout = func() (error, bool) { return sidecar.ErrSidecarLogoutPending, false } })
	test.view.SignOut(failed.Version)
	test.view.TryAgain()
	test.view.SignOut(test.untilStep(SidecarSignOutStepAsk, "").Version)
	test.untilStep(SidecarSignOutStepFailed, SidecarSignOutOffline)
	test.locked(func() { test.logout = func() (error, bool) { test.enrolled = false; return nil, true } })
	test.view.TryAgain()
	test.view.SignOut(test.untilStep(SidecarSignOutStepAsk, "").Version)
	test.untilDone()
}

// A computer that is in no network of the person's has nothing to ask, whoever runs the services.
func TestSidecarDaemonSignOutOfNoNetwork(t *testing.T) {
	for _, inApp := range []bool{true, false} {
		for _, other := range []bool{true, false} {
			test := newTestingSignOutDaemon(t, inApp)
			if other {
				test.daemon.setMember(sidecar.NewId().String())
			} else {
				test.enrolled = false
			}
			test.daemon.start()
			test.hold.start()
			test.view.Ask()
			test.untilDone()
			if test.called(sidecarControlMethodLogout) || test.called(sidecarControlMethodLogoutStorage) {
				t.Errorf("in the app %t, another person's %t: asked about a sign-out", inApp, other)
			}
			test.close()
		}
	}
}

// A yes given before another person signed in signs nobody out.
func TestSidecarDaemonSignOutIsThePersonsWhoWasAsked(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	// the hold never starts here, so it has no loop to wait for
	defer test.hold.Close()
	test.daemon.start()
	source := &sidecarDaemonSignOutSource{daemon: test.hold}
	if _, err := source.read(t.Context()); err != nil {
		t.Fatal(err)
	}
	source.person = sidecarPerson{networkId: connect.NewId(), memberId: connect.NewId()}
	result, err := source.signOut(t.Context(), nil, false, false)
	if err != nil || result.Ok || result.Code != SidecarSignOutAsksUnknown || test.called(sidecarControlMethodLogout) {
		t.Errorf("answered %+v, %v", result, err)
	}
}

// A look that was under way when the sign-out was answered finds the services gone, and starts none.
func TestSidecarDaemonSignOutWhileItLooks(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	defer test.close()
	dial := test.hold.dial
	var dials atomic.Int32
	test.hold.dial = func(ctx context.Context) (sidecarControlChannel, error) {
		if dials.Add(1) == 1 {
			test.hold.leave()
		}
		return dial(ctx)
	}
	test.hold.start()
	test.untilReason(SidecarDaemonReasonSignedOut, SidecarDaemonActionSignIn)
	test.eventually("the services stop", func() bool { return test.host.stops.Load() == 1 })
	if starts := test.host.starts.Load(); starts != 0 {
		t.Errorf("%d starts for a person who signs out", starts)
	}
}

// Services whose start was under way when the sign-out was answered stop once it ends, though the app has signed the
// person out by then.
func TestSidecarDaemonSignOutWhileTheServicesStart(t *testing.T) {
	test := newTestingSignOutDaemon(t, true)
	defer test.close()
	test.host.starting = func() {
		if test.host.starts.Load() != 1 {
			return
		}
		test.hold.leave()
		test.eventually("the first stop, which finds none", func() bool { return test.host.stops.Load() == 1 })
		test.api.SetByJwt("")
		test.eventually("the hold forgets who left", func() bool {
			test.hold.stateLock.Lock()
			defer test.hold.stateLock.Unlock()
			return test.hold.leaving == sidecarPerson{}
		})
	}
	test.hold.start()
	test.eventually("the services stop again", func() bool { return test.host.stops.Load() == 2 })
	test.untilReason(SidecarDaemonReasonSignedOut, SidecarDaemonActionSignIn)
	if starts := test.host.starts.Load(); starts != 1 {
		t.Errorf("%d starts", starts)
	}
}
