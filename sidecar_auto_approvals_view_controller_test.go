//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Automatic approvals over a setting that stands in, ported from Android's
// AutomaticApprovalEditorTest.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testAutoApprovalsSource struct {
	stateLock    sync.Mutex
	mode         sidecarAutoApprovalSettings
	settingsErr  error
	disclosure   *SidecarDisclosureText
	saveErr      error
	savedAnyway  bool
	delay        time.Duration
	saves        []string
	rows         []*SidecarAutoApprovalRow
	historyErr   error
	readCount    int
	historyCount int
	checkNow     SidecarSafetyCheckState
	checkErr     error
	checkCount   int
	marks        []string
	markErr      error
}

func (self *testAutoApprovalsSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testAutoApprovalsSource) settings(ctx context.Context) (settings sidecarAutoApprovalSettings, err error) {
	self.set(func() {
		self.readCount += 1
		settings, err = self.mode, self.settingsErr
	})
	return
}

func (self *testAutoApprovalsSource) prepare(ctx context.Context, modeId string) (proposal *sidecarAutoApprovalProposal, err error) {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return nil, err
	}
	self.set(func() {
		proposal = &sidecarAutoApprovalProposal{priorId: self.mode.keptId, keptId: self.mode.keptId, targetId: modeId, proof: self.mode.keptId}
		if modeId == SidecarAutoApprovalAuto {
			proposal.priorId, proposal.disclosure = self.mode.modeId, self.disclosure
		}
		err = self.settingsErr
	})
	return
}

func (self *testAutoApprovalsSource) save(ctx context.Context, proposal *sidecarAutoApprovalProposal) (err error) {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return err
	}
	self.set(func() {
		self.saves = append(self.saves, proposal.targetId)
		if proposal.proof != self.mode.keptId {
			err = errors.New("the setting changed")
			return
		}
		err = self.saveErr
		if err == nil || self.savedAnyway {
			self.mode.modeId, self.mode.keptId = proposal.targetId, proposal.targetId
		}
	})
	return
}

func (self *testAutoApprovalsSource) history(ctx context.Context) (rows []*SidecarAutoApprovalRow, complete bool, err error) {
	self.set(func() {
		self.historyCount += 1
		rows, complete, err = self.rows, true, self.historyErr
	})
	return
}

func (self *testAutoApprovalsSource) check(ctx context.Context) (check sidecarSafetyCheck, err error) {
	self.set(func() {
		self.checkCount += 1
		check, err = sidecarSafetyCheck{state: self.checkNow}, self.checkErr
	})
	return
}

func (self *testAutoApprovalsSource) changeCheck(ctx context.Context, get bool) (sidecarSafetyCheck, error) {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return sidecarSafetyCheck{}, err
	}
	self.set(func() {
		self.checkNow.StateId = SidecarSafetyCheckNeeded
		if get {
			self.checkNow.StateId = SidecarSafetyCheckGetting
		}
	})
	return self.check(ctx)
}

func (self *testAutoApprovalsSource) mark(ctx context.Context, approvalId string) (err error) {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return err
	}
	self.set(func() {
		self.marks = append(self.marks, approvalId)
		if err = self.markErr; err != nil {
			return
		}
		rows := []*SidecarAutoApprovalRow{}
		for _, row := range self.rows {
			held := *row
			if held.Key == approvalId {
				held.CanMark, held.MarkedAtMillis = false, 77
			}
			rows = append(rows, &held)
		}
		self.rows = rows
	})
	return
}

func testAutoDisclosure(acknowledged bool) *SidecarDisclosureText {
	return &SidecarDisclosureText{
		Id: "approvals:auto", TextVersion: 3, TextRevision: 2, Locale: "en", Summary: "line", AsksText: "asks",
		Exposed: NewStringList(), Private: NewStringList(), Asks: true, Acknowledged: acknowledged, Covered: acknowledged,
	}
}

func testAutoApprovalsShown(t *testing.T, source *testAutoApprovalsSource, member sidecarViewMember, test func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot)) {
	t.Helper()
	source.delay = time.Second
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		vc := newSidecarAutoApprovalsViewController(ownerCtx, member, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		vc.Start()
		settled := func() *SidecarAutoApprovalsSnapshot {
			sidecarViewSettle()
			return vc.GetSnapshot()
		}
		settled()
		test(t, vc, settled)
		vc.Close()
	})
}

func testAutoSource(modeId string, acknowledged bool) *testAutoApprovalsSource {
	return &testAutoApprovalsSource{
		mode:       sidecarAutoApprovalSettings{modeId: modeId, keptId: modeId, autoOffered: true, acknowledged: acknowledged, todayCount: 4},
		disclosure: testAutoDisclosure(acknowledged),
	}
}

