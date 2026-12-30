//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
)

// The shares as a test says them, noting what is asked. Safe for concurrent use.
type testNetworkSharesSource struct {
	stateLock sync.Mutex
	calls     []string
	reading   sidecarNetworkSharesReading
	readErr   error
	offered   []*sidecarNetworkShareCandidate
	offer     *sidecarNetworkShareOffer
	lookErr   error
	shown     *sidecarNetworkSharePreview
	// what an invite, an accept, a turn on, a use and an end answer
	actErr error
	// runs in an act, before it answers
	acted   func(source *testNetworkSharesSource)
	changed func()
}

func (self *testNetworkSharesSource) set(change func(source *testNetworkSharesSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testNetworkSharesSource) called(call string) {
	self.set(func(source *testNetworkSharesSource) { source.calls = append(source.calls, call) })
}

func (self *testNetworkSharesSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testNetworkSharesSource) follow(changed func()) Sub {
	self.set(func(source *testNetworkSharesSource) { source.changed = changed })
	return newSub(func() { self.set(func(source *testNetworkSharesSource) { source.changed = nil }) })
}

// Says that something changed.
func (self *testNetworkSharesSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

func (self *testNetworkSharesSource) read(ctx context.Context) (*sidecarNetworkSharesReading, error) {
	self.called("read")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	// new values each time, as a source's are
	read := &sidecarNetworkSharesReading{isCut: self.reading.isCut, blockedId: self.reading.blockedId}
	for _, share := range self.reading.given {
		read.given = append(read.given, share.copied())
	}
	for _, share := range self.reading.taken {
		read.taken = append(read.taken, share.copied())
	}
	return read, nil
}

func (self *testNetworkSharesSource) candidates(ctx context.Context) ([]*sidecarNetworkShareCandidate, error) {
	self.called("candidates")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.offered, nil
}

func (self *testNetworkSharesSource) act(call string) error {
	self.called(call)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.actErr == nil && self.acted != nil {
		self.acted(self)
	}
	return self.actErr
}

func (self *testNetworkSharesSource) invite(ctx context.Context, picked []*sidecarNetworkShareCandidate) (*sidecarNetworkShareInvited, error) {
	keys := []string{}
	for _, candidate := range picked {
		keys = append(keys, candidate.target.Key)
	}
	if err := self.act("invite " + strings.Join(keys, "+")); err != nil {
		return nil, err
	}
	return &sidecarNetworkShareInvited{code: "the-code", endsAtMillis: 9}, nil
}

func (self *testNetworkSharesSource) look(ctx context.Context, code string) (*sidecarNetworkShareOffer, error) {
	self.called("look " + code)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.offer, self.lookErr
}

func (self *testNetworkSharesSource) accept(ctx context.Context, code string, digest string) error {
	return self.act("accept " + code + " " + digest)
}

func (self *testNetworkSharesSource) preview(ctx context.Context, key string) (*sidecarNetworkSharePreview, error) {
	self.called("preview " + key)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.shown, nil
}

func (self *testNetworkSharesSource) turnOn(ctx context.Context, key string, preview *sidecarNetworkSharePreview, lifetimeId string) error {
	return self.act("turn on " + key + " " + preview.source.(string) + " " + lifetimeId)
}

func (self *testNetworkSharesSource) use(ctx context.Context, key string) error {
	return self.act("use " + key)
}

func (self *testNetworkSharesSource) end(ctx context.Context, key string) error {
	return self.act("end " + key)
}

type testNetworkSharesListener struct {
	changed func()
}

func (self *testNetworkSharesListener) NetworkSharesChanged() {
	self.changed()
}

type testNetworkSharesScreen struct {
	*SidecarNetworkSharesViewController
	t      *testing.T
	source *testNetworkSharesSource
	app    *sidecarTestApp[SidecarNetworkSharesSnapshot]
}

func testNetworkShare(sideId string, key string, stateId string) *SidecarNetworkShare {
	return &SidecarNetworkShare{
		Key: key, SideId: sideId, StateId: stateId, NetworkName: "Other", NetworkId: "other-id", CheckNumber: "0123 4567",
		Targets: sidecarNetworkShareTargetsOf([]*SidecarNetworkShareTarget{{Key: "0", Name: "Laptop"}}), ActIds: NewStringList(),
	}
}

func openTestNetworkShares(t *testing.T, ownerCtx context.Context, given []*SidecarNetworkShare, taken []*SidecarNetworkShare) *testNetworkSharesScreen {
	source := &testNetworkSharesSource{
		reading: sidecarNetworkSharesReading{given: given, taken: taken},
		offered: []*sidecarNetworkShareCandidate{
			{target: SidecarNetworkShareTarget{Key: "laptop", Name: "Laptop", KindId: SidecarNetworkShareKindDevice}},
			{target: SidecarNetworkShareTarget{Key: "laptop/socket/tcp/443/web", Name: "web", DeviceName: "Laptop", KindId: SidecarNetworkShareKindService, Ports: "443"}},
		},
		offer: &sidecarNetworkShareOffer{networkId: "other-id", networkName: "Other", targets: []*SidecarNetworkShareTarget{{Key: "0"}}, endsAtMillis: 7, digest: "d1"},
		shown: &sidecarNetworkSharePreview{networkId: "other-id", targets: []*SidecarNetworkShareTarget{{Key: "0", Name: "Laptop"}, {Key: "1", Name: "Desk"}}, checkNumber: "89ab cdef", isReady: true, source: "p1"},
	}
	self := &testNetworkSharesScreen{
		SidecarNetworkSharesViewController: newSidecarNetworkSharesViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarNetworkSharesSettings()),
		t:                                  t,
		source:                             source,
	}
	self.app = &sidecarTestApp[SidecarNetworkSharesSnapshot]{
		t: t,
		since: func(version int64) *SidecarNetworkSharesSnapshot {
			if snapshot := self.GetSnapshotSince(version); snapshot != nil {
				return snapshot
			}
			return self.GetSnapshot()
		},
		versionOf: func(snapshot *SidecarNetworkSharesSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testNetworkSharesListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// Fails unless the source was asked calls and the notice is notice, "" for none.
func (self *testNetworkSharesScreen) shows(calls string, notice string) *SidecarNetworkSharesSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	snapshot := self.app.read()
	said := ""
	if snapshot.Notice != nil {
		said = snapshot.Notice.OutcomeId
	}
	if said != notice {
		self.t.Fatalf("it says %q, not %q", said, notice)
	}
	return snapshot
}

// An invite is made of what is picked, by the revision that was shown, and its code is there until the screen is left.
func TestSidecarNetworkSharesInviteWhatWasPicked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, nil, nil)
		if snapshot := screen.shows("read", ""); snapshot.Read.State != SidecarReadEmpty || !snapshot.MayShare {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.StartShareOf("laptop/socket/tcp/443/web")
		draft := screen.shows("candidates", "").Draft
		if draft == nil || draft.PickedCount != 1 || !draft.CanMake || !draft.Candidates.Get(1).IsOn || draft.Candidates.Get(0).IsOn {
			t.Fatalf("the draft is %+v", draft)
		}
		screen.SetTargetQuery("LAPTOP 443")
		screen.SetTarget("laptop", true)
		screen.SetTarget("no such", true)
		next := screen.shows("", "").Draft
		if next.PickedCount != 2 || next.Candidates.Len() != 1 || next.SizeId != SidecarSizeLarge || next.Revision == draft.Revision {
			t.Fatalf("the draft is %+v", next)
		}
		// what was shown before isn't what is picked now
		screen.MakeInvite(draft.Revision)
		screen.shows("", "")
		screen.MakeInvite(next.Revision)
		screen.MakeInvite(next.Revision)
		snapshot := screen.shows("invite laptop+laptop/socket/tcp/443/web, read", SidecarNetworkShareOutcomeInvited)
		code := ""
		if sidecarNetworkShareCodeInSnapshot {
			code = "the-code"
		}
		if snapshot.Draft != nil || snapshot.Invite == nil || snapshot.Invite.Code != code || screen.InviteCode() != "the-code" || snapshot.Invite.Targets.Len() != 2 || snapshot.Invite.EndsAtMillis != 9 {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.Stop()
		if snapshot := screen.shows("", SidecarNetworkShareOutcomeInvited); snapshot.Invite != nil || screen.InviteCode() != "" {
			t.Fatal("the code outlived the screen")
		}
		// one that can't be shared leaves nothing picked
		screen.Start()
		screen.shows("read", SidecarNetworkShareOutcomeInvited)
		screen.StartShareOf("printer")
		if draft := screen.shows("candidates", "").Draft; draft.PickedCount != 0 || draft.CanMake {
			t.Fatalf("the draft is %+v", draft)
		}
		screen.CancelShare()
		if snapshot := screen.shows("", ""); snapshot.Draft != nil {
			t.Fatal("the draft is still open")
		}
	})
}

// No device has an address yet: the draft opens all the same, read and empty, by which an app says why there is nothing.
func TestSidecarNetworkSharesNothingToShareYet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, nil, nil)
		screen.shows("read", "")
		screen.source.stateLock.Lock()
		screen.source.offered = nil
		screen.source.stateLock.Unlock()
		screen.StartShareOf("laptop")
		draft := screen.shows("candidates", "").Draft
		if draft == nil || draft.IsReading || draft.Candidates.Len() != 0 || draft.Query != "" || draft.SizeId != SidecarSizeSmall || draft.CanMake {
			t.Fatalf("the draft is %+v", draft)
		}
	})
}

