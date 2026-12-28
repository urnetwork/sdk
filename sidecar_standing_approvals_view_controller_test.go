//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// The approvals that last as a test says them, counting what is asked. Safe for concurrent use.
type testStandingSource struct {
	stateLock sync.Mutex
	calls     []string
	reading   sidecarStandingReading
	readErr   error
	readDelay time.Duration
	// what a Take back answers, and what it leaves
	outcomeId string
	takeErr   error
	takeDelay time.Duration
	changed   func()
}

func (self *testStandingSource) set(change func(source *testStandingSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testStandingSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testStandingSource) follow(changed func()) Sub {
	self.set(func(source *testStandingSource) { source.changed = changed })
	return newSub(func() { self.set(func(source *testStandingSource) { source.changed = nil }) })
}

// Says that something changed.
func (self *testStandingSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

func (self *testStandingSource) read(ctx context.Context) (*sidecarStandingReading, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "read")
	// what a slow read answers is from when it began
	reading, err, delay := self.reading, self.readErr, self.readDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	// new values each time, as a source's are
	read := &sidecarStandingReading{unreadKindIds: reading.unreadKindIds, isCut: reading.isCut}
	for _, approval := range reading.approvals {
		read.approvals = append(read.approvals, approval.copied())
	}
	for _, ended := range reading.ended {
		copied := *ended
		copied.Approval = ended.Approval.copied()
		read.ended = append(read.ended, &copied)
	}
	return read, nil
}

func (self *testStandingSource) takeBack(ctx context.Context, key string) (string, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "take back "+key)
	delay := self.takeDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return "", err
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.outcomeId == SidecarStandingOutcomeDone && self.takeErr == nil {
		approvals := []*SidecarStandingApproval{}
		for _, approval := range self.reading.approvals {
			if approval.Key != key {
				approvals = append(approvals, approval)
			} else {
				self.reading.ended = append([]*SidecarStandingApprovalEnded{{Key: key + "@1", Approval: approval, EndedOnName: "Phone", EndedAtMillis: 1}}, self.reading.ended...)
			}
		}
		self.reading.approvals = approvals
	}
	return self.outcomeId, self.takeErr
}

type testStandingListener struct {
	changed func()
}

func (self *testStandingListener) StandingApprovalsChanged() {
	self.changed()
}

type testStandingScreen struct {
	*SidecarStandingApprovalsViewController
	t      *testing.T
	source *testStandingSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarStandingApprovalsSnapshot]
}

// An approval of kindId under key, "<kind>:<name>".
func testStandingApproval(kindId string, name string) *SidecarStandingApproval {
	return &SidecarStandingApproval{
		Key: kindId + ":" + name, KindId: kindId, GroupId: sidecarStandingGroupOf(kindId), Name: name, DeviceName: "Laptop", ApprovedOnDeviceName: "Phone", ApprovedAtMillis: 1000,
	}
}

func openTestStanding(t *testing.T, ownerCtx context.Context, approvals ...*SidecarStandingApproval) *testStandingScreen {
	return openTestStandingOver(t, ownerCtx, &testStandingSource{reading: sidecarStandingReading{approvals: approvals}, outcomeId: SidecarStandingOutcomeDone})
}

