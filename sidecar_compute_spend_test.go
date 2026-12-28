//go:build !ios_extension && !js

package sdk

// The spend and the answers of the compute balance's page, ported from Android's
// ComputePresentationTest, ComputeJsonTest and ComputeGoldensTest, which this
// replaces. The amounts are not real.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func testComputeFigures(amountNanoUsd int64) sidecarComputeFigures {
	return sidecarComputeFigures{amountNanoUsd: amountNanoUsd, count: 1}
}

func testComputeSpendRow(key string, name string, total *sidecarComputeFigures, days ...sidecarComputeFigures) sidecarComputeSpendRow {
	return sidecarComputeSpendRow{key: key, name: name, total: total, days: days}
}

func testComputeInferenceLine() sidecarComputeSpendLine {
	qwen, kimi, unnamed := testComputeFigures(7_000_000_000), testComputeFigures(2_000_000_000), testComputeFigures(1)
	return sidecarComputeSpendLine{
		service: SidecarComputeServiceInference,
		total:   sidecarComputeFigures{amountNanoUsd: 9_000_000_000, refundedNanoUsd: 100_000_000, count: 12},
		days:    []sidecarComputeFigures{testComputeFigures(1_000_000_000), {}, testComputeFigures(2_000_000_000)},
		rows: []sidecarComputeSpendRow{
			testComputeSpendRow("qwen", "Qwen", &qwen, testComputeFigures(1_000_000_000), sidecarComputeFigures{}, testComputeFigures(500_000_000)),
			testComputeSpendRow("kimi", "Kimi", &kimi, sidecarComputeFigures{}, sidecarComputeFigures{}, testComputeFigures(1_500_000_000)),
			// a charge of no model counts in the totals alone
			testComputeSpendRow("", "", &unnamed, testComputeFigures(1)),
		},
	}
}

func testComputeSpend() *sidecarComputeSpend {
	return &sidecarComputeSpend{
		days: []string{"2026-12-06", "2026-12-07", "2026-12-08"}, firstChargeDay: "2026-11-20",
		lines: []sidecarComputeSpendLine{testComputeInferenceLine(), {
			service: SidecarComputeServiceSearch,
			total:   sidecarComputeFigures{amountNanoUsd: 60_000_000, count: 12, searches: 12},
			days: []sidecarComputeFigures{
				{}, {amountNanoUsd: 10_000_000, count: 1, searches: 2}, {amountNanoUsd: 20_000_000, count: 1, searches: 4},
			},
		}},
	}
}

func TestSidecarComputeSpendOfTheDaysOrSinceTheFirstCharge(t *testing.T) {
	spend := testComputeSpend()
	line := testComputeInferenceLine()
	connect.AssertEqual(t, line.figures(SidecarComputeWindowRecent), sidecarComputeFigures{amountNanoUsd: 3_000_000_000, count: 2})
	connect.AssertEqual(t, line.figures(SidecarComputeWindowAll), line.total)
	connect.AssertEqual(t, spend.figures(SidecarComputeWindowRecent).amountNanoUsd, int64(3_030_000_000))
	connect.AssertEqual(t, spend.figures(SidecarComputeWindowAll).amountNanoUsd, int64(9_060_000_000))
	connect.AssertEqual(t, spend.figures(SidecarComputeWindowAll).refundedNanoUsd, int64(100_000_000))
	connect.AssertEqual(t, spend.dayAmounts(), []int64{1_000_000_000, 10_000_000, 2_020_000_000})
}