// A code is looked at first, and what is accepted is what the look showed.
func TestSidecarNetworkSharesAcceptWhatWasLookedAt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, nil, nil)
		screen.shows("read", "")
		screen.Look(" abc ")
		first := screen.shows("look abc", "").Look
		if first == nil || first.StateId != SidecarNetworkShareLookReady || first.NetworkId != "other-id" || first.NetworkName != "Other" || first.Targets.Len() != 1 {
			t.Fatalf("the look is %+v", first)
		}
		screen.source.set(func(source *testNetworkSharesSource) {
			source.offer = &sidecarNetworkShareOffer{networkId: "third-id", digest: "d2"}
		})
		screen.Look("abc")
		second := screen.shows("look abc", "").Look
		screen.Accept(first.Revision)
		screen.shows("", "")
		// the person left their key: the same yes can be given again
		screen.source.set(func(source *testNetworkSharesSource) {
			source.actErr = &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNotConfirmed}
		})
		screen.Accept(second.Revision)
		if snapshot := screen.shows("accept abc d2, read", SidecarNetworkShareOutcomeNotConfirmed); snapshot.Look == nil || snapshot.Look.IsAccepting {
			t.Fatalf("the look is %+v", snapshot.Look)
		}
		screen.source.set(func(source *testNetworkSharesSource) { source.actErr = nil })
		screen.Accept(second.Revision)
		if snapshot := screen.shows("accept abc d2, read", SidecarNetworkShareOutcomeAccepted); snapshot.Look != nil {
			t.Fatal("the look is still open")
		}
		screen.Look("abc")
		screen.shows("look abc", "")
		screen.Stop()
		if snapshot := screen.shows("", ""); snapshot.Look != nil {
			t.Fatal("the code outlived the screen")
		}
	})
}

