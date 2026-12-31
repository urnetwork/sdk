//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// The pages of bringing files into the network's storage and of its full copies, over cores that stand in: what a person is
// told before something is lost, and that nothing is called whole that isn't.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testCopiesSource struct {
	stateLock sync.Mutex
	changed   func()
	value     *sidecar.StorageCopies
	marks     []string
	removed   []sidecar.Id
	deleted   []sidecar.Id
	// a device that our servers refuse a yes by until it is signed out, nil for none, and what was signed out
	other *sidecar.Id
	lost  []sidecar.Id
}

func (self *testCopiesSource) follow(ctx context.Context, changed func()) {
	self.stateLock.Lock()
	self.changed = changed
	self.stateLock.Unlock()
	changed()
}

func (self *testCopiesSource) reading(ctx context.Context) (*sidecar.StorageCopies, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.value, nil
}

func (self *testCopiesSource) show(copy sidecar.StorageCopy) {
	self.stateLock.Lock()
	self.value = &sidecar.StorageCopies{Offered: true, HolderName: "desk", Copies: []*sidecar.StorageCopy{&copy}}
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

func (self *testCopiesSource) setCopy(ctx context.Context, sidecarId sidecar.Id, on bool) (*SidecarResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removed = append(self.removed, sidecarId)
	return &SidecarResult{Ok: true}, nil
}

func (self *testCopiesSource) deleteCopy(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deleted = append(self.deleted, sidecarId)
	return &SidecarResult{Ok: true}, nil
}

func (self *testCopiesSource) takeOver(ctx context.Context, sidecarId sidecar.Id, missingMark string) (*SidecarResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.marks = append(self.marks, missingMark)
	if self.other != nil {
		value := *self.value
		value.OtherHolderId, value.OtherHolderName, value.OtherHolderSinceMs = self.other, "studio", 5000
		self.value = &value
		return &SidecarResult{Code: sidecar.StorageRefusalOtherHolder, Message: "synthetic"}, nil
	}
	return &SidecarResult{Ok: true}, nil
}

func (self *testCopiesSource) holderLost(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.other == nil || sidecarId != *self.other {
		return &SidecarResult{Code: sidecar.StorageRefusalRefused, Message: "synthetic"}, nil
	}
	self.lost, self.other = append(self.lost, sidecarId), nil
	value := *self.value
	value.OtherHolderId, value.OtherHolderName, value.OtherHolderSinceMs = nil, "", 0
	self.value = &value
	return &SidecarResult{Ok: true}, nil
}

// A copy takes the lost holder's place only by a yes to the question that lists what it doesn't have, as that stands now.
func TestSidecarStorageCopiesTakeOverNamesWhatIsLost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		copy := sidecar.StorageCopy{
			SidecarId: sidecar.NewId(), Name: "attic", State: sidecar.StorageCopyBehind, UnreadCount: 1, CurrentAtMs: 1000, CanTakeOver: true,
			MissingKnown: true, MissingCount: 3, MissingNames: []string{"taxes", "notes"}, MissingMark: "a", HolderUnreadCount: 2,
		}
		key := copy.SidecarId.String()
		source := &testCopiesSource{}
		source.show(copy)
		page := newSidecarStorageCopiesViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		settled := func() *SidecarStorageCopiesSnapshot {
			sidecarViewSettle()
			return page.GetSnapshot()
		}
		connect.AssertEqual(t, settled().TakeOverQuestion == nil, true)

		page.AskTakeOver(key)
		question := settled().TakeOverQuestion
		connect.AssertEqual(t, question.DeviceName, "attic")
		connect.AssertEqual(t, question.OldName, "desk")
		connect.AssertEqual(t, question.MissingCount, int64(3))
		connect.AssertEqual(t, question.MissingNames.Len(), 2)
		connect.AssertEqual(t, question.MissingNames.Get(0), "notes")
		connect.AssertEqual(t, question.MoreCount, int64(1))
		connect.AssertEqual(t, question.LeftOutCount, int64(2))
		connect.AssertEqual(t, settled().Rows.Get(0).LeftOutCount, int64(2))
		connect.AssertEqual(t, question.CanConfirm, true)

		// more is missing than the person was shown: their yes was to another question
		copy.MissingCount, copy.MissingMark = 4, "b"
		source.show(copy)
		connect.AssertEqual(t, settled().TakeOverQuestion.MissingCount, int64(4))
		page.ConfirmTakeOver(question.QuestionVersion)
		settled()
		connect.AssertEqual(t, len(source.marks), 0)

		// what is missing isn't known: nothing to say yes to
		copy.MissingKnown = false
		source.show(copy)
		question = settled().TakeOverQuestion
		connect.AssertEqual(t, question.MissingKnown, false)
		connect.AssertEqual(t, question.CanConfirm, false)
		page.ConfirmTakeOver(question.QuestionVersion)
		settled()
		connect.AssertEqual(t, len(source.marks), 0)

		copy.MissingKnown = true
		source.show(copy)
		question = settled().TakeOverQuestion
		page.ConfirmTakeOver(question.QuestionVersion)
		connect.AssertEqual(t, settled().TakeOverQuestion == nil, true)
		connect.AssertEqual(t, source.marks, []string{"b"})

		// the holder is heard again: the question closes by itself
		page.AskTakeOver(key)
		connect.AssertEqual(t, settled().TakeOverQuestion != nil, true)
		copy.CanTakeOver = false
		source.show(copy)
		connect.AssertEqual(t, settled().TakeOverQuestion == nil, true)
	})
}