func TestSidecarComputeServicesListTheThreeAlways(t *testing.T) {
	spend := testComputeSpend()
	servicesOf := func(sums []sidecarComputeServiceSum) []string {
		services := []string{}
		for _, sum := range sums {
			services = append(services, sum.service)
		}
		return services
	}
	services := spend.services(SidecarComputeWindowAll)
	connect.AssertEqual(t, servicesOf(services), []string{SidecarComputeServiceEnclaves, SidecarComputeServiceInference, SidecarComputeServiceSearch})
	connect.AssertEqual(t, services[0].figures, sidecarComputeFigures{})
	connect.AssertEqual(t, services[1].modelCount, 2)
	connect.AssertEqual(t, services[2].figures.searches, int64(12))
	spend.lines = append(spend.lines, sidecarComputeSpendLine{service: SidecarComputeServiceAdjustments, total: testComputeFigures(-500_000_000)})
	connect.AssertEqual(t, len(spend.services(SidecarComputeWindowAll)), 4)
	// it had nothing in the days
	connect.AssertEqual(t, len(spend.services(SidecarComputeWindowRecent)), 3)
	one := testComputeInferenceLine()
	one.rows = one.rows[1:2]
	spend.lines = []sidecarComputeSpendLine{one}
	connect.AssertEqual(t, spend.services(SidecarComputeWindowRecent)[1].modelCount, 1)
}

func TestSidecarComputeBreakdownAddsEachIdUp(t *testing.T) {
	line := testComputeInferenceLine()
	rows := sidecarComputeBreakdown([]sidecarComputeSpendLine{line}, SidecarComputeWindowAll)
	connect.AssertEqual(t, rows, []sidecarComputeBreakdownRow{
		{key: "qwen", name: "Qwen", figures: testComputeFigures(7_000_000_000)},
		{key: "kimi", name: "Kimi", figures: testComputeFigures(2_000_000_000)},
	})
	// in the days Qwen's 1.00 and 0.50 tie with Kimi's 1.50, and keep the
	// answer's order
	rows = sidecarComputeBreakdown([]sidecarComputeSpendLine{line}, SidecarComputeWindowRecent)
	connect.AssertEqual(t, []string{rows[0].key, rows[1].key}, []string{"qwen", "kimi"})
	connect.AssertEqual(t, rows[0].figures.amountNanoUsd, rows[1].figures.amountNanoUsd)
	// an enclave's run and its disk are one row, with the name one of them knows
	run, disk := testComputeFigures(1), testComputeFigures(2)
	rows = sidecarComputeBreakdown([]sidecarComputeSpendLine{
		{service: SidecarComputeServiceEnclaves, rows: []sidecarComputeSpendRow{testComputeSpendRow("e1", "", &run)}},
		{service: SidecarComputeServiceEnclaves, rows: []sidecarComputeSpendRow{testComputeSpendRow("e1", "Indexer", &disk)}},
	}, SidecarComputeWindowAll)
	connect.AssertEqual(t, rows, []sidecarComputeBreakdownRow{{key: "e1", name: "Indexer", figures: sidecarComputeFigures{amountNanoUsd: 3, count: 2}}})
	// an agent's row has no total: its days count in either window, and it is said
	agents := &sidecarComputeSpend{lines: []sidecarComputeSpendLine{{
		service: SidecarComputeServiceInference, rows: []sidecarComputeSpendRow{testComputeSpendRow("a1", "Reviewer", nil, testComputeFigures(2), testComputeFigures(3))},
	}}}
	connect.AssertEqual(t, sidecarComputeBreakdown(agents.lines, SidecarComputeWindowAll)[0].figures.amountNanoUsd, int64(5))
	connect.AssertEqual(t, agents.recentOnly(), true)
	connect.AssertEqual(t, testComputeSpend().recentOnly(), false)
	idle := sidecarComputeFigures{}
	connect.AssertEqual(t, len(sidecarComputeBreakdown([]sidecarComputeSpendLine{{rows: []sidecarComputeSpendRow{testComputeSpendRow("z", "Idle", &idle)}}}, SidecarComputeWindowAll)), 0)
}

