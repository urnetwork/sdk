//go:build !ios_extension && !js

package sdk

// The compute balance's page over a source that is not real. Ported from
// Android's ComputeScreenModelTest, ComputeBalanceStateTest and
// ComputeBalanceWiringTest, which this replaces.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testComputeViewSource struct {
	stateLock sync.Mutex
	left      bool
	counts    map[string]int
	delay     time.Duration

	accountRead *sidecarComputeAccount
	accountErr  error
	catalog     *sidecarComputeCatalog
	spendRead   *sidecarComputeSpend
	spendErr    error
	termsRead   *sidecarComputeTerms
	acceptErr   error
	redemption  *sidecarComputeRedemption
	redeemErr   error
	codes       []string
	needNanoUsd int64
	reserveErr  error
	// how many charges there are, a hundred a page
	chargeCount int
	// how many credits there are, twenty a page
	creditCount int
	creditErr   error
	// changes a credit's row as it is read, nil for none
	creditOf func(row *SidecarComputeCreditRow)
	// what a refund answers, and what was asked
	refundedNanoUsd int64
	refundErr       error
	// not nil: the answer waits for its close
	refundHeld chan struct{}
	refunds    []string

	changed func()
}

func newTestComputeViewSource() *testComputeViewSource {
	return &testComputeViewSource{
		counts:      map[string]int{},
		accountRead: &sidecarComputeAccount{version: 1, state: "active", balanceNanoUsd: 5_000_000_000, mayBuy: true, salesOpen: true, indexerDaysLeft: -1},
		catalog:     testComputeCatalog(),
		spendRead:   testComputeSpend(),
		termsRead:   &sidecarComputeTerms{version: 3, text: "Searches go to the search provider.", mayAccept: true},
	}
}

// Counts a call and answers after the delay.
func (self *testComputeViewSource) called(ctx context.Context, name string) error {
	self.stateLock.Lock()
	self.counts[name] += 1
	delay := self.delay
	self.stateLock.Unlock()
	return sidecarViewWait(ctx, delay)
}

