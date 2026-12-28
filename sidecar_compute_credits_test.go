//go:build !ios_extension && !js

package sdk

// The credits that were added to the balance: what each row says, how they are read by months, and who may not see them.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// What became of a credit. What the person is told is left is never more than what can still be spent.
func TestSidecarComputeCreditRows(t *testing.T) {
	now := time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)
	added := time.Date(2026, time.November, 30, 23, 59, 59, 0, time.UTC).UnixMilli()
	before, after := now.Add(-time.Hour).UnixMilli(), now.Add(time.Hour).UnixMilli()
	amount := int64(15_000_000_000)
	for _, test := range []struct {
		lot                      sidecarComputeLotAnswer
		kind, state              string
		left, expired, ended     int64
		expireMillis, refundedOf int64
	}{
		{lot: sidecarComputeLotAnswer{Kind: 1, RemainingNanoUsd: 5}, kind: SidecarComputeCreditBought, state: SidecarComputeCreditOpen, left: 5},
		{lot: sidecarComputeLotAnswer{Kind: 2}, kind: SidecarComputeCreditPlan, state: SidecarComputeCreditUsed},
		{lot: sidecarComputeLotAnswer{Kind: 4, RemainingNanoUsd: 5}, kind: SidecarComputeCreditAdjustment, state: SidecarComputeCreditOpen, left: 5},
		{lot: sidecarComputeLotAnswer{Kind: 5, RemainingNanoUsd: 5}, kind: SidecarComputeCreditPaygo, state: SidecarComputeCreditOpen, left: 5},
		{lot: sidecarComputeLotAnswer{Kind: 3, RemainingNanoUsd: 5, ExpireTimeMs: after}, kind: SidecarComputeCreditPromotion, state: SidecarComputeCreditOpen, left: 5, expireMillis: after},
		// expired: written down by the service, or not yet
		{lot: sidecarComputeLotAnswer{Kind: 3, LapsedNanoUsd: 5, ExpireTimeMs: before}, kind: SidecarComputeCreditPromotion, state: SidecarComputeCreditExpired, expired: 5, ended: before, expireMillis: before},
		{lot: sidecarComputeLotAnswer{Kind: 3, RemainingNanoUsd: 5, ExpireTimeMs: before}, kind: SidecarComputeCreditPromotion, state: SidecarComputeCreditExpired, expired: 5, ended: before, expireMillis: before},
		// used up before its day
		{lot: sidecarComputeLotAnswer{Kind: 3, ExpireTimeMs: before}, kind: SidecarComputeCreditPromotion, state: SidecarComputeCreditUsed, expireMillis: before},
		{lot: sidecarComputeLotAnswer{Kind: 1, RemainingNanoUsd: 5, RefundedNanoUsd: 7}, kind: SidecarComputeCreditBought, state: SidecarComputeCreditRefunded, left: 5, refundedOf: 7},
		{lot: sidecarComputeLotAnswer{Kind: 1, RefundedNanoUsd: 7}, kind: SidecarComputeCreditBought, state: SidecarComputeCreditRefunded, refundedOf: 7},
		// a payment that was returned leaves nothing, whatever else was written
		{lot: sidecarComputeLotAnswer{Kind: 1, RemainingNanoUsd: 5, RefundedNanoUsd: 7, ReversedTimeMs: before}, kind: SidecarComputeCreditBought, state: SidecarComputeCreditReversed, ended: before, refundedOf: 7},
	} {
		test.lot.LotId, test.lot.AmountNanoUsd, test.lot.CreateTimeMs = "lot", &amount, added
		row := test.lot.row(now)
		if row == nil {
			t.Fatalf("no row of %+v", test.lot)
		}
		connect.AssertEqual(t, *row, SidecarComputeCreditRow{
			Key: "lot", Day: "2026-11-30", AddedMillis: added, Kind: test.kind, State: test.state, AmountNanoUsd: amount, LeftNanoUsd: test.left,
			ExpireMillis: test.expireMillis, EndedMillis: test.ended, ExpiredNanoUsd: test.expired, RefundedNanoUsd: test.refundedOf,
		})
	}
	negative := int64(-1)
	for _, lot := range []sidecarComputeLotAnswer{
		{Kind: 1, AmountNanoUsd: &amount, CreateTimeMs: added}, {LotId: "lot", Kind: 6, AmountNanoUsd: &amount, CreateTimeMs: added},
		{LotId: "lot", Kind: 1, CreateTimeMs: added}, {LotId: "lot", Kind: 1, AmountNanoUsd: &negative, CreateTimeMs: added},
		{LotId: "lot", Kind: 1, AmountNanoUsd: &amount}, {LotId: "lot", Kind: 1, AmountNanoUsd: &amount, CreateTimeMs: added, RemainingNanoUsd: -1},
	} {
		if row := lot.row(now); row != nil {
			t.Errorf("%+v is shown as %+v", lot, row)
		}
	}
}