// Asking every time is saved at once, also where no policy can be read.
func TestSidecarAutoApprovalsViewAskSavesAtOnce(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAuto, true)
	source.mode.autoOffered = false
	source.disclosure = nil
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		connect.AssertEqual(t, vc.GetSnapshot().ModeId, SidecarAutoApprovalAuto)
		connect.AssertEqual(t, vc.GetSnapshot().TodayCount, int64(4))
		vc.SetMode(SidecarAutoApprovalAsk)
		vc.SetMode(SidecarAutoApprovalAsk)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().ChangingToId, SidecarAutoApprovalAsk)
		connect.AssertEqual(t, vc.GetSnapshot().CanChange, false)
		snapshot := settled()
		connect.AssertEqual(t, source.saves, []string{SidecarAutoApprovalAsk})
		connect.AssertEqual(t, snapshot.ModeId, SidecarAutoApprovalAsk)
		connect.AssertEqual(t, snapshot.Saving, false)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarAutoApprovalsNoticeNone)

		// there is nothing to change to
		vc.SetMode(SidecarAutoApprovalAuto)
		settled()
		connect.AssertEqual(t, len(source.saves), 1)
		connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)
	})
}

// A new person is asked while Automatic is kept without its disclosure. Ask, as
// they choose it then, is saved, once: what they acknowledge later turns nothing
// on.
func TestSidecarAutoApprovalsViewKeepsAskThatWasShown(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, false)
	source.mode.keptId = SidecarAutoApprovalAuto
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		connect.AssertEqual(t, vc.GetSnapshot().ModeId, SidecarAutoApprovalAsk)
		vc.SetMode(SidecarAutoApprovalAsk)
		snapshot := settled()
		connect.AssertEqual(t, source.saves, []string{SidecarAutoApprovalAsk})
		connect.AssertEqual(t, source.mode.keptId, SidecarAutoApprovalAsk)
		connect.AssertEqual(t, snapshot.ModeId, SidecarAutoApprovalAsk)
		connect.AssertEqual(t, snapshot.CanChange, true)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarAutoApprovalsNoticeNone)

		// it is what is kept now, so there is nothing to change
		vc.SetMode(SidecarAutoApprovalAsk)
		settled()
		connect.AssertEqual(t, len(source.saves), 1)
	})

	// Automatic is still reviewed from there, and what is kept elsewhere meanwhile is read again
	source = testAutoSource(SidecarAutoApprovalAsk, false)
	source.mode.keptId = SidecarAutoApprovalAuto
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		vc.SetMode(SidecarAutoApprovalAuto)
		connect.AssertEqual(t, settled().Review.CanSave, false)
		vc.CancelReview()
		source.set(func() { source.mode.keptId = SidecarAutoApprovalAsk })
		vc.SetMode(SidecarAutoApprovalAsk)
		connect.AssertEqual(t, settled().NoticeId, SidecarAutoApprovalsNoticeChanged)
		connect.AssertEqual(t, len(source.saves), 0)
	})
}

// Automatic waits for the person under its disclosure, and is not saved while
// that is not acknowledged.
func TestSidecarAutoApprovalsViewAutoIsReviewed(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, false)
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		vc.SetMode(SidecarAutoApprovalAuto)
		review := settled().Review
		connect.AssertEqual(t, review.Disclosure.AsksText, "asks")
		connect.AssertEqual(t, review.CanSave, false)
		vc.Save(review.Version)
		settled()
		connect.AssertEqual(t, len(source.saves), 0)

		// acknowledged in Disclosures: the review is made again
		source.set(func() { source.disclosure = testAutoDisclosure(true) })
		vc.CancelReview()
		vc.SetMode(SidecarAutoApprovalAuto)
		next := settled().Review
		connect.AssertEqual(t, next.CanSave, true)
		vc.Save(review.Version)
		settled()
		connect.AssertEqual(t, len(source.saves), 0)
		vc.Save(next.Version)
		vc.Save(next.Version)
		connect.AssertEqual(t, settled().ModeId, SidecarAutoApprovalAuto)
		connect.AssertEqual(t, source.saves, []string{SidecarAutoApprovalAuto})
	})
}