func openTestStandingOver(t *testing.T, ownerCtx context.Context, source *testStandingSource) *testStandingScreen {
	member := &testSessionsMember{}
	self := &testStandingScreen{
		SidecarStandingApprovalsViewController: newSidecarStandingApprovalsViewController(ownerCtx, source, member, defaultSidecarStandingApprovalsSettings()),
		t:                                      t,
		source:                                 source,
		member:                                 member,
	}
	self.app = &sidecarTestApp[SidecarStandingApprovalsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarStandingApprovalsSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarStandingApprovalsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testStandingListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// Fails unless the source was asked calls and the list shows approvals, "<name>[ taking][ <outcome>]" each, and the notice
// "<outcome> <name>", "" for none.
func (self *testStandingScreen) shows(calls string, approvals string, notice string) *SidecarStandingApprovalsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	return self.has(approvals, notice)
}

func (self *testStandingScreen) has(approvals string, notice string) *SidecarStandingApprovalsSnapshot {
	self.t.Helper()
	snapshot := self.app.read()
	shown := []string{}
	for _, approval := range snapshot.Approvals.getAll() {
		text := approval.Name
		if approval.IsTakingBack {
			text += " taking"
		}
		if approval.OutcomeId != "" {
			text += " " + approval.OutcomeId
		}
		shown = append(shown, text)
	}
	if text := strings.Join(shown, ", "); text != approvals {
		self.t.Fatalf("it shows %q, not %q", text, approvals)
	}
	said := ""
	if snapshot.Notice != nil {
		said = snapshot.Notice.OutcomeId + " " + snapshot.Notice.Approval.Name
	}
	if said != notice {
		self.t.Fatalf("it says %q, not %q", said, notice)
	}
	return snapshot
}

// Asks about the approval of key and confirms the question.
func (self *testStandingScreen) takeBackNow(key string) {
	self.t.Helper()
	self.AskTakeBack(key)
	sidecarViewSettle()
	review := self.app.read().Review
	if review == nil || review.Approval.Key != key {
		self.t.Fatalf("the question about %s is %+v", key, review)
	}
	self.Confirm(review.Revision)
}

// Nothing is taken back before the question about it is confirmed, and then once. It leaves the list, and the history
// says where it ended.
func TestSidecarStandingApprovalsTakeBackWhatWasConfirmed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStanding(t, ownerCtx, testStandingApproval(SidecarStandingKindRepository, "a"), testStandingApproval(SidecarStandingKindTemplate, "b"))
		screen.shows("read", "a, b", "")
		screen.Confirm("repository:a@1")
		screen.AskTakeBack("repository:no")
		screen.shows("", "a, b", "")
		screen.AskTakeBack("repository:a")
		review := screen.shows("", "a, b", "").Review
		if review == nil || review.Approval.Name != "a" {
			t.Fatalf("the question is %+v", review)
		}
		screen.CancelReview()
		screen.Confirm(review.Revision)
		if snapshot := screen.shows("", "a, b", ""); snapshot.Review != nil {
			t.Fatalf("the question is still open: %+v", snapshot.Review)
		}
		screen.source.set(func(source *testStandingSource) { source.takeDelay = time.Second })
		screen.takeBackNow("repository:a")
		screen.Confirm(review.Revision)
		time.Sleep(time.Second / 2)
		if a := screen.has("a taking, b", "").Approvals.Get(0); a.CanTakeBack {
			t.Fatal("it is offered again while it runs")
		}
		screen.AskTakeBack("repository:a")
		snapshot := screen.shows("take back repository:a, read", "b", "done a")
		if snapshot.Review != nil || snapshot.EndedCount != 1 || snapshot.Ended.Get(0).EndedOnName != "Phone" || snapshot.Ended.Get(0).Approval.Name != "a" {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.DismissNotice()
		screen.shows("", "b", "")
	})
}

// An approval that changed under the finger is another question: the old one's confirmation does nothing.
func TestSidecarStandingApprovalsAChangedApprovalIsAskedAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStanding(t, ownerCtx, testStandingApproval(SidecarStandingKindRepository, "a"))
		screen.shows("read", "a", "")
		screen.AskTakeBack("repository:a")
		before := screen.shows("", "a", "").Review
		// a read that says the same is no change
		version := screen.app.read().Version
		screen.source.tell()
		if snapshot := screen.shows("read", "a", ""); snapshot.Version != version || snapshot.Review.Revision != before.Revision {
			t.Fatalf("version %d after %d", snapshot.Version, version)
		}
		wider := testStandingApproval(SidecarStandingKindRepository, "a")
		wider.CloudComputers = true
		screen.source.set(func(source *testStandingSource) { source.reading.approvals = []*SidecarStandingApproval{wider} })
		screen.source.tell()
		after := screen.shows("read", "a", "").Review
		if after == nil || !after.Approval.CloudComputers || after.Revision == before.Revision {
			t.Fatalf("the question is %+v", after)
		}
		screen.Confirm(before.Revision)
		screen.shows("", "a", "")
		// it ended elsewhere: there is nothing to ask about
		screen.source.set(func(source *testStandingSource) { source.reading.approvals = nil })
		screen.source.tell()
		if snapshot := screen.shows("read", "", ""); snapshot.Review != nil || snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.Confirm(after.Revision)
		screen.shows("", "", "")
	})
}

