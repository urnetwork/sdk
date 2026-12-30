//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The device that a page asks about: its name, else the beginning of its id, and none for a page without one.
func TestSidecarStorageOtherHolderOfAPage(t *testing.T) {
	connect.AssertEqual(t, sidecarStorageOtherHolderOf(nil), SidecarStorageOtherHolder{})
	connect.AssertEqual(t, sidecarStorageOtherHolderOf(&sidecar.StorageCopies{}), SidecarStorageOtherHolder{})
	holderId := sidecar.NewId()
	key := holderId.String()
	other := sidecarStorageOtherHolderOf(&sidecar.StorageCopies{OtherHolderId: &holderId, OtherHolderSinceMs: 7})
	connect.AssertEqual(t, other, SidecarStorageOtherHolder{Key: key, ShortId: key[:8], SinceMillis: 7})
	connect.AssertEqual(t, other.shown(key) == nil, true)
	connect.AssertEqual(t, *other.shown(""), other)
}

// A yes to a copy that our servers refuse by a device that this one never heard of opens the question about it. The word signs
// out that very device and sends the same yes again; a no does nothing, and the next yes asks anew.
func TestSidecarStorageCopiesAskAboutAnUnknownHolder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		copy, otherId := sidecar.StorageCopy{
			SidecarId: sidecar.NewId(), Name: "attic", State: sidecar.StorageCopyCurrent, CurrentAtMs: 1000, CanTakeOver: true, MissingKnown: true, MissingMark: "a",
		}, sidecar.NewId()
		source := &testCopiesSource{other: &otherId}
		source.show(copy)
		page := newSidecarStorageCopiesViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		settled := func() *SidecarStorageCopiesSnapshot {
			sidecarViewSettle()
			return page.GetSnapshot()
		}
		yes := func() *SidecarStorageCopiesSnapshot {
			page.AskTakeOver(copy.SidecarId.String())
			page.ConfirmTakeOver(settled().TakeOverQuestion.QuestionVersion)
			return settled()
		}
		connect.AssertEqual(t, settled().OtherHolder == nil, true)

		shown := yes()
		connect.AssertEqual(t, *shown.OtherHolder, SidecarStorageOtherHolder{Key: otherId.String(), Name: "studio", ShortId: otherId.String()[:8], SinceMillis: 5000})
		connect.AssertEqual(t, []string{shown.NoticeId, shown.NoticeText}, []string{SidecarStorageNoticeOtherHolder, ""})

		page.CancelHolderLost()
		connect.AssertEqual(t, settled().OtherHolder == nil, true)
		page.ConfirmHolderLost(otherId.String())
		page.ConfirmHolderLost(sidecar.NewId().String())
		settled()
		connect.AssertEqual(t, []int{len(source.marks), len(source.lost)}, []int{1, 0})

		connect.AssertEqual(t, yes().OtherHolder == nil, false)
		page.ConfirmHolderLost(otherId.String())
		shown = settled()
		connect.AssertEqual(t, shown.OtherHolder == nil && shown.NoticeId == "" && shown.ActId == "", true)
		connect.AssertEqual(t, source.lost, []sidecar.Id{otherId})
		connect.AssertEqual(t, source.marks, []string{"a", "a", "a"})
	})
}

