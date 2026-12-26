//go:build !ios_extension && !js

package sdk

// Giving what is left of a credit back to its card: which rows offer it and who else is asked, the question with the
// amount of now, and what each answer leaves the person with.

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// The card where the service says an amount, the store that sold it while it would take a request, and nobody else.
func TestSidecarComputeCreditSaysWhoGivesItBack(t *testing.T) {
	now := time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)
	amount, until := int64(25_000_000_000), now.Add(time.Hour).UnixMilli()
	recent, old := now.AddDate(0, 0, -5).UnixMilli(), now.AddDate(0, 0, -91).UnixMilli()
	for name, test := range map[string]struct {
		lot            sidecarComputeLotAnswer
		by             string
		back, untilWas int64
	}{
		"by card":                  {lot: sidecarComputeLotAnswer{Kind: 1, Market: 1, RemainingNanoUsd: 9, RefundableNanoUsd: 7, RefundUntilMs: until}, by: SidecarComputeRefundByCard, back: 7, untilWas: until},
		"by card, not said":        {lot: sidecarComputeLotAnswer{Kind: 1, Market: 1, RemainingNanoUsd: 9}},
		"by card, its last moment": {lot: sidecarComputeLotAnswer{Kind: 1, Market: 1, RemainingNanoUsd: 9, RefundableNanoUsd: 7, RefundUntilMs: now.UnixMilli()}},
		"in the App Store":         {lot: sidecarComputeLotAnswer{Kind: 2, Market: 2, RemainingNanoUsd: 9}, by: SidecarComputeRefundByAppStore},
		"in Google Play":           {lot: sidecarComputeLotAnswer{Kind: 1, Market: 3, RemainingNanoUsd: 9}, by: SidecarComputeRefundByGooglePlay},
		"in a store, long ago":     {lot: sidecarComputeLotAnswer{Kind: 1, Market: 2, RemainingNanoUsd: 9, CreateTimeMs: old}},
		"in a store, spent":        {lot: sidecarComputeLotAnswer{Kind: 1, Market: 2}},
		"in a store, returned":     {lot: sidecarComputeLotAnswer{Kind: 1, Market: 2, RemainingNanoUsd: 9, ReversedTimeMs: recent}},
		"added by support":         {lot: sidecarComputeLotAnswer{Kind: 4, Market: 4, RemainingNanoUsd: 9}},
		"a promotion":              {lot: sidecarComputeLotAnswer{Kind: 3, Market: 5, RemainingNanoUsd: 9, ExpireTimeMs: until}},
		"with a coin":              {lot: sidecarComputeLotAnswer{Kind: 1, Market: 6, RemainingNanoUsd: 9}},
	} {
		test.lot.LotId, test.lot.AmountNanoUsd = "lot", &amount
		if test.lot.CreateTimeMs == 0 {
			test.lot.CreateTimeMs = recent
		}
		row := test.lot.row(now)
		if row == nil {
			t.Fatalf("%s: no row", name)
		}
		if row.RefundBy != test.by || row.RefundableNanoUsd != test.back || row.RefundUntilMillis != test.untilWas {
			t.Errorf("%s: by %q, %d until %d", name, row.RefundBy, row.RefundableNanoUsd, row.RefundUntilMillis)
		}
	}
}

// The newest of three credits can go back: $5 of its $7.
func newTestComputeRefundSource() *testComputeViewSource {
	source := newTestComputeViewSource()
	source.creditCount = 3
	source.accountRead.balanceNanoUsd, source.accountRead.availableNanoUsd = 21_000_000_000, 19_000_000_000
	source.creditOf = testComputeRefundable(5_000_000_000)
	source.refundedNanoUsd = 5_000_000_000
	return source
}

func testComputeRefundable(refundableNanoUsd int64) func(row *SidecarComputeCreditRow) {
	return func(row *SidecarComputeCreditRow) {
		if row.Key == testComputeCredit(2).Key {
			row.LeftNanoUsd, row.RefundBy, row.RefundableNanoUsd, row.RefundUntilMillis = 7_000_000_000, SidecarComputeRefundByCard, refundableNanoUsd, 1_900_000_000_000
		}
	}
}

func testComputeRefunded(refundedNanoUsd int64) func(row *SidecarComputeCreditRow) {
	return func(row *SidecarComputeCreditRow) {
		if row.Key == testComputeCredit(2).Key {
			row.State, row.LeftNanoUsd, row.RefundedNanoUsd = SidecarComputeCreditRefunded, 7_000_000_000-refundedNanoUsd, refundedNanoUsd
		}
	}
}

func openTestComputeRefund(ctx context.Context, t *testing.T, source *testComputeViewSource) *SidecarComputeViewController {
	t.Helper()
	vc, _ := openTestComputeView(ctx, t, source)
	vc.SetCreditsShown(true)
	sidecarViewSettle()
	vc.OpenRefund(testComputeCredit(2).Key)
	sidecarViewSettle()
	return vc
}