// What came of a Take back is said, and a row that stands still keeps it until it is asked about again.
func TestSidecarStandingApprovalsSayWhatCameOfIt(t *testing.T) {
	for _, check := range []struct {
		outcomeId string
		err       error
		// after it, "" for a row that left
		row    string
		notice string
	}{
		{outcomeId: SidecarStandingOutcomeDoneUntold, row: "a", notice: "done_untold a"},
		{outcomeId: SidecarStandingOutcomeGone, row: "a", notice: "gone a"},
		{outcomeId: SidecarStandingOutcomeElsewhere, row: "a elsewhere", notice: "elsewhere a"},
		{outcomeId: SidecarStandingOutcomeDevice, row: "a device", notice: "device a"},
		{outcomeId: SidecarStandingOutcomeUnread, row: "a unread", notice: "unread a"},
		{outcomeId: SidecarStandingOutcomeOffline, row: "a offline", notice: "offline a"},
		{outcomeId: SidecarStandingOutcomeNotConfirmed, row: "a not_confirmed", notice: "not_confirmed a"},
		// the next read settles one that had no answer
		{err: errors.New("no answer"), row: "a still_there", notice: "still_there a"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			screen := openTestStanding(t, ownerCtx, testStandingApproval(SidecarStandingKindListen, "a"))
			screen.shows("read", "a", "")
			screen.source.set(func(source *testStandingSource) {
				source.outcomeId, source.takeErr = check.outcomeId, check.err
				// the read after it takes a while
				source.readDelay = time.Second
			})
			screen.takeBackNow("listen:a")
			time.Sleep(time.Second / 2)
			switch check.outcomeId {
			case SidecarStandingOutcomeDoneUntold, SidecarStandingOutcomeGone:
				// it leaves at once, and comes back only where the core still has it
				screen.has("", check.notice)
			case "":
				screen.has("a unsure", "unsure a")
			}
			screen.shows("take back listen:a, read", check.row, check.notice)
			screen.AskTakeBack("listen:a")
			if snapshot := screen.shows("", "a", ""); snapshot.Review == nil {
				t.Fatal("it isn't asked about again")
			}
		})
	}
}

// One without an answer that stands no more was taken back. While its kind can't be read nobody knows.
func TestSidecarStandingApprovalsSettleOneWithoutAnAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStanding(t, ownerCtx, testStandingApproval(SidecarStandingKindListen, "a"))
		screen.shows("read", "a", "")
		screen.source.set(func(source *testStandingSource) {
			source.outcomeId, source.takeErr = "", errors.New("no answer")
			source.reading = sidecarStandingReading{unreadKindIds: []string{SidecarStandingKindListen}}
		})
		screen.takeBackNow("listen:a")
		if snapshot := screen.shows("take back listen:a, read", "", "unsure a"); snapshot.Read.State != SidecarReadContent || snapshot.UnreadKindIds.Len() != 1 {
			t.Fatalf("a list that can't be read whole is %+v", snapshot.Read)
		}
		screen.source.set(func(source *testStandingSource) { source.reading = sidecarStandingReading{} })
		screen.source.tell()
		screen.shows("read", "", "done a")
	})
}