func (self *testComputeViewSource) counted(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

func (self *testComputeViewSource) set(change func(source *testComputeViewSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testComputeViewSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testComputeViewSource) account(ctx context.Context) (*sidecarComputeAccount, error) {
	if err := self.called(ctx, "account"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.accountErr != nil {
		return nil, self.accountErr
	}
	account := *self.accountRead
	return &account, nil
}

func (self *testComputeViewSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	if err := self.called(ctx, "tiers"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.catalog == nil {
		return nil, errors.New("no plans")
	}
	return self.catalog, nil
}

func (self *testComputeViewSource) spend(ctx context.Context, by string) (*sidecarComputeSpend, error) {
	if err := self.called(ctx, "spend:"+by); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.spendRead, self.spendErr
}

// The i-th charge, 0 the oldest.
func testComputeCharge(i int) *SidecarComputeChargeRow {
	start := time.UnixMilli(1_790_000_000_000 + int64(i)*60_000).UTC()
	return &SidecarComputeChargeRow{
		Key: fmt.Sprintf("charge-%06d", i), Day: start.Format(time.DateOnly), StartMillis: start.UnixMilli(),
		Service: SidecarComputeServiceInference, AmountNanoUsd: int64(i) + 1,
	}
}

// The i-th month's one credit, 0 the oldest.
func testComputeCredit(i int) *SidecarComputeCreditRow {
	added := time.Date(2024, time.January, 3, 9, 0, 0, 0, time.UTC).AddDate(0, i, 0)
	return &SidecarComputeCreditRow{
		Key: fmt.Sprintf("credit-%06d", i), Day: added.Format(time.DateOnly), AddedMillis: added.UnixMilli(),
		Kind: SidecarComputeCreditPlan, State: SidecarComputeCreditOpen, AmountNanoUsd: 15_000_000_000, LeftNanoUsd: int64(i) + 1,
	}
}

func (self *testComputeViewSource) credits(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeCreditRow], error) {
	if err := self.called(ctx, "credits"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.creditErr != nil {
		return nil, self.creditErr
	}
	// a cursor is the place of its page's last row
	end := self.creditCount
	if cursor != "" {
		end, _ = strconv.Atoi(cursor)
	}
	answer := &sidecarComputeAnswer[SidecarComputeCreditRow]{}
	start := max(0, end-20)
	for i := end - 1; start <= i; i -= 1 {
		row := testComputeCredit(i)
		if self.creditOf != nil {
			self.creditOf(row)
		}
		answer.rows = append(answer.rows, row)
	}
	if 0 < start {
		answer.nextCursor = strconv.Itoa(start)
	}
	return answer, nil
}

func (self *testComputeViewSource) refund(ctx context.Context, key string, amountNanoUsd int64) (int64, error) {
	self.called(ctx, "refund")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refunds = append(self.refunds, fmt.Sprintf("%s:%d", key, amountNanoUsd))
	if held := self.refundHeld; held != nil {
		self.stateLock.Unlock()
		<-held
		self.stateLock.Lock()
	}
	return self.refundedNanoUsd, self.refundErr
}

func (self *testComputeViewSource) charges(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeChargeRow], error) {
	if err := self.called(ctx, "charges"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// a cursor is the place of its page's last row
	end := self.chargeCount
	if cursor != "" {
		end, _ = strconv.Atoi(cursor)
	}
	answer := &sidecarComputeAnswer[SidecarComputeChargeRow]{}
	start := max(0, end-100)
	for i := end - 1; start <= i; i -= 1 {
		answer.rows = append(answer.rows, testComputeCharge(i))
	}
	if 0 < start {
		answer.nextCursor = strconv.Itoa(start)
	}
	return answer, nil
}

func (self *testComputeViewSource) terms(ctx context.Context) (*sidecarComputeTerms, error) {
	if err := self.called(ctx, "terms"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.termsRead, nil
}

func (self *testComputeViewSource) acceptTerms(ctx context.Context, version int64) error {
	self.called(ctx, fmt.Sprintf("accept:%d", version))
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.acceptErr
}

func (self *testComputeViewSource) redeem(ctx context.Context, code string) (*sidecarComputeRedemption, error) {
	self.called(ctx, "redeem")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.codes = append(self.codes, code)
	return self.redemption, self.redeemErr
}

func (self *testComputeViewSource) reserve(ctx context.Context, enclaveId string, on bool) (int64, error) {
	self.called(ctx, fmt.Sprintf("reserve:%s:%v", enclaveId, on))
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.needNanoUsd, self.reserveErr
}

func (self *testComputeViewSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed = changed
	return newSub(func() {})
}

type testComputeViewApp struct {
	*sidecarTestApp[SidecarComputeViewSnapshot]
}

func (self *testComputeViewApp) ComputeViewChanged() {
	self.changed()
}

func openTestComputeView(ctx context.Context, t *testing.T, source *testComputeViewSource) (*SidecarComputeViewController, *testComputeViewApp) {
	t.Helper()
	vc := newSidecarComputeViewController(ctx, source, defaultSidecarComputeViewSettings())
	app := &testComputeViewApp{sidecarTestApp: &sidecarTestApp[SidecarComputeViewSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarComputeViewSnapshot) int64 { return snapshot.Version },
	}}
	sub := vc.AddListener(app)
	t.Cleanup(func() {
		sub.Close()
		vc.Close()
		app.checkGiven()
	})
	vc.SetBuild(ClientDistributionAndroidDirect, false)
	vc.Start()
	synctest.Wait()
	return vc, app
}

// Everything is read once as the page opens, all at the same time, and the
// activity only once it is on the screen.
func TestSidecarComputeViewOpensWithOneReadOfEach(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.delay = 100 * time.Millisecond
		source.chargeCount = 250
		vc, _ := openTestComputeView(ownerCtx, t, source)
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadLoading)
		time.Sleep(source.delay)
		synctest.Wait()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.PlanRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.SpendRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.TermsRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.SpendNanoUsd, int64(3_030_000_000))
		connect.AssertEqual(t, snapshot.Models.Len(), 2)
		connect.AssertEqual(t, snapshot.PayAct, SidecarComputePayCredits)
		sidecarViewSettle()
		for _, name := range []string{"account", "tiers", "spend:model", "spend:agent", "terms"} {
			connect.AssertEqual(t, source.counted(name), 1)
		}
		connect.AssertEqual(t, source.counted("charges"), 0)
		vc.SetActivityShown(true)
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("charges"), 1)
		connect.AssertEqual(t, vc.GetSnapshot().Charges.Len(), 100)
	})
}