// Rounded down, so the share is never said to be more than it was, and exact for
// more tokens than a product of int64 holds.
func TestSidecarComputeCachedShare(t *testing.T) {
	for _, test := range []struct {
		figures sidecarComputeFigures
		points  int64
	}{
		{figures: sidecarComputeFigures{inputTokens: 3, cachedTokens: 2}, points: 6666},
		{figures: sidecarComputeFigures{inputTokens: 100, cachedTokens: 78}, points: 7800},
		{figures: sidecarComputeFigures{inputTokens: 1 << 62, cachedTokens: 1 << 61}, points: 5000},
		{figures: sidecarComputeFigures{inputTokens: 5}, points: 0},
		{figures: sidecarComputeFigures{}, points: -1},
		{figures: sidecarComputeFigures{inputTokens: 1, cachedTokens: 2}, points: -1},
		{figures: sidecarComputeFigures{inputTokens: 1, cachedTokens: -1}, points: -1},
		{figures: sidecarComputeFigures{inputTokens: 1, cacheWriteTokens: -1}, points: -1},
	} {
		connect.AssertEqual(t, test.figures.cachedBasisPoints(), test.points)
	}
}

func TestSidecarComputeSavingOnlyOfAWholeUnrefundedWindow(t *testing.T) {
	whole := `{"days":["2026-12-01"],"saved_by_waiting_nano_usd":4,"lines":[{"kind":1,"total":{"count":1,"amount_nano_usd":6},` +
		`"days":[{"count":1,"amount_nano_usd":6,"refunded_nano_usd":0}]}]}`
	savedOf := func(word string) int64 {
		spend, err := sidecarComputeSpendOf(word, nil)
		if err != nil {
			t.Fatal(err)
		}
		return spend.savedNanoUsd
	}
	connect.AssertEqual(t, savedOf(whole), int64(4))
	for _, change := range [][2]string{
		{":4,", ":0,"}, {":4,", `:"4",`}, {":0}", ":1}"}, {"saved_by_waiting_nano_usd", "absent"}, {`"kind":1,`, `"kind":6,`},
	} {
		connect.AssertEqual(t, savedOf(strings.Replace(whole, change[0], change[1], 1)), int64(0))
	}
}