// The question names what goes back, what stays and what is left after it. It is sent once, with the amount shown, and
// afterwards the balance and the credits are those of after it.
func TestSidecarComputeRefundAsksAndIsDone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeRefundSource()
		vc := openTestComputeRefund(ownerCtx, t, source)
		refund := vc.GetSnapshot().Refund
		revision := refund.Revision
		connect.AssertEqual(t, revision != "", true)
		connect.AssertEqual(t, *refund, SidecarComputeRefund{
			Open: true, Key: testComputeCredit(2).Key, Revision: revision, AmountNanoUsd: 5_000_000_000, StaysNanoUsd: 2_000_000_000,
			UntilMillis: 1_900_000_000_000, AfterNanoUsd: 14_000_000_000, AfterKnown: true,
		})
		connect.AssertEqual(t, len(source.refunds), 0)

		source.set(func(source *testComputeViewSource) { source.delay = time.Second })
		vc.SendRefund(revision)
		vc.SendRefund(revision)
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Refund.State, SidecarComputeActionSending)
		source.set(func(source *testComputeViewSource) {
			source.creditOf = testComputeRefunded(5_000_000_000)
			source.accountRead.version, source.accountRead.availableNanoUsd = 2, 14_000_000_000
		})
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Refund.State, snapshot.Refund.ErrorId, snapshot.Refund.AmountNanoUsd, snapshot.Refund.Revision},
			[]any{SidecarComputeActionDone, "", int64(5_000_000_000), ""})
		row := snapshot.Credits.Get(0)
		connect.AssertEqual(t, []any{row.State, row.RefundedNanoUsd, row.LeftNanoUsd, row.RefundBy, snapshot.AvailableNanoUsd},
			[]any{SidecarComputeCreditRefunded, int64(5_000_000_000), int64(2_000_000_000), "", int64(14_000_000_000)})
		// done is done
		vc.SendRefund(revision)
		vc.SendRefund("")
		sidecarViewSettle()
		connect.AssertEqual(t, source.refunds, []string{testComputeCredit(2).Key + ":5000000000"})
		vc.CloseRefund()
		sidecarViewSettle()
		connect.AssertEqual(t, *vc.GetSnapshot().Refund, SidecarComputeRefund{})
		// it has nothing more to ask about, nor have the others
		for i := range 3 {
			vc.OpenRefund(testComputeCredit(i).Key)
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().Refund.Open, false)
		}
	})
}

// What is read while the refund is sent has it already: the question stays as it was sent until the answer comes.
func TestSidecarComputeRefundReadBeforeItsAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeRefundSource()
		vc := openTestComputeRefund(ownerCtx, t, source)
		sent := *vc.GetSnapshot().Refund
		sent.State = SidecarComputeActionSending
		held := make(chan struct{})
		source.set(func(source *testComputeViewSource) { source.refundHeld = held })
		vc.SendRefund(sent.Revision)
		synctest.Wait()
		connect.AssertEqual(t, *vc.GetSnapshot().Refund, sent)
		source.set(func(source *testComputeViewSource) {
			source.creditOf = testComputeRefunded(5_000_000_000)
			source.accountRead.version, source.accountRead.availableNanoUsd = 2, 14_000_000_000
		})
		source.changed()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Credits.Get(0).RefundedNanoUsd, snapshot.AvailableNanoUsd}, []any{int64(5_000_000_000), int64(14_000_000_000)})
		connect.AssertEqual(t, *snapshot.Refund, sent)
		close(held)
		sidecarViewSettle()
		refund := vc.GetSnapshot().Refund
		connect.AssertEqual(t, []any{refund.State, refund.ErrorId, refund.AmountNanoUsd, refund.Revision}, []any{SidecarComputeActionDone, "", int64(5_000_000_000), ""})
	})
}

// More was spent while the question stood: what was confirmed isn't sent, and the question has the amount of now.
func TestSidecarComputeRefundOfAnotherAmountAsksAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeRefundSource()
		vc := openTestComputeRefund(ownerCtx, t, source)
		seen := vc.GetSnapshot().Refund.Revision
		source.set(func(source *testComputeViewSource) {
			source.creditOf, source.accountRead.version = testComputeRefundable(4_000_000_000), 2
		})
		source.changed()
		sidecarViewSettle()
		vc.SendRefund(seen)
		sidecarViewSettle()
		refund := vc.GetSnapshot().Refund
		connect.AssertEqual(t, []any{refund.State, refund.ErrorId, refund.AmountNanoUsd, len(source.refunds)},
			[]any{SidecarComputeActionFailed, SidecarComputeErrorOfferChanged, int64(4_000_000_000), 0})
		// the service found it changed as well
		source.set(func(source *testComputeViewSource) {
			source.refundErr = &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
			source.creditOf = testComputeRefundable(3_000_000_000)
		})
		vc.SendRefund(refund.Revision)
		sidecarViewSettle()
		refund = vc.GetSnapshot().Refund
		connect.AssertEqual(t, []any{refund.State, refund.ErrorId, refund.AmountNanoUsd}, []any{SidecarComputeActionFailed, SidecarComputeErrorOfferChanged, int64(3_000_000_000)})
		// all of it was spent
		source.set(func(source *testComputeViewSource) { source.creditOf = nil })
		vc.Refresh()
		sidecarViewSettle()
		refund = vc.GetSnapshot().Refund
		connect.AssertEqual(t, []any{refund.State, refund.ErrorId, refund.Revision, refund.AmountNanoUsd}, []any{SidecarComputeActionFailed, SidecarComputeErrorNotRefundable, "", int64(0)})
	})
}