// By the api's months, newest first, with nothing of a card or an order in what an app is given.
func TestSidecarComputeCreditsOverTheApi(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputeViewApiSource(context.Background(), api)
	service.set("GET /compute/statement", 0, `{"month":"2026-12","rows":[],"lots":[
		{"lot_id":"b","kind":2,"market":1,"market_ref":"sub_synthetic","amount_nano_usd":15000000000,"remaining_nano_usd":15000000000,"create_time_ms":1797206400000},
		{"lot_id":"a","kind":1,"market":1,"amount_nano_usd":5000000000,"remaining_nano_usd":0,"create_time_ms":1797206300000,"refunded_nano_usd":1000000000}],
		"previous_lot_month":"2026-01"}`)
	answer, err := source.credits(context.Background(), "2026-12")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer.nextCursor, "2026-01")
	connect.AssertEqual(t, []string{answer.rows[0].Key, answer.rows[1].Key}, []string{"b", "a"})
	if text := string(mustJson(t, answer.rows[0])); strings.Contains(text, "synthetic") || strings.Contains(text, "market") || strings.Contains(text, "stripe") {
		t.Errorf("a credit says with what it was paid: %s", text)
	}
	// a time in which nothing could spend stands among them on the day it ended
	service.set("GET /compute/statement", 0, `{"lots":[
		{"lot_id":"b","kind":2,"market":1,"amount_nano_usd":15000000000,"remaining_nano_usd":15000000000,"create_time_ms":1797206400000},
		{"lot_id":"a","kind":1,"market":1,"amount_nano_usd":5000000000,"remaining_nano_usd":0,"create_time_ms":1796601600000}],
		"extensions":[{"day_count":3,"start_time_ms":1796688000000,"end_time_ms":1796940000000}],"previous_lot_month":""}`)
	extended, err := source.credits(context.Background(), "2026-12")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []string{extended.rows[0].Key, extended.rows[2].Key}, []string{"b", "a"})
	connect.AssertEqual(t, *extended.rows[1], SidecarComputeCreditRow{
		Key: "extended/1796688000000", Day: time.UnixMilli(1796940000000).UTC().Format(time.DateOnly), AddedMillis: 1796940000000,
		Kind: SidecarComputeCreditExtended, ExtendedDays: 3,
	})
	func() {
		service.stateLock.Lock()
		defer service.stateLock.Unlock()
		connect.AssertEqual(t, slices.Contains(service.uris, "/compute/statement?part=lots&month=2026-12"), true)
	}()
	// the first page is of the month that is now
	service.set("GET /compute/statement", 0, `{"lots":[],"previous_lot_month":""}`)
	if answer, err = source.credits(context.Background(), ""); err != nil || len(answer.rows) != 0 || answer.nextCursor != "" {
		t.Errorf("no credits: %+v %v", answer, err)
	}
	for _, test := range []struct {
		status int
		body   string
		state  string
	}{
		{status: http.StatusForbidden, body: `{"code":"may_not_see"}`, state: SidecarReadNotAllowed},
		{status: http.StatusBadRequest, body: `{"code":"bad_request"}`, state: SidecarReadUnavailable},
		{status: http.StatusServiceUnavailable, body: `{"code":"unavailable"}`},
		// a month that is not before the one asked for would be read for ever
		{body: `{"lots":[],"previous_lot_month":"2026-12"}`}, {body: `{"lots":[]}`}, {body: `{"lots":[{}],"previous_lot_month":""}`},
		{body: `{"lots":[],"previous_lot_month":"","extensions":[{"day_count":0,"start_time_ms":1,"end_time_ms":2}]}`},
	} {
		service.set("GET /compute/statement", test.status, test.body)
		_, err := source.credits(context.Background(), "2026-12")
		var readError *sidecarReadError
		state := ""
		if errors.As(err, &readError) {
			state = readError.state
		}
		if err == nil || state != test.state {
			t.Errorf("%d %s: %v, hidden as %q, want %q", test.status, test.body, err, state, test.state)
		}
	}
}

// An app that holds no sign-in to the account, as Windows and Linux after a restart, reads them with its device's word;
// one that holds it asks the api itself, which then says what a refund would give back.
func TestSidecarComputeCreditsWithoutTheAccountsSignIn(t *testing.T) {
	const lots = `{"lots":[{"lot_id":"a","kind":1,"market":1,"amount_nano_usd":5000000000,"remaining_nano_usd":5000000000,"create_time_ms":1797206400000}],"previous_lot_month":"2026-01"}`
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeStatement: json.RawMessage(lots)})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	device := &sidecarComputeViewCoreSource{sidecarComputePlansCoreSource: &sidecarComputePlansCoreSource{compute: compute}}
	answer, err := device.credits(context.Background(), "2026-12")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(answer.rows), 1)
	connect.AssertEqual(t, answer.rows[0].AmountNanoUsd, int64(5_000_000_000))
	connect.AssertEqual(t, answer.nextCursor, "2026-01")
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 1)
	params := &sidecarControlComputeStatementParams{}
	connect.AssertEqual(t, json.Unmarshal(calls[0].params, params), nil)
	if calls[0].confirmed || !params.Lots || params.Month != "2026-12" {
		t.Errorf("the credits are asked for as %+v, confirmed %v", params, calls[0].confirmed)
	}

	service, api := newTestComputeApi(t)
	service.set("GET /compute/statement", 0, `{"lots":[],"previous_lot_month":""}`)
	device.api, device.added = api, newSidecarComputePlansApiSource(context.Background(), api)
	if answer, err = device.credits(context.Background(), "2026-12"); err != nil || len(answer.rows) != 0 || len(daemon.taken()) != 1 {
		t.Errorf("the account's sign-in isn't asked: %+v, %v", answer, err)
	}

	refused := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeStatement: &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "may_not_see"}}})
	device = &sidecarComputeViewCoreSource{sidecarComputePlansCoreSource: &sidecarComputePlansCoreSource{compute: newSidecarCompute(&sidecarComputeArgs{remote: refused})}}
	var readError *sidecarReadError
	if _, err := device.credits(context.Background(), "2026-12"); !errors.As(err, &readError) || readError.state != SidecarReadNotAllowed {
		t.Errorf("a role that sees its own part alone is told %v", err)
	}
}