// A code that offers nothing says why, and can't be accepted.
func TestSidecarNetworkSharesALookThatIsNotReady(t *testing.T) {
	for _, check := range []struct {
		err     error
		refused string
		stateId string
	}{
		{err: &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNoCode}, stateId: SidecarNetworkShareLookNoCode},
		{err: &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareLookOwn}, stateId: SidecarNetworkShareLookOwn},
		{err: &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeOffline}, stateId: SidecarNetworkShareLookOffline},
		{err: errors.New("no answer"), stateId: SidecarNetworkShareLookOffline},
		{refused: SidecarNetworkShareLookNoRoom, stateId: SidecarNetworkShareLookNoRoom},
		{refused: SidecarNetworkShareLookTooLarge, stateId: SidecarNetworkShareLookTooLarge},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			screen := openTestNetworkShares(t, ownerCtx, nil, nil)
			screen.shows("read", "")
			screen.source.set(func(source *testNetworkSharesSource) {
				source.lookErr = check.err
				source.offer = &sidecarNetworkShareOffer{networkId: "other-id", refusedId: check.refused, digest: "d1"}
			})
			screen.Look("abc")
			look := screen.shows("look abc", "").Look
			if look == nil || look.StateId != check.stateId {
				t.Fatalf("the look is %+v, not %s", look, check.stateId)
			}
			screen.Accept(look.Revision)
			screen.shows("", "")
		})
	}
}