// A review that was left, or whose page went, saves nothing.
func TestSidecarAutoApprovalsViewALeftReviewSavesNothing(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, true)
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		vc.SetMode(SidecarAutoApprovalAuto)
		vc.CancelReview()
		connect.AssertEqual(t, settled().Review == nil, true)
		connect.AssertEqual(t, vc.GetSnapshot().ChangingToId, "")

		vc.SetMode(SidecarAutoApprovalAuto)
		version := settled().Review.Version
		vc.Stop()
		vc.Start()
		vc.Save(version)
		connect.AssertEqual(t, settled().Review == nil, true)
		connect.AssertEqual(t, vc.GetSnapshot().CanChange, true)
		connect.AssertEqual(t, len(source.saves), 0)
	})
}

// The setting changed elsewhere since it was shown.
func TestSidecarAutoApprovalsViewAChangedSettingIsReadAgain(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, true)
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		source.set(func() { source.mode.modeId, source.mode.keptId = SidecarAutoApprovalAuto, SidecarAutoApprovalAuto })
		vc.SetMode(SidecarAutoApprovalAuto)
		snapshot := settled()
		connect.AssertEqual(t, snapshot.Review == nil, true)
		connect.AssertEqual(t, snapshot.ModeId, SidecarAutoApprovalAuto)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarAutoApprovalsNoticeChanged)
		vc.DismissNotice()
		connect.AssertEqual(t, settled().NoticeId, SidecarAutoApprovalsNoticeNone)
	})
}

// A save with no answer is not made again, and until a read answers the page
// says nothing of the mode.
func TestSidecarAutoApprovalsViewAnUncertainSave(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, true)
	source.saveErr = errors.New("the answer was lost")
	source.savedAnyway = true
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		vc.SetMode(SidecarAutoApprovalAuto)
		vc.Save(settled().Review.Version)
		synctest.Wait()
		source.set(func() { source.settingsErr = errors.New("no answer") })
		snapshot := settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarAutoApprovalsNoticeCheck)
		connect.AssertEqual(t, snapshot.ModeId, "")
		connect.AssertEqual(t, snapshot.TodayCount, int64(-1))
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadFailed)
		connect.AssertEqual(t, snapshot.CanChange, false)
		vc.SetMode(SidecarAutoApprovalAsk)
		settled()
		connect.AssertEqual(t, source.saves, []string{SidecarAutoApprovalAuto})

		source.set(func() { source.settingsErr = nil })
		vc.Refresh()
		snapshot = settled()
		connect.AssertEqual(t, snapshot.ModeId, SidecarAutoApprovalAuto)
		connect.AssertEqual(t, snapshot.CanChange, true)
	})
}

// The notice that a source gives as its error is the one shown. Any other error of a save stays uncertain, the apps' own
// unlock's too.
func TestSidecarAutoApprovalsViewSaysWhatItsSourceSays(t *testing.T) {
	for _, test := range []struct {
		err      error
		noticeId string
	}{
		{err: sidecarAutoApprovalsNotice("not_confirmed"), noticeId: "not_confirmed"},
		{err: fmt.Errorf("a save: %w", sidecarAutoApprovalsNotice("not_confirmed")), noticeId: "not_confirmed"},
		{err: sidecar.ErrSidecarActPresence, noticeId: SidecarAutoApprovalsNoticeCheck},
	} {
		source := testAutoSource(SidecarAutoApprovalAsk, true)
		source.saveErr = test.err
		testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
			vc.SetMode(SidecarAutoApprovalAuto)
			vc.Save(settled().Review.Version)
			snapshot := settled()
			connect.AssertEqual(t, snapshot.NoticeId, test.noticeId)
			connect.AssertEqual(t, snapshot.ModeId, SidecarAutoApprovalAsk)
			connect.AssertEqual(t, snapshot.Review == nil, true)
		})
	}
}

func TestSidecarAutoApprovalsViewDropsEverythingOnceThePersonLeft(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, true)
	member := &testShownMember{}
	testAutoApprovalsShown(t, source, member, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		vc.SetMode(SidecarAutoApprovalAuto)
		version := settled().Review.Version
		member.left.Store(true)
		vc.Save(version)
		snapshot := settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.ModeId, "")
		connect.AssertEqual(t, snapshot.Review == nil, true)
		connect.AssertEqual(t, len(source.saves), 0)
	})
}

// A history of 5,000 is shown a window at a time, and one that cannot be read
// takes nothing from the mode.
func TestSidecarAutoApprovalsViewHistory(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, true)
	for i := range 5000 {
		source.rows = append(source.rows, &SidecarAutoApprovalRow{Key: fmt.Sprintf("%05d", i), AtMillis: int64(i)})
	}
	pageRowCount := defaultSidecarListSettings().PageRowCount
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Len(), pageRowCount)
		connect.AssertEqual(t, snapshot.Rows.Get(0).AtMillis, int64(4999))
		connect.AssertEqual(t, snapshot.HistoryComplete, true)
		vc.LoadOlder()
		connect.AssertEqual(t, settled().Rows.Len(), 2*pageRowCount)
		connect.AssertEqual(t, source.historyCount, 2)

		source.set(func() { source.historyErr = errors.New("no answer") })
		vc.Refresh()
		snapshot = settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.HistoryRead.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, snapshot.CanChange, true)
	})
}