// Promotional credit is a part of the balance, so it is never shown as more than
// there is of it.
func TestSidecarComputeViewPromoIsPartOfTheBalance(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			balance int64
			promo   int64
			shown   int64
		}{
			{balance: 12_400_000_000, promo: 2_000_000_000, shown: 2_000_000_000},
			{balance: 900_000_000, promo: 2_000_000_000, shown: 900_000_000},
			{balance: -40_000_000, promo: 2_000_000_000},
			{balance: 900_000_000},
		} {
			source := newTestComputeViewSource()
			source.accountRead = &sidecarComputeAccount{version: 1, state: "active", balanceNanoUsd: test.balance, promoNanoUsd: test.promo, indexerDaysLeft: -1}
			vc, _ := openTestComputeView(ownerCtx, t, source)
			sidecarViewSettle()
			snapshot := vc.GetSnapshot()
			connect.AssertEqual(t, []int64{snapshot.BalanceNanoUsd, snapshot.PromoNanoUsd}, []int64{test.balance, test.shown})
		}
	})
}

// One failed read hides no other part, and never what pays.
func TestSidecarComputeViewFailedBalanceHidesNothingElse(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.accountErr = &sidecarReadError{offline: true}
		vc, _ := openTestComputeView(ownerCtx, t, source)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadFailed)
		connect.AssertEqual(t, snapshot.Read.CanRetry, true)
		connect.AssertEqual(t, snapshot.PlanRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.SpendRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.PayAct, SidecarComputePayCredits)

		source.set(func(source *testComputeViewSource) { source.accountErr, source.catalog = nil, nil })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		// the plans of before are still held, with the failure said
		connect.AssertEqual(t, snapshot.PlanRead.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, snapshot.PayAct, SidecarComputePayCredits)
	})
}

// That uploads are paused is only said where it was read, of files that are kept
// and not paid for: never of a balance that could not be read, or of a network
// that keeps nothing.
func TestSidecarComputeViewSaysPausedOnlyWhereItWasRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			err     error
			storage *sidecarComputeStorageReserve
			paused  bool
		}{
			{err: &sidecarReadError{offline: true}},
			{err: errors.New("503")},
			{},
			{storage: &sidecarComputeStorageReserve{}},
			{storage: &sidecarComputeStorageReserve{byteCount: 1, funded: true}},
			{storage: &sidecarComputeStorageReserve{byteCount: 1}, paused: true},
		} {
			source := newTestComputeViewSource()
			source.accountErr = test.err
			source.accountRead.storage = test.storage
			vc, _ := openTestComputeView(ownerCtx, t, source)
			connect.AssertEqual(t, vc.GetSnapshot().StoragePaused, test.paused)
			vc.Close()
		}
	})
}

func TestSidecarComputeViewAlwaysHasAWayToPay(t *testing.T) {
	for _, test := range []struct {
		catalog      *sidecarComputeCatalog
		distribution string
		act          string
	}{
		{distribution: ClientDistributionPlay, act: SidecarComputePayPlans},
		{catalog: testComputeCatalog(), distribution: ClientDistributionPlay, act: SidecarComputePayPlans},
		{catalog: testComputeCatalog().testPaid("mini", "google_play"), distribution: ClientDistributionPlay, act: SidecarComputePayChange},
		{catalog: testComputeCatalog(), distribution: ClientDistributionAndroidDirect, act: SidecarComputePayCredits},
		{
			catalog:      testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false }),
			distribution: ClientDistributionAndroidDirect, act: SidecarComputePayRequest,
		},
	} {
		state := &sidecarComputeViewState{catalog: test.catalog, build: sidecarComputeBuildOf(test.distribution, false)}
		connect.AssertEqual(t, state.payAct(), test.act)
	}
}

// The balance's version says whether anything was spent: while it stands, the
// spend and the activity are not read again.
func TestSidecarComputeViewReadsTheSpendOnlyWhenTheBalanceMoved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		vc, _ := openTestComputeView(ownerCtx, t, source)
		// the first was read beside the balance, for a version not known, so the
		// next one reads again
		for range 5 {
			source.changed()
			sidecarViewSettle()
		}
		connect.AssertEqual(t, source.counted("account"), 6)
		connect.AssertEqual(t, source.counted("spend:model"), 2)
		source.set(func(source *testComputeViewSource) { source.accountRead.version = 2 })
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("spend:model"), 3)
		connect.AssertEqual(t, source.counted("terms"), 1)
		// the spend's days move with the UTC day, with nothing charged
		time.Sleep(24 * time.Hour)
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("spend:model"), 4)
		vc.Stop()
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("spend:model"), 4)
	})
}