func TestSidecarComputeSpendAnswer(t *testing.T) {
	spend, err := sidecarComputeSpendOf(`{
		"by":"model","days":["2026-12-06","2026-12-07","2026-12-08"],
		"window_start":"2026-12-06T00:00:00Z","window_end":"2026-12-09T00:00:00Z",
		"first_charge_day":"2026-11-20","update_time":"2026-12-08T12:00:00Z","held_nano_usd":40000000,
		"lines":[
			{"service":"inference","kind":1,
			 "total":{"amount_nano_usd":9000000000,"refunded_nano_usd":100000000,"count":12,"units":{"input_tokens":1}},
			 "days":[{"amount_nano_usd":1000000000,"count":2,"units":{}},null,{"amount_nano_usd":2000000000,"count":3,"units":{}}],
			 "rows":[
				{"name":{"text":"Qwen 3.8 27B\u0007","trust":"plain"},
				 "row":{"catalog_id":"chutes-qwen3.8-27b","total":{"amount_nano_usd":9000000000},"days":[{"amount_nano_usd":1000000000}]}},
				{"name":{"text":"unknown","trust":"unknown"},"row":{"catalog_id":"gone-model","days":[]}}
			 ]},
			{"service":"","kind":6,"total":{"amount_nano_usd":30000000,"count":6,"units":{"searches":6}},"days":[],"rows":[]}
		]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, spend.firstChargeDay, "2026-11-20")
	connect.AssertEqual(t, spend.windowEndMillis-spend.windowStartMillis, int64(3*24*3_600_000))
	line := spend.lines[0]
	connect.AssertEqual(t, line.total, sidecarComputeFigures{amountNanoUsd: 9_000_000_000, refundedNanoUsd: 100_000_000, count: 12, inputTokens: 1})
	// a day the answer left out is nothing spent, so every line has every day
	connect.AssertEqual(t, line.days, []sidecarComputeFigures{{amountNanoUsd: 1_000_000_000, count: 2}, {}, {amountNanoUsd: 2_000_000_000, count: 3}})
	connect.AssertEqual(t, line.rows[0].name, "Qwen 3.8 27B")
	connect.AssertEqual(t, line.rows[0].key, "chutes-qwen3.8-27b")
	connect.AssertEqual(t, len(line.rows[0].days), 3)
	connect.AssertEqual(t, line.rows[1].name, "")
	connect.AssertEqual(t, line.rows[1].total == nil, true)
	connect.AssertEqual(t, spend.lines[1].service, SidecarComputeServiceSearch)
	connect.AssertEqual(t, spend.lines[1].total.searches, int64(6))
	connect.AssertEqual(t, len(spend.lines[1].days), 3)

	_, err = sidecarComputeSpendOf(`{"refusal":{"code":"forbidden"}}`, nil)
	connect.AssertEqual(t, err != nil, true)
	_, err = sidecarComputeSpendOf(`{"days":"today"}`, nil)
	connect.AssertEqual(t, err != nil, true)
}

func TestSidecarComputeBalanceAnswer(t *testing.T) {
	account, err := sidecarComputeAccountOf(`{
		"available_nano_usd":11900000000,"held_nano_usd":500000000,"balance_nano_usd":12400000000,"promo_nano_usd":2000000000,
		"state":"low","version":41,"may_buy":true,"sales_open":true,
		"at_risk_enclave_ids":["0193a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6c","0193a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6d"],
		"indexer_days_left":null,"update_time":"2026-12-08T12:00:00Z"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, account, &sidecarComputeAccount{
		version: 41, state: "low", balanceNanoUsd: 12_400_000_000, availableNanoUsd: 11_900_000_000, heldNanoUsd: 500_000_000,
		promoNanoUsd: 2_000_000_000, mayBuy: true, salesOpen: true, updateMillis: 1_796_731_200_000, atRiskEnclaveCount: 2, indexerDaysLeft: -1,
	})
	for _, word := range []string{
		"", "[]", `{"balance_nano_usd":10}`, `{"balance_nano_usd":"10","available_nano_usd":20}`, `{"refusal":{"code":"forbidden","retry_after_ms":0}}`,
	} {
		if account, err := sidecarComputeAccountOf(word, nil); err == nil {
			t.Errorf("%s reads as %+v", word, account)
		}
	}
}

// Only the sdk's own warning of now says that files are deleted, and only to one
// who can do something about it.
func TestSidecarComputeStorageWarningIsTheSdksOwn(t *testing.T) {
	whole := `{"balance_nano_usd":0,"available_nano_usd":0,"state":"suspended","may_buy":true,"sales_open":true,` +
		`"storage_warning":{"delete_time_ms":1800000000000,"days_left":7,"move_to_islands":true,"add_credit":true}}`
	for _, test := range []struct {
		from      string
		to        string
		days      int64
		addCredit bool
	}{
		{days: 7, addCredit: true},
		{from: `"sales_open":true`, to: `"sales_open":false`, days: 7},
		{from: `"add_credit":true`, to: `"add_credit":false`, days: 7},
		{from: "suspended", to: "active"},
		{from: `"may_buy":true`, to: `"may_buy":false`},
		{from: `"move_to_islands":true`, to: `"move_to_islands":false`},
		{from: `"days_left":7`, to: `"days_left":0`},
		{from: "storage_warning", to: "unrecognized"},
	} {
		account, err := sidecarComputeAccountOf(strings.Replace(whole, test.from, test.to, 1), nil)
		if err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, account.storageDaysLeft(time.UnixMilli(1_800_000_000_000-600_000_000)), test.days)
		connect.AssertEqual(t, account.storageDaysLeft(time.UnixMilli(1_800_000_000_000)), int64(0))
		if test.days != 0 {
			connect.AssertEqual(t, account.storageAddCredit, test.addCredit)
		}
	}
}

