//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The notice of the cloud computer that receives the network's mail: every member has
// it, on the home until they said Got it on this device, and always on the indexer's
// screen; and the member who set nothing up decides about their own saved mail.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// What a test's mailbox says of it. Shared by the fakes of each screen.
type testIndexerNotice struct {
	notice *sidecarDeskIndexerNotice
	err    error
	asks   []bool
	kept   []string
}

func (self *testMailbox) readIndexerNotice(ctx context.Context, ask bool) (*sidecarDeskIndexerNotice, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.indexerNotice.asks = append(self.indexerNotice.asks, ask)
	return self.indexerNotice.notice, self.indexerNotice.err
}

func (self *testMailbox) keepIndexerNoticeTold(ctx context.Context, key string) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.indexerNotice.kept = append(self.indexerNotice.kept, key)
	return nil
}

// A notice as a member's device has it from the core.
func testNoticeOf(change func(notice *sidecar.EnclaveIndexerNotice)) *sidecarDeskIndexerNotice {
	enclaveId, _ := sidecar.ParseId(testIndexerEnclave)
	notice := &sidecar.EnclaveIndexerNotice{
		EnclaveId: enclaveId, Provider: sidecar.EnclaveProviderCathedral, SignerName: "ada@example.com", SignerDevice: "desk\ntop",
		Designated: time.UnixMilli(1000), ReadAt: time.UnixMilli(2000), SavedMail: sidecar.EnclaveSavedMailNotShared,
	}
	if change != nil {
		change(notice)
	}
	return sidecarDeskIndexerNoticeOf(notice)
}

func TestTheIndexersNoticeSaysWhoCanRead(t *testing.T) {
	notice := testNoticeOf(nil).snapshot()
	connect.AssertEqual(t, notice.Readers, SidecarMailReadersCathedral)
	connect.AssertEqual(t, notice.SetUpBy, "ada@example.com")
	connect.AssertEqual(t, notice.SetUpByDevice, sidecarMailLine("desk\ntop"))
	connect.AssertEqual(t, notice.SetUpAtMillis, int64(1000))
	connect.AssertEqual(t, notice.ReceivesFromMillis, int64(2000))
	connect.AssertEqual(t, notice.AnsweredAtMillis, int64(0))
	if sidecarDeskIndexerNoticeOf(nil).snapshot() != nil {
		t.Error("a notice of nothing")
	}

	// each new start is another notice, for Owners and Admins alone
	sidecarId := sidecar.NewId()
	restarted := func(notice *sidecar.EnclaveIndexerNotice) {
		notice.SidecarId, notice.Restarted, notice.StarterDevice = sidecarId, true, "shelf"
	}
	owner := testNoticeOf(func(notice *sidecar.EnclaveIndexerNotice) { restarted(notice); notice.Administrator = true }).snapshot()
	if !owner.Restarted || owner.StartedByDevice != "shelf" || owner.Key == notice.Key {
		t.Errorf("an owner's: %+v", owner)
	}
	if member := testNoticeOf(restarted).snapshot(); member.Restarted || member.StartedByDevice != "" {
		t.Errorf("a member's: %+v", member)
	}
}

func TestTheHomeTellsEveryMemberOfTheIndexerOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailHome(1)
		box.indexerNotice.notice = testNoticeOf(nil)
		home := newTestBurnerHome(t, ctx, box)
		notice := home.act(home.Start).IndexerNotice
		if notice == nil || notice.Readers != SidecarMailReadersCathedral {
			t.Fatalf("the notice: %+v", notice)
		}
		if snapshot := home.act(func() { home.DismissIndexerNotice("another") }); snapshot.IndexerNotice == nil || len(box.indexerNotice.kept) != 0 {
			t.Fatal("another notice's Got it")
		}
		if snapshot := home.act(func() { home.DismissIndexerNotice(notice.Key) }); snapshot.IndexerNotice != nil || !slices.Equal(box.indexerNotice.kept, []string{notice.Key}) {
			t.Fatalf("after Got it: %+v, kept %v", snapshot.IndexerNotice, box.indexerNotice.kept)
		}

		// a new start is news again, and what this device was told before isn't
		started := testNoticeOf(func(notice *sidecar.EnclaveIndexerNotice) {
			notice.Administrator, notice.Restarted, notice.SidecarId = true, true, sidecar.NewId()
		})
		box.do(func() { box.indexerNotice.notice = started })
		if again := home.act(home.Refresh).IndexerNotice; again == nil || !again.Restarted {
			t.Fatalf("after a new start: %+v", again)
		}
		told := *started
		told.told = true
		box.do(func() { box.indexerNotice.notice = &told })
		if home.act(home.Refresh).IndexerNotice != nil {
			t.Error("told twice")
		}
		// the home waits for no other computer
		if slices.Contains(box.indexerNotice.asks, true) {
			t.Error("the home asked the computer")
		}
		home.Close()
	})
}