// They are read only when they are shown, a page at a time as the person scrolls, and again when the balance moved.
func TestSidecarComputeViewCredits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.creditCount = 45
		vc, app := openTestComputeView(ownerCtx, t, source)
		given := func() []sidecarTestGiven[SidecarComputeViewSnapshot] {
			app.lock.Lock()
			defer app.lock.Unlock()
			return slices.Clone(app.given)
		}
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("credits"), 0)
		connect.AssertEqual(t, vc.GetSnapshot().CreditRead.State, SidecarReadLoading)
		vc.SetCreditsShown(true)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.CreditRead.State, snapshot.Credits.Len(), source.counted("credits")}, []any{SidecarReadContent, 20, 1})
		connect.AssertEqual(t, snapshot.Credits.Get(0).Key, testComputeCredit(44).Key)
		heldCount := len(given())
		vc.LoadOlderCredits()
		sidecarViewSettle()
		// What crosses to the app is the older page alone, in however many snapshots. It is the app that is looked at: a
		// controller has one reader, and forgets what a second one held once the first has something newer.
		crossed := 0
		for _, one := range given()[heldCount:] {
			crossed += one.snapshot.Credits.Len()
			connect.AssertEqual(t, one.snapshot.CreditList.Reset, false)
		}
		connect.AssertEqual(t, crossed, 20)
		vc.LoadOlderCredits()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Credits.Len(), 45)
		connect.AssertEqual(t, snapshot.Credits.Get(44).Key, testComputeCredit(0).Key)
		connect.AssertEqual(t, source.counted("charges"), 0)

		source.set(func(source *testComputeViewSource) { source.creditCount, source.accountRead.version = 46, 2 })
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Credits.Get(0).Key, testComputeCredit(45).Key)

		// a role that may not see them, and a failure that takes nothing away
		source.set(func(source *testComputeViewSource) { source.creditErr = errors.New("503") })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.CreditRead.State, snapshot.CreditRead.Stale, 0 < snapshot.Credits.Len()}, []any{SidecarReadContent, SidecarStaleRefreshFailed, true})
		source.set(func(source *testComputeViewSource) {
			source.creditErr = &sidecarReadError{state: SidecarReadNotAllowed}
		})
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.CreditRead.State, snapshot.Credits.Len(), snapshot.Read.State}, []any{SidecarReadNotAllowed, 0, SidecarReadContent})
	})
}

// A network that never had credit says so, and is not taken for one that could not be read.
func TestSidecarComputeViewWithoutCredits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		vc, _ := openTestComputeView(ownerCtx, t, source)
		vc.SetCreditsShown(true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().CreditRead.State, SidecarReadEmpty)
		source.set(func(source *testComputeViewSource) { source.creditErr = &sidecarReadError{offline: true} })
		vc2, _ := openTestComputeView(ownerCtx, t, source)
		vc2.SetCreditsShown(true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc2.GetSnapshot().CreditRead.State, SidecarReadFailed)
	})
}

// The page and the plan sheets open where no Sidecar is, over the person's sign-in.
func TestSidecarComputeOpensWithoutASidecar(t *testing.T) {
	service, api := newTestComputeApi(t)
	service.set("GET /compute/balance", 0, testComputeBarPeriod)
	service.set("GET /compute/reserve", 0, `{"reserves":[]}`)
	page := api.OpenSidecarComputeViewController()
	defer page.Close()
	plans := api.OpenSidecarComputePlansViewController()
	defer plans.Close()
	page.Start()
	plans.Start()
	h1PlusRpcEventually(t, "the page is read over the Api", func() bool {
		snapshot := page.GetSnapshot()
		return snapshot.Read.State == SidecarReadContent && snapshot.PlanRead.State == SidecarReadContent && snapshot.SpendRead.State == SidecarReadUnavailable
	})
	connect.AssertEqual(t, page.GetSnapshot().BalanceNanoUsd, int64(16_720_000_000))
	connect.AssertEqual(t, page.GetSnapshot().PayAct != "", true)
}