// Turning on is asked about what the core reads for it, for the time that was picked, and sends exactly that back.
func TestSidecarNetworkSharesTurnOnWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, []*SidecarNetworkShare{testNetworkShare(SidecarNetworkShareSideGiven, "a", SidecarNetworkShareStateAccepted)}, nil)
		screen.shows("read", "")
		screen.Ask("a", SidecarNetworkShareActUse)
		screen.Ask("b", SidecarNetworkShareActTurnOn)
		screen.shows("", "")
		screen.Ask("a", SidecarNetworkShareActTurnOn)
		first := screen.shows("preview a", "").Review
		if first == nil || first.IsReading || first.LifetimeId != SidecarNetworkShareLifetimeWeek || first.Lifetimes.Len() != 4 ||
			first.ServersLearnId != SidecarNetworkShareServersLearnTurnOn ||
			first.Share.CheckNumber != "89ab cdef" || first.Share.Targets.Len() != 2 {
			t.Fatalf("the question is %+v", first)
		}
		screen.SetLifetime("forever")
		screen.SetLifetime(SidecarNetworkShareLifetimeHour)
		second := screen.shows("", "").Review
		if second.LifetimeId != SidecarNetworkShareLifetimeHour || second.Revision == first.Revision {
			t.Fatalf("the question is %+v", second)
		}
		screen.Confirm(first.Revision)
		screen.shows("", "")
		screen.source.set(func(source *testNetworkSharesSource) {
			source.acted = func(source *testNetworkSharesSource) { source.reading.given[0].StateId = SidecarNetworkShareStateOn }
		})
		screen.Confirm(second.Revision)
		screen.Confirm(second.Revision)
		snapshot := screen.shows("turn on a p1 hour, read", SidecarNetworkShareOutcomeOn)
		if snapshot.Review != nil || snapshot.Given.Get(0).StateId != SidecarNetworkShareStateOn || snapshot.Given.Get(0).IsActing {
			t.Fatalf("it is %+v", snapshot)
		}
	})
}

// Another network than the one the question names, or a share that isn't accepted any more, is never turned on.
func TestSidecarNetworkSharesAChangedShareIsNotTurnedOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, []*SidecarNetworkShare{testNetworkShare(SidecarNetworkShareSideGiven, "a", SidecarNetworkShareStateAccepted)}, nil)
		screen.shows("read", "")
		screen.source.set(func(source *testNetworkSharesSource) { source.shown.networkId = "third-id" })
		screen.Ask("a", SidecarNetworkShareActTurnOn)
		if snapshot := screen.shows("preview a, read", SidecarNetworkShareOutcomeChanged); snapshot.Review != nil {
			t.Fatalf("the question is %+v", snapshot.Review)
		}
		screen.source.set(func(source *testNetworkSharesSource) { source.shown.networkId = "other-id" })
		screen.Ask("a", SidecarNetworkShareActTurnOn)
		before := screen.shows("preview a", "").Review
		// the row changed under the question: it is asked anew, and the old yes does nothing
		screen.source.set(func(source *testNetworkSharesSource) { source.reading.given[0].NetworkName = "Another" })
		screen.source.tell()
		after := screen.shows("read, preview a", "").Review
		if after == nil || after.Revision == before.Revision || after.Share.NetworkName != "Another" {
			t.Fatalf("the question is %+v", after)
		}
		screen.Confirm(before.Revision)
		screen.shows("", "")
		screen.source.set(func(source *testNetworkSharesSource) { source.reading.given[0].StateId = SidecarNetworkShareStateEnded })
		screen.source.tell()
		if snapshot := screen.shows("read", SidecarNetworkShareOutcomeChanged); snapshot.Review != nil {
			t.Fatalf("the question is %+v", snapshot.Review)
		}
		screen.Confirm(after.Revision)
		screen.shows("", SidecarNetworkShareOutcomeChanged)
	})
}