// The days left are counted from an answer of now, read again as they change,
// and gone with a failed read, a hidden page and the deadline.
func TestSidecarComputeViewStorageDeadline(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.accountRead.state = "suspended"
		source.accountRead.storageDeleteMillis = time.Now().Add(50 * time.Hour).UnixMilli()
		vc, _ := openTestComputeView(ownerCtx, t, source)
		connect.AssertEqual(t, vc.GetSnapshot().StorageDaysLeft, int64(3))
		reads := source.counted("account")
		time.Sleep(2*time.Hour + time.Millisecond)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().StorageDaysLeft, int64(2))
		connect.AssertEqual(t, source.counted("account"), reads+1)

		source.set(func(source *testComputeViewSource) { source.accountErr = &sidecarReadError{offline: true} })
		source.changed()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.StorageDaysLeft, int64(0))
		connect.AssertEqual(t, snapshot.StorageDeleteMillis, int64(0))
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleOffline)
		connect.AssertEqual(t, snapshot.State, "suspended")

		source.set(func(source *testComputeViewSource) { source.accountErr = nil })
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().StorageDaysLeft, int64(2))
		vc.Stop()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().StorageDaysLeft, int64(0))
		vc.Start()
		time.Sleep(72 * time.Hour)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().StorageDaysLeft, int64(0))
	})
}

// A code is sent once, trimmed, and a lost answer is not said to be a refusal.
// The code is nowhere in the snapshot.
func TestSidecarComputeViewRedeem(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.redemption = &sidecarComputeRedemption{creditNanoUsd: 5_000_000_000, expireMillis: 9}
		source.delay = time.Second
		vc, app := openTestComputeView(ownerCtx, t, source)
		sidecarViewSettle()
		reads := source.counted("account")
		vc.Redeem("  WELCOME5 ")
		vc.Redeem("WELCOME5")
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().RedeemState, SidecarComputeActionSending)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.RedeemState, SidecarComputeActionDone)
		connect.AssertEqual(t, snapshot.RedeemedNanoUsd, int64(5_000_000_000))
		connect.AssertEqual(t, source.codes, []string{"WELCOME5"})
		connect.AssertEqual(t, source.counted("account"), reads+1)

		for _, test := range []struct {
			code    string
			err     error
			errorId string
			sent    int
		}{
			{code: " ", errorId: SidecarComputeRedeemEmpty},
			{code: string(make([]byte, 65)) + "x", errorId: SidecarComputeRedeemUnknown},
			{code: "USED", err: &sidecarComputeActError{id: SidecarComputeRedeemUsed, refused: true}, errorId: SidecarComputeRedeemUsed, sent: 1},
			{code: "LOST", err: errors.New("connection reset"), errorId: SidecarComputeErrorUnanswered, sent: 1},
		} {
			source.set(func(source *testComputeViewSource) { source.redeemErr, source.codes = test.err, nil })
			vc.Redeem(test.code)
			sidecarViewSettle()
			snapshot := vc.GetSnapshot()
			connect.AssertEqual(t, snapshot.RedeemState, SidecarComputeActionFailed)
			connect.AssertEqual(t, snapshot.RedeemErrorId, test.errorId)
			connect.AssertEqual(t, snapshot.RedeemedNanoUsd, int64(0))
			connect.AssertEqual(t, len(source.codes), test.sent)
		}
		vc.ClearNotices()
		sidecarViewSettle()
		last, _ := app.lastSnapshot()
		connect.AssertEqual(t, last.RedeemState, SidecarComputeActionNone)
	})
}