// The storage from before a move is no full copy, and it takes the lost place by the same question.
func TestSidecarStorageCopiesTheOldDeviceGoesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		copy := sidecar.StorageCopy{SidecarId: sidecar.NewId(), Name: "attic", State: sidecar.StorageCopyLeft, CurrentAtMs: 1000}
		source := &testCopiesSource{}
		source.show(copy)
		page := newSidecarStorageCopiesViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		sidecarViewSettle()
		shown := page.GetSnapshot()
		connect.AssertEqual(t, shown.CopyCount, int64(0))
		connect.AssertEqual(t, shown.Rows.Get(0).StateId, SidecarStorageCopyLeft)
		connect.AssertEqual(t, shown.Rows.Get(0).ActionId, SidecarStorageCopyActionNone)

		copy.CanTakeOver, copy.MissingKnown, copy.MissingMark = true, true, "a"
		source.show(copy)
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().Rows.Get(0).ActionId, SidecarStorageCopyActionTakeOver)
		page.AskTakeOver(copy.SidecarId.String())
		sidecarViewSettle()
		question := page.GetSnapshot().TakeOverQuestion
		connect.AssertEqual(t, question.CanConfirm, true)
		page.ConfirmTakeOver(question.QuestionVersion)
		sidecarViewSettle()
		connect.AssertEqual(t, source.marks, []string{"a"})
	})
}

// A copy that has what the storage doesn't is deleted by an action of its own, and "Remove copy" never does it.
func TestSidecarStorageCopiesDeleteIsItsOwnAction(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		copy := sidecar.StorageCopy{
			SidecarId: sidecar.NewId(), Name: "attic", ThisDevice: true, State: sidecar.StorageCopyCurrent, CurrentAtMs: 1000, CanRemove: true,
		}
		key := copy.SidecarId.String()
		source := &testCopiesSource{}
		source.show(copy)
		page := newSidecarStorageCopiesViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		row := func() *SidecarStorageCopyRow {
			sidecarViewSettle()
			return page.GetSnapshot().Rows.Get(0)
		}
		connect.AssertEqual(t, row().ActionId, SidecarStorageCopyActionRemove)
		page.Delete(key)
		row()
		connect.AssertEqual(t, len(source.deleted), 0)

		copy.State, copy.CanDelete = sidecar.StorageCopyAhead, true
		source.show(copy)
		connect.AssertEqual(t, row().StateId, SidecarStorageCopyAhead)
		connect.AssertEqual(t, row().ActionId, SidecarStorageCopyActionDelete)
		connect.AssertEqual(t, row().CanRemove, true)
		page.Delete(key)
		row()
		connect.AssertEqual(t, source.deleted, []sidecar.Id{copy.SidecarId})
		connect.AssertEqual(t, len(source.removed), 0)
	})
}