func TestSidecarComputeTermsAnswer(t *testing.T) {
	terms, err := sidecarComputeTermsOf(`{
		"terms_version":7,"web_search_clause":{"version":3,"text":"Searches go to the search provider\nwith the query alone."},
		"accepted":[
			{"clause":"compute","version":7,"member_id":"0193a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6b","accept_time":"2026-11-01T10:00:00Z"},
			{"clause":"web_search","version":3,"member_id":"0193a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6f","accept_time":"2026-12-01T10:00:00Z"},
			{"clause":"web_search","version":2,"member_id":"0193a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6b","accept_time":"2026-11-02T10:00:00Z"}],
		"may_accept":true,"search_accepted":true,"search_current":true}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, terms, &sidecarComputeTerms{
		version: 3, text: "Searches go to the search provider\nwith the query alone.", acceptedVersion: 3, acceptedMillis: 1_796_119_200_000,
		mayAccept: true, searchAccepted: true, searchCurrent: true,
	})
	terms, err = sidecarComputeTermsOf(`{"terms_version":7,"accepted":[],"may_accept":true}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, terms, &sidecarComputeTerms{mayAccept: true})
}

func TestSidecarComputeRedemptionAnswer(t *testing.T) {
	redemption, err := sidecarComputeRedemptionOf(`{"lot_id":"0193a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6e","credit_nano_usd":5000000000,"expire_time":"2027-01-08T00:00:00Z"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, redemption, &sidecarComputeRedemption{creditNanoUsd: 5_000_000_000, expireMillis: 1_799_366_400_000})
	for _, test := range []struct {
		word    string
		err     error
		id      string
		refused bool
	}{
		{word: `{"refusal":{"code":"code_redeemed"}}`, id: SidecarComputeRedeemUsed, refused: true},
		{word: `{"refusal":{"code":"balance_cap"}}`, id: SidecarComputeErrorBalanceCap, refused: true},
		{word: `{"lot_id":"x"}`, id: SidecarComputeErrorFailed},
		{err: errors.New("connection reset"), id: SidecarComputeErrorFailed},
	} {
		_, err := sidecarComputeRedemptionOf(test.word, test.err)
		id, refused := sidecarComputeActErrorOf(err)
		connect.AssertEqual(t, id, test.id)
		connect.AssertEqual(t, refused, test.refused)
	}
}

// The fixtures every app decoded before are read here once, for all of them.
func TestSidecarComputeSharedFixtures(t *testing.T) {
	golden := func(name string) string {
		content, err := os.ReadFile(filepath.Join("testdata", "app", "compute", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	account, err := sidecarComputeAccountOf(golden("balance"), nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, account.creditExpireMillis, int64(1_828_915_200_000))
	connect.AssertEqual(t, account.storage.byteCount, int64(100_000_000_000))
	connect.AssertEqual(t, account.storage.funded, true)
	connect.AssertEqual(t, len(account.reserves), 1)
	connect.AssertEqual(t, account.reserves[0].open && account.reserves[0].renew, true)
	connect.AssertEqual(t, account.reserves[0].leftNanoUsd, int64(4_320_000_000))
	_, err = sidecarComputeAccountOf(golden("balance-refused"), nil)
	connect.AssertEqual(t, err != nil, true)

	spend, err := sidecarComputeSpendOf(golden("spend-by-member"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// the longer kept writes are among the writes, and are not added again
	connect.AssertEqual(t, spend.lines[0].total.cachedTokens, int64(2_000))
	connect.AssertEqual(t, spend.lines[0].total.cacheWriteTokens, int64(400))

	charges, err := sidecarComputeChargesOf(golden("charges"), nil)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, 0 < len(charges.rows), true)
	for _, row := range charges.rows {
		connect.AssertEqual(t, row.Key != "" && row.StartMillis != 0 && row.Day != "", true)
	}
	if _, err := sidecarComputeTermsOf(golden("terms"), nil); err != nil {
		t.Fatal(err)
	}
}