// The check is shown before a mode is chosen. Its download is looked at until it ends, and can be stopped; a read that
// fails takes nothing away.
func TestSidecarAutoApprovalsViewCheckComesAndStops(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAsk, false)
	source.checkNow = SidecarSafetyCheckState{StateId: SidecarSafetyCheckNeeded, ByteCount: 100}
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		check := vc.GetSnapshot().Check
		connect.AssertEqual(t, check.StateId, SidecarSafetyCheckNeeded)
		connect.AssertEqual(t, check.CanGet && !check.CanCancel && !check.AsksHere, true)
		// nothing runs that could be stopped
		vc.CancelGetCheck()
		settled()
		connect.AssertEqual(t, vc.GetSnapshot().Check.StateId, SidecarSafetyCheckNeeded)

		vc.GetCheck()
		time.Sleep(source.delay + 100*time.Millisecond)
		synctest.Wait()
		check = vc.GetSnapshot().Check
		connect.AssertEqual(t, check.StateId, SidecarSafetyCheckGetting)
		connect.AssertEqual(t, !check.CanGet && check.CanCancel, true)
		source.set(func() { source.checkNow.DoneByteCount = 40 })
		time.Sleep(sidecarSafetyCheckPollInterval)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Check.DoneByteCount, int64(40))
		// the api can't be read for a moment: what is known stays, and it is looked at again
		source.set(func() { source.checkErr = errors.New("away") })
		time.Sleep(sidecarSafetyCheckPollInterval)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Check.DoneByteCount, int64(40))

		source.set(func() { source.checkErr = nil })
		vc.CancelGetCheck()
		time.Sleep(source.delay + 100*time.Millisecond)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Check.StateId, SidecarSafetyCheckNeeded)
		count := 0
		source.set(func() { count = source.checkCount })
		time.Sleep(10 * sidecarSafetyCheckPollInterval)
		synctest.Wait()
		source.set(func() { connect.AssertEqual(t, source.checkCount, count) })

		// a device that can't run it says that its agents always ask, and offers no download
		source.set(func() {
			source.checkNow = SidecarSafetyCheckState{StateId: SidecarSafetyCheckNone, ReasonId: SidecarSafetyCheckReasonMemory}
		})
		vc.Refresh()
		check = settled().Check
		connect.AssertEqual(t, check.AsksHere && !check.CanGet && !check.CanCancel, true)
		connect.AssertEqual(t, check.ReasonId, SidecarSafetyCheckReasonMemory)
	})
}

// "This should have been asked" goes out once for an approved row, and the row says it from then on. One that was not
// saved says so, and can be said again.
func TestSidecarAutoApprovalsViewMark(t *testing.T) {
	source := testAutoSource(SidecarAutoApprovalAuto, true)
	source.rows = []*SidecarAutoApprovalRow{
		{Key: "a", AtMillis: 1, OutcomeId: SidecarAutoApprovalApproved, CanMark: true},
		{Key: "b", AtMillis: 2, OutcomeId: SidecarAutoApprovalAsked},
	}
	source.markErr = errors.New("not saved")
	testAutoApprovalsShown(t, source, nil, func(t *testing.T, vc *SidecarAutoApprovalsViewController, settled func() *SidecarAutoApprovalsSnapshot) {
		vc.MarkShouldHaveAsked("b")
		vc.MarkShouldHaveAsked("nobody")
		vc.MarkShouldHaveAsked("a")
		vc.MarkShouldHaveAsked("a")
		snapshot := settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarAutoApprovalsNoticeMarkFailed)
		source.set(func() {
			connect.AssertEqual(t, source.marks, []string{"a"})
			source.markErr = nil
		})
		vc.MarkShouldHaveAsked("a")
		snapshot = settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarAutoApprovalsNoticeMarked)
		for i := range snapshot.Rows.Len() {
			if row := snapshot.Rows.Get(i); row.Key == "a" {
				connect.AssertEqual(t, !row.CanMark && row.MarkedAtMillis == 77, true)
			}
		}
		vc.MarkShouldHaveAsked("a")
		settled()
		source.set(func() { connect.AssertEqual(t, source.marks, []string{"a", "a"}) })
	})
}