// The end of a restore asks the same and goes on with the words that were entered. Where nobody knows whether the device was
// signed out the question stays; a refusal, a no, and a page that was hidden, let the words go.
func TestSidecarStorageRestoreAsksAboutAnUnknownHolder(t *testing.T) {
	other := SidecarStorageOtherHolder{Key: "o1", Name: "studio", ShortId: "o1"}
	for _, one := range []struct {
		name   string
		answer func(page *testStorageRestorePage)
		acts   []string
		open   bool
		error  string
	}{
		{name: "a yes", answer: func(page *testStorageRestorePage) { page.ConfirmHolderLost("o1") }, acts: []string{"go on", "lost o1", "go on"}},
		{name: "a yes to another", answer: func(page *testStorageRestorePage) { page.ConfirmHolderLost("o2") }, acts: []string{"go on"}, open: true,
			error: SidecarStorageRestoreErrorOtherHolder},
		{name: "a yes that fails, then one that doesn't", answer: func(page *testStorageRestorePage) {
			page.source.set(func() { page.source.lostErr = errors.New("synthetic") })
			page.ConfirmHolderLost("o1")
			if now := page.settled(); now.OtherHolder == nil || now.ErrorId != "synthetic" {
				t.Fatalf("a device that wasn't signed out: %+v", now)
			}
			page.source.set(func() { page.source.lostErr = nil })
			page.ConfirmHolderLost("o1")
		}, acts: []string{"go on", "lost o1", "lost o1", "go on"}},
		{name: "a yes that our servers refuse", answer: func(page *testStorageRestorePage) {
			page.source.set(func() { page.source.lostErr = errors.New(SidecarStorageRestoreErrorSignedIn) })
			page.ConfirmHolderLost("o1")
		}, acts: []string{"go on", "lost o1"}, error: SidecarStorageRestoreErrorSignedIn},
		{name: "a no", answer: func(page *testStorageRestorePage) {
			page.CancelHolderLost()
			page.settled()
			page.ConfirmHolderLost("o1")
		}, acts: []string{"go on"}, error: SidecarStorageRestoreErrorOtherHolder},
		{name: "a hidden page", answer: func(page *testStorageRestorePage) {
			page.Stop()
			page.settled()
			page.Start()
			page.settled()
			page.ConfirmHolderLost("o1")
		}, acts: []string{"go on"}, error: SidecarStorageRestoreErrorOtherHolder},
	} {
		t.Log(one.name)
		testStorageRestoreShown(t, SidecarStorageRestoreAdmitted, func(t *testing.T, page *testStorageRestorePage) {
			page.source.set(func() { page.source.other = other })
			page.GoOn(testStorageRestoreWords)
			if now := page.settled(); now.OtherHolder == nil || *now.OtherHolder != other || now.ErrorId != SidecarStorageRestoreErrorOtherHolder || now.ActId != "" {
				t.Fatalf("%s: before it: %+v", one.name, now)
			}
			one.answer(page)
			if now := page.settled(); (now.OtherHolder != nil) != one.open || now.ErrorId != one.error || !slices.Equal(page.asked(), one.acts) {
				t.Fatalf("%s: %+v, asked %q", one.name, now, page.asked())
			}
			if (page.goOnCode != nil) != one.open {
				t.Fatalf("%s: the words are kept: %t", one.name, page.goOnCode != nil)
			}
		})
	}
}

// The storage's cloud computer asks the same, and opens with the word.
func TestStorageEnclaveAsksAboutAnUnknownHolder(t *testing.T) {
	told := testStorageEnclaveLocked()
	told.errorId, told.otherHolder = SidecarStorageEnclaveErrorOtherHolder, SidecarStorageOtherHolder{Key: "o1", ShortId: "o1"}
	testStorageEnclaveShown(t, told, func(t *testing.T, page *testStorageEnclavePage) {
		if shown := page.settled(); shown.OtherHolder == nil || shown.OtherHolder.Key != "o1" || shown.ErrorId != SidecarStorageEnclaveErrorOtherHolder {
			t.Fatalf("a start that our servers refused: %+v", shown)
		}
		page.CancelHolderLost()
		if shown := page.settled(); shown.OtherHolder != nil || shown.ErrorId != SidecarStorageEnclaveErrorOtherHolder || !shown.CanUnlock {
			t.Fatalf("after a no: %+v", shown)
		}
		page.ConfirmHolderLost("o1")
		page.settled()
		connect.AssertEqual(t, len(page.source.called("lost"))+len(page.source.called("unlock")), 0)

		page.Unlock()
		if shown := page.settled(); shown.OtherHolder == nil {
			t.Fatalf("the next press doesn't ask: %+v", shown)
		}
		page.source.set(func() {
			page.source.after = &sidecarStorageEnclaveReading{held: true, opens: true, cloudId: SidecarCloudGoogle, key: "s1"}
		})
		page.ConfirmHolderLost("o1")
		if shown := page.settled(); shown.StateId != SidecarStorageEnclaveNone || shown.OtherHolder != nil {
			t.Fatalf("after the word: %+v", shown)
		}
		connect.AssertEqual(t, page.source.called("lost"), []string{"lost o1"})
		connect.AssertEqual(t, page.source.called("unlock"), []string{"unlock s1", "unlock s1"})
	})
}