// Without a connection the list stays as it was last read, marked as old, and the next event reads it again.
func TestSidecarStandingApprovalsWithoutAConnection(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// never an empty list
		screen := openTestStandingOver(t, ownerCtx, &testStandingSource{readErr: &sidecarReadError{offline: true}})
		if read := screen.shows("read", "", "").Read; read.State != SidecarReadFailed || read.Stale != SidecarStaleOffline || !read.CanRetry {
			t.Fatalf("it is %+v", read)
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStanding(t, ownerCtx, testStandingApproval(SidecarStandingKindTemplate, "a"))
		screen.shows("read", "a", "")
		screen.source.set(func(source *testStandingSource) { source.readErr = &sidecarReadError{offline: true} })
		screen.source.tell()
		if read := screen.shows("read", "a", "").Read; read.State != SidecarReadContent || read.Stale != SidecarStaleOffline || read.UpdatedAtMillis == 0 {
			t.Fatalf("it is %+v", read)
		}
		screen.source.set(func(source *testStandingSource) { source.outcomeId = SidecarStandingOutcomeOffline })
		screen.takeBackNow("template:a")
		screen.shows("take back template:a, read", "a offline", "offline a")
		screen.source.set(func(source *testStandingSource) { source.readErr = nil })
		screen.source.tell()
		if read := screen.shows("read", "a offline", "offline a").Read; read.Stale != SidecarStaleNone {
			t.Fatalf("it is %+v", read)
		}
	})
}

// What this device can't end is shown with why, and is never asked about.
func TestSidecarStandingApprovalsThatEndElsewhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		approval := testStandingApproval(SidecarStandingKindPublish, "a")
		approval.BlockedId, approval.EndsOnDeviceName = SidecarStandingBlockedElsewhere, "Desk"
		screen := openTestStanding(t, ownerCtx, approval)
		if a := screen.shows("read", "a", "").Approvals.Get(0); a.CanTakeBack || a.BlockedId != SidecarStandingBlockedElsewhere || a.EndsOnDeviceName != "Desk" {
			t.Fatalf("it is %+v", a)
		}
		screen.AskTakeBack("publish:a")
		if snapshot := screen.shows("", "a", ""); snapshot.Review != nil {
			t.Fatalf("it is asked about: %+v", snapshot.Review)
		}
	})
}

// Up to 12 are one list, up to 100 are whole in their groups, and more are read in pages, with a filter and a search.
func TestSidecarStandingApprovalsAtEverySize(t *testing.T) {
	// one kind of each group
	kindIds := []string{
		SidecarStandingKindNetwork, SidecarStandingKindListen, SidecarStandingKindRepository, SidecarStandingKindTemplate, SidecarStandingKindProgramShare,
		SidecarStandingKindAssistant,
	}
	for _, check := range []struct {
		count  int
		sizeId string
		shown  int
		more   bool
		first  string
	}{
		{0, SidecarSizeSmall, 0, false, ""},
		{12, SidecarSizeSmall, 12, false, SidecarStandingGroupNetworks},
		{13, SidecarSizeMedium, 13, false, SidecarStandingGroupAssistants},
		{100, SidecarSizeMedium, 100, false, SidecarStandingGroupAssistants},
		{101, SidecarSizeLarge, 100, true, SidecarStandingGroupNetworks},
		{2000, SidecarSizeLarge, 100, true, SidecarStandingGroupNetworks},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			approvals := []*SidecarStandingApproval{}
			for i := range check.count {
				approvals = append(approvals, testStandingApproval(kindIds[i%len(kindIds)], fmt.Sprintf("name %d", i)))
			}
			screen := openTestStanding(t, ownerCtx, approvals...)
			sidecarViewSettle()
			snapshot := screen.app.read()
			if snapshot.ApprovalCount != int64(check.count) || snapshot.SizeId != check.sizeId || snapshot.Approvals.Len() != check.shown || snapshot.MoreApprovals != check.more {
				t.Fatalf("%d: %d, %s, %d shown, more %t", check.count, snapshot.ApprovalCount, snapshot.SizeId, snapshot.Approvals.Len(), snapshot.MoreApprovals)
			}
			if check.count == 0 {
				if snapshot.Read.State != SidecarReadEmpty {
					t.Fatalf("it is %+v", snapshot.Read)
				}
				return
			}
			if first := snapshot.Approvals.Get(0).GroupId; first != check.first {
				t.Fatalf("%d: the first is of %s, not %s", check.count, first, check.first)
			}
			if snapshot.Groups.Len() != len(sidecarStandingGroupIds) || snapshot.Groups.Get(0).GroupId != SidecarStandingGroupAssistants {
				t.Fatalf("%d: the groups are %+v", check.count, snapshot.Groups.getAll())
			}
			for pages := 0; screen.app.read().MoreApprovals; pages += 1 {
				if check.count < pages {
					t.Fatal("the list has no end")
				}
				screen.LoadMore()
				sidecarViewSettle()
			}
			if shown := screen.app.read().Approvals.Len(); shown != check.count {
				t.Fatalf("%d of %d are shown in the end", shown, check.count)
			}
			screen.SetFilter("no group")
			screen.SetFilter(SidecarStandingGroupRepositories)
			screen.SetQuery("NAME 8 laptop")
			sidecarViewSettle()
			snapshot = screen.app.read()
			if snapshot.FilterId != SidecarStandingGroupRepositories || snapshot.ApprovalCount != int64(check.count) || snapshot.MatchCount == 0 ||
				snapshot.MoreApprovals != (int64(snapshot.Approvals.Len()) < snapshot.MatchCount) || snapshot.MatchCount < int64(snapshot.Approvals.Len()) {
				t.Fatalf("%d: with a filter it is %+v", check.count, snapshot)
			}
			for _, approval := range snapshot.Approvals.getAll() {
				if approval.GroupId != SidecarStandingGroupRepositories || !strings.Contains(approval.Name, "8") {
					t.Fatalf("the filter lets %+v through", approval)
				}
			}
		})
	}
}