// An act that waits for an approval goes on by itself after the yes, and says so after a no.
func TestSidecarNetworkSharesGoOnAfterAnApproval(t *testing.T) {
	for _, check := range []struct {
		answer  error
		outcome string
	}{
		{nil, SidecarNetworkShareOutcomeUsing},
		{&sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNotConfirmed}, SidecarNetworkShareOutcomeNotConfirmed},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			screen := openTestNetworkShares(t, ownerCtx, nil, []*SidecarNetworkShare{testNetworkShare(SidecarNetworkShareSideTaken, "a", SidecarNetworkShareStateReady)})
			screen.shows("read", "")
			screen.source.set(func(source *testNetworkSharesSource) {
				source.actErr = &sidecarNetworkShareRefusal{approvalId: "approval-1"}
			})
			screen.Ask("a", SidecarNetworkShareActUse)
			screen.Confirm(screen.shows("", "").Review.Revision)
			sidecarViewSettle()
			waiting := screen.app.read().Waiting
			if waiting == nil || waiting.ApprovalId != "approval-1" || waiting.ActId != SidecarNetworkShareActUse || waiting.Key != "a" {
				t.Fatalf("it waits for %+v", waiting)
			}
			// the approval's own page takes this one's place meanwhile
			screen.Stop()
			sidecarViewSettle()
			screen.source.take()
			screen.source.set(func(source *testNetworkSharesSource) { source.actErr = check.answer })
			screen.Start()
			sidecarViewSettle()
			snapshot := screen.app.read()
			if calls := screen.source.take(); strings.Count(calls, "use a") != 1 || snapshot.Waiting != nil || snapshot.Notice == nil || snapshot.Notice.OutcomeId != check.outcome {
				t.Fatalf("after %q it is %+v", calls, snapshot)
			}
		})
	}
}

// One without an answer is settled by the next read, where that can say.
func TestSidecarNetworkSharesSettleOneWithoutAnAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, []*SidecarNetworkShare{testNetworkShare(SidecarNetworkShareSideGiven, "a", SidecarNetworkShareStateOn)}, nil)
		screen.shows("read", "")
		screen.source.set(func(source *testNetworkSharesSource) { source.actErr = errors.New("no answer") })
		screen.Ask("a", SidecarNetworkShareActEnd)
		screen.Confirm(screen.shows("", "").Review.Revision)
		screen.shows("end a, read", SidecarNetworkShareOutcomeUnsure)
		screen.source.set(func(source *testNetworkSharesSource) { source.reading.given = nil })
		screen.source.tell()
		screen.shows("read", SidecarNetworkShareOutcomeEnded)
	})
}