type testJoinSource struct {
	value   *sidecar.StorageJoinPage
	allowed []string
	brought []sidecar.Id
}

func (self *testJoinSource) follow(ctx context.Context, changed func()) {
	changed()
}

func (self *testJoinSource) reading(ctx context.Context) (*sidecar.StorageJoinPage, error) {
	return self.value, nil
}

func (self *testJoinSource) answer(ctx context.Context, answer *sidecar.StorageJoinAnswer) (*SidecarResult, error) {
	return &SidecarResult{Ok: true}, nil
}

func (self *testJoinSource) askAgain(ctx context.Context) (*SidecarResult, error) {
	return &SidecarResult{Ok: true}, nil
}

func (self *testJoinSource) readers(ctx context.Context, reader *sidecar.StorageBroughtReader, allow bool) (*SidecarResult, error) {
	self.allowed = append(self.allowed, reader.Mark)
	return &SidecarResult{Ok: true}, nil
}

func (self *testJoinSource) seen(ctx context.Context) (*SidecarResult, error) {
	return &SidecarResult{Ok: true}, nil
}

func (self *testJoinSource) bring(ctx context.Context, repoId *sidecar.Id) (*SidecarResult, error) {
	self.brought = append(self.brought, *repoId)
	return &SidecarResult{Ok: true}, nil
}

// What stayed can be brought from its row, a rule of the device's own can't, and the page closes once its end was read though
// something stayed: the next one shows it again.
func TestSidecarStorageJoinBringsWhatStayed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		repoId := sidecar.NewId()
		source := &testJoinSource{value: &sidecar.StorageJoinPage{Stage: sidecar.StorageJoinPageDone, SomeStays: true, Stays: []*sidecar.StorageStayed{
			{RepoId: &repoId, Kind: sidecar.StorageBroughtAddresses, Reason: sidecar.StorageStaysReaders},
			{Kind: sidecar.StorageBroughtSettings, Name: "a rule", Reason: sidecar.StorageStaysAccess},
		}}}
		page := newSidecarStorageJoinViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		sidecarViewSettle()
		stays := page.GetSnapshot().Stays
		connect.AssertEqual(t, stays.Len(), 2)
		connect.AssertEqual(t, []bool{stays.Get(0).CanBring, stays.Get(1).CanBring}, []bool{true, false})
		connect.AssertEqual(t, stays.Get(0).KindId, SidecarStorageBroughtAddresses)
		page.BringStayed(stays.Get(1).Key)
		sidecarViewSettle()
		page.BringStayed(stays.Get(0).Key)
		sidecarViewSettle()
		connect.AssertEqual(t, source.brought, []sidecar.Id{repoId})
		page.Done()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarStorageJoinNone)
		again := newSidecarStorageJoinViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		again.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, again.GetSnapshot().StateId, SidecarStorageJoinDoneSome)
	})
}

// The page and the row of Account > Storage say that everything came by the core's one answer, and not while something stayed.
func TestSidecarStorageJoinSaysWhatStayed(t *testing.T) {
	for _, stays := range []bool{false, true} {
		stateId := map[bool]string{false: SidecarStorageJoinDone, true: SidecarStorageJoinDoneSome}[stays]
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testJoinSource{value: &sidecar.StorageJoinPage{Stage: sidecar.StorageJoinPageDone, SomeStays: stays}}
			page := newSidecarStorageJoinViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
			page.Start()
			sidecarViewSettle()
			connect.AssertEqual(t, page.GetSnapshot().StateId, stateId)
		})
		reading := testNetworkReading(nil)
		reading.status.JoinStage, reading.status.JoinStays = SidecarStorageJoinDone, stays
		testStoragePageShown(t, reading, func(t *testing.T, page *testStoragePage) {
			connect.AssertEqual(t, page.app.read().JoinStateId, stateId)
		})
	}
}