// A filter and a search stay on the page while they are on: when the group that is shown has nothing left, and when a long
// list gets short, so the person can always switch them off.
func TestSidecarStandingApprovalsKeepTheFilterInReach(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		approvals := []*SidecarStandingApproval{testStandingApproval(SidecarStandingKindNetwork, "partner")}
		for i := range 101 {
			approvals = append(approvals, testStandingApproval(SidecarStandingKindListen, fmt.Sprintf("port %d", i)))
		}
		screen := openTestStanding(t, ownerCtx, approvals...)
		screen.SetFilter(SidecarStandingGroupNetworks)
		screen.shows("read", "partner", "")
		screen.takeBackNow("network_share:partner")
		snapshot := screen.shows("take back network_share:partner, read", "", "done partner")
		if snapshot.Groups.Len() != 2 || snapshot.Groups.Get(1).GroupId != SidecarStandingGroupNetworks || snapshot.Groups.Get(1).Count != 0 {
			t.Fatalf("the groups are %+v", snapshot.Groups.getAll())
		}
		screen.SetFilter("")
		sidecarViewSettle()
		if snapshot := screen.app.read(); snapshot.Groups.Len() != 1 || snapshot.MatchCount != 101 {
			t.Fatalf("%d groups, %d approvals", snapshot.Groups.Len(), snapshot.MatchCount)
		}

		screen.SetQuery("port 7")
		screen.source.set(func(source *testStandingSource) { source.reading.approvals = approvals[1:4] })
		screen.source.tell()
		if snapshot := screen.shows("read", "", "done partner"); snapshot.SizeId != SidecarSizeLarge || snapshot.ApprovalCount != 3 {
			t.Fatalf("%s of %d", snapshot.SizeId, snapshot.ApprovalCount)
		}
		screen.SetQuery("")
		if snapshot := screen.shows("", "port 0, port 1, port 2", "done partner"); snapshot.SizeId != SidecarSizeSmall {
			t.Fatalf("it is drawn %s", snapshot.SizeId)
		}
	})
}