// What is offered on each share, to an admin and to those who may not share.
func TestSidecarNetworkShareActs(t *testing.T) {
	given, taken := SidecarNetworkShareSideGiven, SidecarNetworkShareSideTaken
	for _, check := range []struct {
		sideId    string
		stateId   string
		reasonId  string
		blockedId string
		actIds    []string
	}{
		{given, SidecarNetworkShareStateInvited, "", "", []string{SidecarNetworkShareActWithdraw}},
		{given, SidecarNetworkShareStateInvitedElsewhere, "", "", []string{SidecarNetworkShareActWithdraw}},
		{given, SidecarNetworkShareStateAccepted, "", "", []string{SidecarNetworkShareActTurnOn, SidecarNetworkShareActWithdraw}},
		{given, SidecarNetworkShareStateRefused, SidecarNetworkShareReasonNoRoom, "", []string{SidecarNetworkShareActRemove}},
		{given, SidecarNetworkShareStateOn, "", "", []string{SidecarNetworkShareActEnd}},
		{given, SidecarNetworkShareStatePaused, SidecarNetworkShareReasonMakerLeft, "", []string{SidecarNetworkShareActEnd}},
		{given, SidecarNetworkShareStateEnded, SidecarNetworkShareReasonTime, "", []string{SidecarNetworkShareActTurnOn, SidecarNetworkShareActRemove}},
		{given, SidecarNetworkShareStateEnded, SidecarNetworkShareReasonEndedThere, "", []string{SidecarNetworkShareActRemove}},
		{taken, SidecarNetworkShareStateEnded, SidecarNetworkShareReasonTime, "", []string{SidecarNetworkShareActRemove}},
		{taken, SidecarNetworkShareStateUnfinished, "", "", []string{SidecarNetworkShareActEnd}},
		{taken, SidecarNetworkShareStateWaiting, "", "", []string{SidecarNetworkShareActEnd}},
		{taken, SidecarNetworkShareStateReady, "", "", []string{SidecarNetworkShareActUse, SidecarNetworkShareActEnd}},
		{taken, "of a later version", "", "", []string{SidecarNetworkShareActEnd}},
		{taken, SidecarNetworkShareStateReady, "", SidecarNetworkSharesBlockedNotAdmin, []string{SidecarNetworkShareActUse}},
		{taken, SidecarNetworkShareStateReady, "", SidecarNetworkSharesBlockedDevice, []string{}},
		{given, SidecarNetworkShareStateAccepted, "", SidecarNetworkSharesBlockedNotAdmin, []string{}},
		{given, SidecarNetworkShareStateAccepted, "", SidecarNetworkSharesBlockedPlan, []string{SidecarNetworkShareActWithdraw}},
		{given, SidecarNetworkShareStateEnded, SidecarNetworkShareReasonEndedHere, "", []string{}},
		{taken, SidecarNetworkShareStateEnded, SidecarNetworkShareReasonEndedHere, "", []string{}},
	} {
		share := testNetworkShare(check.sideId, "a", check.stateId)
		share.ReasonId = check.reasonId
		connect.AssertEqual(t, sidecarNetworkShareActs(share, check.blockedId), check.actIds)
	}
}

// A person who may not share is offered no new share and no code's entry, and sees what stands.
func TestSidecarNetworkSharesOfOneWhoMayNot(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, []*SidecarNetworkShare{testNetworkShare(SidecarNetworkShareSideGiven, "a", SidecarNetworkShareStateOn)}, nil)
		screen.source.set(func(source *testNetworkSharesSource) { source.reading.blockedId = SidecarNetworkSharesBlockedNotAdmin })
		snapshot := screen.shows("read", "")
		if snapshot.MayShare || snapshot.BlockedId != SidecarNetworkSharesBlockedNotAdmin || snapshot.GivenCount != 1 || snapshot.Given.Get(0).ActIds.Len() != 0 {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.StartShare()
		screen.Look("abc")
		screen.Ask("a", SidecarNetworkShareActEnd)
		if snapshot := screen.shows("", ""); snapshot.Draft != nil || snapshot.Look != nil || snapshot.Review != nil {
			t.Fatalf("it is %+v", snapshot)
		}
	})
}

// The page of a share that is gone says so. What an app does to a snapshot changes nothing here.
func TestSidecarNetworkSharesSelect(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestNetworkShares(t, ownerCtx, []*SidecarNetworkShare{testNetworkShare(SidecarNetworkShareSideGiven, "a", SidecarNetworkShareStateOn)}, nil)
		screen.shows("read", "")
		screen.Select("a")
		snapshot := screen.shows("", "")
		if snapshot.Selected == nil || snapshot.SelectedGone {
			t.Fatalf("it is %+v", snapshot)
		}
		// a snapshot of its own to write to: the app here watches that none it was given changes
		screen.GetSnapshot().Selected.Targets.Get(0).Name = "changed"
		if name := screen.GetSnapshot().Selected.Targets.Get(0).Name; name != "Laptop" {
			t.Fatalf("the name is %q", name)
		}
		screen.source.set(func(source *testNetworkSharesSource) { source.reading.given = nil })
		screen.source.tell()
		if snapshot := screen.shows("read", ""); snapshot.Selected != nil || !snapshot.SelectedGone {
			t.Fatalf("it is %+v", snapshot)
		}
		if screen.GetSnapshotSince(screen.GetSnapshot().Version) != nil {
			t.Fatal("nothing changed since")
		}
		if !slices.Equal(sidecarNetworkShareLifetimeIds, []string{"hour", "day", "week", "month"}) {
			t.Fatal("the lifetimes are the shortest first")
		}
	})
}