// A page that is behind sends the yes to a question that isn't open any more. It signs nobody out, on each of the three pages:
// neither the device that it names nor the one that the page asks about by now, and nobody once no question is open.
func TestAYesOfAPageThatIsBehindSignsNobodyOut(t *testing.T) {
	first, second := SidecarStorageOtherHolder{Key: "o1", ShortId: "o1"}, SidecarStorageOtherHolder{Key: "o2", ShortId: "o2"}

	testStorageRestoreShown(t, SidecarStorageRestoreAdmitted, func(t *testing.T, page *testStorageRestorePage) {
		for _, other := range []SidecarStorageOtherHolder{first, second} {
			page.CancelHolderLost()
			page.source.set(func() { page.source.other = other })
			page.GoOn(testStorageRestoreWords)
			if now := page.settled(); now.OtherHolder == nil || *now.OtherHolder != other {
				t.Fatalf("the restore asks %+v", now.OtherHolder)
			}
		}
		page.ConfirmHolderLost(first.Key)
		if now := page.settled(); now.OtherHolder == nil || *now.OtherHolder != second {
			t.Errorf("the restore, after a yes to the question before: %+v", now.OtherHolder)
		}
		page.CancelHolderLost()
		page.ConfirmHolderLost(second.Key)
		page.settled()
		connect.AssertEqual(t, page.asked(), []string{"go on", "go on"})
	})

	told := testStorageEnclaveLocked()
	told.errorId, told.otherHolder = SidecarStorageEnclaveErrorOtherHolder, first
	testStorageEnclaveShown(t, told, func(t *testing.T, page *testStorageEnclavePage) {
		page.settled()
		page.source.set(func() { page.source.told.otherHolder = second })
		page.Refresh()
		if now := page.settled(); now.OtherHolder == nil || *now.OtherHolder != second {
			t.Fatalf("the cloud computer's line asks %+v", now.OtherHolder)
		}
		page.ConfirmHolderLost(first.Key)
		page.settled()
		page.source.set(func() { page.source.told.errorId, page.source.told.otherHolder = "", SidecarStorageOtherHolder{} })
		page.Refresh()
		page.settled()
		page.ConfirmHolderLost(second.Key)
		page.settled()
		connect.AssertEqual(t, len(page.source.called("lost"))+len(page.source.called("unlock")), 0)
	})

	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		copy, firstId, secondId := sidecar.StorageCopy{
			SidecarId: sidecar.NewId(), State: sidecar.StorageCopyCurrent, CurrentAtMs: 1000, CanTakeOver: true, MissingKnown: true, MissingMark: "a",
		}, sidecar.NewId(), sidecar.NewId()
		source := &testCopiesSource{other: &firstId}
		source.show(copy)
		page := newSidecarStorageCopiesViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		page.Start()
		settled := func() *SidecarStorageCopiesSnapshot {
			sidecarViewSettle()
			return page.GetSnapshot()
		}
		settled()
		page.AskTakeOver(copy.SidecarId.String())
		page.ConfirmTakeOver(settled().TakeOverQuestion.QuestionVersion)
		if now := settled(); now.OtherHolder == nil || now.OtherHolder.Key != firstId.String() {
			t.Fatalf("the copies ask %+v", now.OtherHolder)
		}
		names := func(otherId *sidecar.Id) *SidecarStorageOtherHolder {
			func() {
				source.stateLock.Lock()
				defer source.stateLock.Unlock()
				value := *source.value
				value.OtherHolderId, source.value, source.other = otherId, &value, otherId
			}()
			page.Refresh()
			return settled().OtherHolder
		}
		if other := names(&secondId); other == nil || other.Key != secondId.String() {
			t.Fatalf("the copies ask %+v", other)
		}
		page.ConfirmHolderLost(firstId.String())
		if now := settled(); now.OtherHolder == nil || now.OtherHolder.Key != secondId.String() {
			t.Errorf("the copies, after a yes to the question before: %+v", now.OtherHolder)
		}
		if other := names(nil); other != nil {
			t.Fatalf("the copies still ask %+v", other)
		}
		page.ConfirmHolderLost(secondId.String())
		settled()
		connect.AssertEqual(t, []int{len(source.marks), len(source.lost)}, []int{1, 0})
	})
}