// A member who set nothing up sees no machine, and the screen says all the same what
// receives their mail; whether it searches their saved mail is theirs.
func TestAMemberWithoutTheMachineDecidesAboutTheirSavedMail(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerNone)
		source.machines = nil
		source.indexerNotice.notice = testNoticeOf(nil)
		view := source.start(ctx)
		snapshot := view.GetSnapshot()
		if snapshot.Notice == nil || snapshot.Indexer != SidecarMailIndexerStanding || snapshot.Machines.Len() != 0 {
			t.Fatalf("the screen: %+v, notice %+v", snapshot, snapshot.Notice)
		}
		if snapshot.SavedMail != SidecarMailSavedNotShared || !snapshot.CanShareMail {
			t.Fatalf("the member's own switch: %q, %t", snapshot.SavedMail, snapshot.CanShareMail)
		}
		// the notice stood before the computer was asked
		if asks := source.indexerNotice.asks; len(asks) < 2 || asks[0] || !asks[1] {
			t.Errorf("asked %v", asks)
		}
		view.ReviewMailbox(true)
		sidecarViewWaitABit()
		review := view.GetSnapshot().Review
		if review == nil || review.Kind != SidecarMailIndexerMailbox || !review.CanConfirm {
			t.Fatalf("the review: %+v", review)
		}
		view.Confirm(review.Number)
		sidecarViewWaitABit()
		if made := source.made(); len(made) != 1 {
			t.Fatalf("written: %v", made)
		}

		// nor does a computer at a seller that the app can't name
		source.do(func() {
			source.indexerNotice.notice = testNoticeOf(func(notice *sidecar.EnclaveIndexerNotice) { notice.Provider = "another" })
		})
		view.Refresh()
		sidecarViewWaitABit()
		if view.GetSnapshot().CanShareMail {
			t.Error("saved mail for a seller that the app can't name")
		}
		// and what it has is taken back from there too
		source.do(func() {
			source.indexerNotice.notice = testNoticeOf(func(notice *sidecar.EnclaveIndexerNotice) {
				notice.Provider, notice.SavedMail = "another", sidecar.EnclaveSavedMailShared
			})
		})
		view.Refresh()
		sidecarViewWaitABit()
		if !view.GetSnapshot().CanShareMail {
			t.Error("saved mail can't be taken back from a seller that the app can't name")
		}
		view.CloseReview()
		view.ReviewMailbox(true)
		sidecarViewWaitABit()
		if review := view.GetSnapshot().Review; review != nil {
			t.Errorf("a review of more mail for it: %+v", review)
		}

		// what isn't known has no switch
		source.do(func() {
			source.indexerNotice.notice = testNoticeOf(func(notice *sidecar.EnclaveIndexerNotice) { notice.SavedMail = "" })
		})
		view.Refresh()
		sidecarViewWaitABit()
		if snapshot := view.GetSnapshot(); snapshot.SavedMail != "" || snapshot.CanShareMail {
			t.Errorf("not known: %q, %t", snapshot.SavedMail, snapshot.CanShareMail)
		}
		view.Close()
	})
}