// The terms are accepted at the version that was shown, by one who may, and
// another version shows the text of now.
func TestSidecarComputeViewAcceptsTheTermsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		vc, _ := openTestComputeView(ownerCtx, t, source)
		connect.AssertEqual(t, vc.GetSnapshot().TermsVersion, "3")
		vc.AcceptTerms("2")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().AcceptErrorId, SidecarComputeErrorTermsChanged)
		connect.AssertEqual(t, source.counted("accept:2"), 0)
		vc.AcceptTerms("3")
		vc.AcceptTerms("3")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().AcceptState, SidecarComputeActionDone)
		connect.AssertEqual(t, source.counted("accept:3"), 1)
		connect.AssertEqual(t, source.counted("terms"), 2)

		source.set(func(source *testComputeViewSource) {
			source.termsRead = &sidecarComputeTerms{version: 4, text: "Other text."}
		})
		vc.Refresh()
		sidecarViewSettle()
		vc.AcceptTerms("4")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("accept:4"), 0)
	})
}

// A reserve's switch moves at once, and back with the reason when the month
// can't be paid for. A row that moved since it was shown is not switched.
func TestSidecarComputeViewReserveSwitch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.accountRead.reserves = []sidecarComputeAccountReserve{
			{enclaveId: "a", name: "mail-indexer", endMillis: 9, amountNanoUsd: 4_320_000_000, leftNanoUsd: 4_000_000_000, open: true},
			{enclaveId: "b", endMillis: 5, amountNanoUsd: 4_320_000_000},
		}
		source.needNanoUsd = 1_000_000_000
		source.delay = time.Second
		vc, _ := openTestComputeView(ownerCtx, t, source)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Reserves.Len(), 1)
		row := snapshot.Reserves.Get(0)
		vc.SetReserve("a", row.Revision, true)
		vc.SetReserve("a", row.Revision, true)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Reserves.Get(0).Renew, true)
		sidecarViewSettle()
		now := vc.GetSnapshot().Reserves.Get(0)
		connect.AssertEqual(t, now.Renew, false)
		connect.AssertEqual(t, now.ErrorId, SidecarComputeErrorUnfunded)
		connect.AssertEqual(t, now.NeedNanoUsd, int64(1_000_000_000))
		connect.AssertEqual(t, source.counted("reserve:a:true"), 1)

		source.set(func(source *testComputeViewSource) {
			account := *source.accountRead
			account.reserves = []sidecarComputeAccountReserve{{enclaveId: "a", endMillis: 9, amountNanoUsd: 5_760_000_000, open: true}}
			source.accountRead = &account
		})
		source.changed()
		sidecarViewSettle()
		vc.SetReserve("a", row.Revision, true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Reserves.Get(0).ErrorId, SidecarComputeErrorOfferChanged)
		connect.AssertEqual(t, source.counted("reserve:a:true"), 1)
	})
}

// Another member signed in: every amount is gone, and no act reaches the source.
func TestSidecarComputeViewLeavesWithTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		vc, _ := openTestComputeView(ownerCtx, t, source)
		source.set(func(source *testComputeViewSource) { source.left = true })
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.BalanceNanoUsd, int64(0))
		connect.AssertEqual(t, snapshot.Services.Len(), 0)
		vc.Redeem("WELCOME5")
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.codes), 0)
	})
}

// The window is the person's choice, needs no read, and outlives a hidden page.
func TestSidecarComputeViewWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		vc, _ := openTestComputeView(ownerCtx, t, source)
		vc.SetWindow(SidecarComputeWindowAll)
		vc.SetWindow("tomorrow")
		vc.Stop()
		vc.Start()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Window, SidecarComputeWindowAll)
		connect.AssertEqual(t, snapshot.SpendNanoUsd, int64(9_060_000_000))
		connect.AssertEqual(t, snapshot.Days.Len(), 3)
		connect.AssertEqual(t, source.counted("spend:model"), 2)
	})
}

// The model rows of the balance read as the model screens do, and one model at
// two sellers stays two rows that can be told apart.
func TestSidecarComputeModelRowNames(t *testing.T) {
	list := NewSidecarComputeSpendRowList()
	for _, name := range []string{"chutes-qwen3.8-27b-tee", "engy-glm-5.2", "saygm-glm-5.2", "local", ""} {
		list.Add(&SidecarComputeSpendRow{Key: name, Name: name})
	}
	list.nameModels()
	names := []string{}
	for _, row := range list.getAll() {
		names = append(names, row.Name)
	}
	connect.AssertEqual(t, names, []string{"Qwen3.8 27B", "engy-glm-5.2", "saygm-glm-5.2", "local", ""})
}