// A yes to readers is for the people it was shown with: once somebody else is among them, the old row's key does nothing.
func TestSidecarStorageJoinAllowsTheReadersShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		repoId := sidecar.NewId()
		shown := func(mark string, people ...string) *sidecar.StorageJoinPage {
			return &sidecar.StorageJoinPage{Stage: sidecar.StorageJoinPageBringing, Readers: []*sidecar.StorageBroughtReader{
				{RepoId: repoId, Name: "notes", People: people, PeopleCount: int64(len(people)), Mark: mark},
			}}
		}
		source := &testJoinSource{value: shown("a", "ana")}
		page := newSidecarStorageJoinViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		sidecarViewSettle()
		key := page.GetSnapshot().Readers.Get(0).Key
		source.value = shown("b", "ana", "ben")
		time.Sleep(2 * sidecarStorageAskedWaitingInterval)
		sidecarViewSettle()
		page.AllowReaders(key)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.allowed), 0)
		page.AllowReaders(page.GetSnapshot().Readers.Get(0).Key)
		sidecarViewSettle()
		connect.AssertEqual(t, source.allowed, []string{"b"})
	})
}

type testBringBackSource struct {
	sidecarStorageBringBackSource
	value  *sidecar.StorageBringBackPage
	copies int
}

func (self *testBringBackSource) follow(ctx context.Context, changed func()) {
	changed()
}

func (self *testBringBackSource) reading(ctx context.Context) (*sidecar.StorageBringBackPage, error) {
	return self.value, nil
}

func (self *testBringBackSource) checkCopy(ctx context.Context) (*SidecarResult, error) {
	self.copies += 1
	return &SidecarResult{Ok: true}, nil
}

// This device's full copy is picked only where it has something the storage doesn't have.
func TestSidecarStorageBringBackPicksTheCopy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, has := range []bool{false, true} {
			source := &testBringBackSource{value: &sidecar.StorageBringBackPage{Stage: sidecar.StorageBringBackPick, CanPickCopy: has}}
			page := newSidecarStorageBringBackViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
			page.Start()
			sidecarViewSettle()
			connect.AssertEqual(t, page.GetSnapshot().CanPickCopy, has)
			page.CheckCopy()
			sidecarViewSettle()
			connect.AssertEqual(t, source.copies == 1, has)
		}
	})
}

// What can't come back, since somebody new could read it or it is a git repository, says why while the rest is chosen, and
// still at the end.
func TestSidecarStorageBringBackSaysWhatCantComeBack(t *testing.T) {
	for _, stayed := range []struct{ core, shown string }{
		{sidecar.StorageStaysNewReaders, SidecarStorageStaysNewReaders},
		{sidecar.StorageStaysGit, SidecarStorageStaysGit}, {sidecar.StorageStaysGitFile, SidecarStorageStaysGitFile},
	} {
		for _, stage := range []sidecar.StorageBringBackStage{sidecar.StorageBringBackChoose, sidecar.StorageBringBackDone} {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := &testBringBackSource{value: &sidecar.StorageBringBackPage{Stage: stage, Parts: []*sidecar.StorageBringBackPart{
					{Key: "a", Kind: sidecar.StorageBroughtRepositories, Name: "notes", State: sidecar.StorageBringBackMissing, Count: 1, CanChoose: true, Chosen: true},
					{Key: "b", Kind: sidecar.StorageBroughtRepositories, Name: "code", State: sidecar.StorageBringBackMissing, Count: 1, Stayed: stayed.core},
				}}}
				page := newSidecarStorageBringBackViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
				page.Start()
				sidecarViewSettle()
				snapshot := page.GetSnapshot()
				rows := map[string]*SidecarStorageBringBackRow{}
				for _, row := range snapshot.Rows.getAll() {
					rows[row.Key] = row
				}
				connect.AssertEqual(t, []any{rows["a"].StayedId, rows["b"].StayedId, rows["b"].CanChoose, rows["b"].Chosen}, []any{"", stayed.shown, false, false})
				// everything that can come is chosen, whatever stays
				connect.AssertEqual(t, snapshot.AllChosen, true)
			})
		}
	}
}