// Whoever set the computer up gives it their saved mail only once the screen can say who
// reads it there, and the review says it by itself.
func TestNobodySharesSavedMailBeforeItIsKnownWhoReadsIt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		source.reviewed = func(review *sidecarDeskIndexerReview) { review.provider = source.machines[0].provider }
		source.do(func() {
			source.machines[0].provider = sidecar.EnclaveProviderCathedral
			source.indexerNotice.err = errors.New("no answer")
		})
		view := source.start(ctx)
		requireNone := func(when string) {
			t.Helper()
			view.ReviewMailbox(true)
			sidecarViewWaitABit()
			if snapshot := view.GetSnapshot(); !snapshot.CanChange || snapshot.CanShareMail || snapshot.Review != nil {
				t.Fatalf("%s: change %t, share %t, review %+v", when, snapshot.CanChange, snapshot.CanShareMail, snapshot.Review)
			}
		}
		requireNone("the notice's read failed")
		source.do(func() { source.indexerNotice.err = nil })
		view.Refresh()
		sidecarViewWaitABit()
		requireNone("there is no notice")
		// what was given before can be taken back all the same
		view.ReviewMailbox(false)
		sidecarViewWaitABit()
		if review := view.GetSnapshot().Review; review == nil || review.On || !review.CanConfirm {
			t.Fatalf("the end without a notice: %+v", review)
		}
		view.CloseReview()

		source.do(func() { source.indexerNotice.notice = testNoticeOf(nil) })
		view.Refresh()
		sidecarViewWaitABit()
		view.ReviewMailbox(true)
		sidecarViewWaitABit()
		if review := view.GetSnapshot().Review; review == nil || !review.CanConfirm || review.Readers != SidecarMailReadersCathedral {
			t.Fatalf("the review: %+v", review)
		}
		// what ends it has nothing to warn of
		view.ReviewMailbox(false)
		sidecarViewWaitABit()
		if review := view.GetSnapshot().Review; review == nil || !review.CanConfirm || review.Readers != "" {
			t.Fatalf("the end: %+v", review)
		}
		view.Close()

		// nobody sells a computer in a cloud of the network's own
		own := newTestMailIndexer(SidecarMailIndexerStanding)
		own.machines[0].provider = sidecar.EnclaveProviderGcp
		view = own.start(ctx)
		if !view.GetSnapshot().CanShareMail {
			t.Error("a computer in the network's own cloud can't be given the saved mail")
		}
		view.Close()
	})
}

// Why no cloud computer was started, as T67 says it, from this device's core and from
// the daemon's answer.
func TestWhyNoComputerWasStarted(t *testing.T) {
	for _, test := range []struct {
		err   error
		id    string
		limit int64
	}{
		{err: sidecar.ErrEnclaveCreditFirst, id: SidecarComputeErrorCreditFirst},
		{err: &sidecarControlError{Reason: sidecar.DaemonReasonCreditFirst}, id: SidecarComputeErrorCreditFirst},
		{err: &sidecar.ComputeServiceError{Code: "device_limit", DeviceLimit: 4, DevicesUsed: 4}, id: SidecarComputeErrorDeviceLimit, limit: 4},
		{err: &sidecarControlError{Reason: sidecar.DaemonReasonDeviceLimit, Limit: 4}, id: SidecarComputeErrorDeviceLimit, limit: 4},
	} {
		launch := &sidecarComputeLaunchState{}
		launch.fail(sidecarComputeRoomRefusal(test.err))
		if launch.errorId != test.id || launch.deviceLimit != test.limit {
			t.Errorf("%v: %q, %d", test.err, launch.errorId, launch.deviceLimit)
		}
		launch.clearReview()
		if launch.errorId != SidecarComputeErrorNone || launch.deviceLimit != 0 {
			t.Errorf("%v stays: %q, %d", test.err, launch.errorId, launch.deviceLimit)
		}
	}
	if err := sidecarComputeRoomRefusal(sidecar.ErrEnclaveLaunchChanged); err != nil {
		t.Errorf("another error: %v", err)
	}
	if err := sidecarComputeRoomRefusal(nil); err != nil {
		t.Errorf("none: %v", err)
	}
}