// The page of one approval follows it, stays while it can't be read, and is left when it stands no more.
func TestSidecarStandingApprovalsOpenOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		a := testStandingApproval(SidecarStandingKindListen, "a")
		screen := openTestStanding(t, ownerCtx, a, testStandingApproval(SidecarStandingKindTemplate, "b"))
		screen.Select("listen:a")
		if snapshot := screen.shows("read", "a, b", ""); snapshot.Selected == nil || snapshot.Selected.Name != "a" || snapshot.SelectedGone {
			t.Fatalf("it opened %+v", snapshot.Selected)
		}
		screen.source.set(func(source *testStandingSource) {
			source.reading = sidecarStandingReading{unreadKindIds: []string{SidecarStandingKindListen}}
		})
		screen.source.tell()
		if snapshot := screen.shows("read", "", ""); snapshot.Selected == nil || snapshot.SelectedGone {
			t.Fatalf("while its kind can't be read it is %+v", snapshot.Selected)
		}
		screen.source.set(func(source *testStandingSource) {
			source.reading = sidecarStandingReading{approvals: []*SidecarStandingApproval{a}}
		})
		screen.source.tell()
		screen.shows("read", "a", "")
		screen.takeBackNow("listen:a")
		if snapshot := screen.shows("take back listen:a, read", "", "done a"); snapshot.Selected != nil || !snapshot.SelectedGone {
			t.Fatalf("after it was taken back it is %+v", snapshot.Selected)
		}
		screen.Select("")
		if snapshot := screen.shows("", "", "done a"); snapshot.SelectedGone {
			t.Fatal("no page is open")
		}
	})
}

// A page that is left asks nothing any more and forgets its question. One that another member opened shows nothing.
func TestSidecarStandingApprovalsForgetWhenLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStanding(t, ownerCtx, testStandingApproval(SidecarStandingKindListen, "a"))
		screen.shows("read", "a", "")
		screen.AskTakeBack("listen:a")
		review := screen.shows("", "a", "").Review
		screen.Stop()
		if snapshot := screen.shows("", "a", ""); snapshot.Review != nil {
			t.Fatal("the question outlived its page")
		}
		screen.source.tell()
		screen.Start()
		screen.Confirm(review.Revision)
		screen.shows("read", "a", "")
		screen.member.leave()
		screen.Refresh()
		screen.takeLeft()
	})
}

func (self *testStandingScreen) takeLeft() {
	self.t.Helper()
	sidecarViewSettle()
	if snapshot := self.app.read(); snapshot.Approvals.Len() != 0 || snapshot.Read.State != SidecarReadNotAllowed {
		self.t.Fatalf("for another member it is %+v", snapshot)
	}
	self.AskTakeBack("listen:a")
	sidecarViewSettle()
	if asked := self.source.take(); asked != "" {
		self.t.Fatalf("the source was asked %q for a member who left", asked)
	}
}

// Every kind that the core has a name for is one the page knows, in a group of its own.
func TestSidecarStandingGroups(t *testing.T) {
	for kindId, groupId := range map[string]string{
		SidecarStandingKindProgramShare: SidecarStandingGroupPrograms, SidecarStandingKindProgramSchedule: SidecarStandingGroupPrograms,
		SidecarStandingKindRepository: SidecarStandingGroupRepositories, SidecarStandingKindAlwaysFinish: SidecarStandingGroupRepositories,
		SidecarStandingKindTemplate: SidecarStandingGroupRepeated, SidecarStandingKindListen: SidecarStandingGroupDevices,
		SidecarStandingKindPublish: SidecarStandingGroupDevices, SidecarStandingKindForward: SidecarStandingGroupDevices,
		SidecarStandingKindRoute: SidecarStandingGroupDevices, SidecarStandingKindDevice: SidecarStandingGroupDevices,
		SidecarStandingKindAccess: SidecarStandingGroupDevices, SidecarStandingKindNetwork: SidecarStandingGroupNetworks,
		"a later kind": SidecarStandingGroupDevices,
	} {
		if got := sidecarStandingGroupOf(kindId); got != groupId {
			t.Errorf("%s is among the %s, not the %s", kindId, got, groupId)
		}
	}
}