// A lost answer is not known yet, never failed: what is read says that it was done, and while nothing says so the same
// act can be sent again.
func TestSidecarComputeRefundWithALostAnswerIsNotKnownYet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeRefundSource()
		source.refundErr = errors.New("connection reset")
		vc := openTestComputeRefund(ownerCtx, t, source)
		vc.SendRefund(vc.GetSnapshot().Refund.Revision)
		sidecarViewSettle()
		refund := vc.GetSnapshot().Refund
		connect.AssertEqual(t, []any{refund.State, refund.ErrorId, refund.AmountNanoUsd, refund.Revision != ""},
			[]any{SidecarComputeActionUnknown, SidecarComputeErrorUnanswered, int64(5_000_000_000), true})
		vc.SendRefund(refund.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.refunds), 2)
		connect.AssertEqual(t, vc.GetSnapshot().Refund.State, SidecarComputeActionUnknown)
		source.set(func(source *testComputeViewSource) { source.creditOf = testComputeRefunded(5_000_000_000) })
		vc.Refresh()
		sidecarViewSettle()
		refund = vc.GetSnapshot().Refund
		connect.AssertEqual(t, []any{refund.State, refund.ErrorId, refund.AmountNanoUsd, refund.Revision}, []any{SidecarComputeActionDone, "", int64(5_000_000_000), ""})
	})
}

// A question that was closed keeps nothing of an answer that comes later, nor does the next one.
func TestSidecarComputeRefundClosedWhileItIsSent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeRefundSource()
		vc := openTestComputeRefund(ownerCtx, t, source)
		source.set(func(source *testComputeViewSource) { source.delay = time.Second })
		reads := source.counted("account")
		vc.SendRefund(vc.GetSnapshot().Refund.Revision)
		vc.CloseRefund()
		sidecarViewSettle()
		connect.AssertEqual(t, *vc.GetSnapshot().Refund, SidecarComputeRefund{})
		connect.AssertEqual(t, []any{len(source.refunds), reads < source.counted("account")}, []any{1, true})
	})
}

// What each answer of the service means: refused before anything moved, or not known.
func TestSidecarComputeRefundOverTheApi(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputeViewApiSource(context.Background(), api)
	service.set("POST /compute/refund", 0, `{"lot_id":"lot","refunded_nano_usd":5000000000}`)
	back, err := source.refund(context.Background(), "lot", 5_000_000_000)
	connect.AssertEqual(t, []any{back, err}, []any{int64(5_000_000_000), nil})
	for _, test := range []struct {
		status  int
		body    string
		id      string
		refused bool
	}{
		{http.StatusConflict, `{"code":"not_refundable"}`, SidecarComputeErrorNotRefundable, true},
		{http.StatusConflict, `{"code":"refund_changed"}`, SidecarComputeErrorOfferChanged, true},
		{http.StatusForbidden, `{"code":"role_required"}`, SidecarComputeErrorMayNotRefund, true},
		{http.StatusTooManyRequests, `{"code":"rate_limited"}`, SidecarComputeErrorBusy, true},
		{http.StatusBadRequest, `{"code":"bad_request"}`, SidecarComputeErrorFailed, true},
		{http.StatusServiceUnavailable, `{"code":"unavailable"}`, SidecarComputeErrorFailed, true},
		{http.StatusInternalServerError, `{"code":"internal"}`, SidecarComputeErrorFailed, false},
		{http.StatusBadGateway, ``, SidecarComputeErrorFailed, false},
		{http.StatusServiceUnavailable, ``, SidecarComputeErrorFailed, false},
		{0, `{"lot_id":"other","refunded_nano_usd":5000000000}`, SidecarComputeErrorFailed, false},
		{0, `{"lot_id":"lot"}`, SidecarComputeErrorFailed, false},
	} {
		service.set("POST /compute/refund", test.status, test.body)
		_, err := source.refund(context.Background(), "lot", 5_000_000_000)
		if err == nil {
			t.Errorf("%d %s: no error", test.status, test.body)
			continue
		}
		if id, refused := sidecarComputeActErrorOf(err); id != test.id || refused != test.refused {
			t.Errorf("%d %s: %s, refused %t, want %s and %t", test.status, test.body, id, refused, test.id, test.refused)
		}
	}
	// signed out: it never left
	api.SetByJwt("")
	if id, refused := sidecarComputeActErrorOf(func() error { _, err := source.refund(context.Background(), "lot", 1); return err }()); !refused {
		t.Errorf("signed out: %s may have been sent", id)
	}
}
