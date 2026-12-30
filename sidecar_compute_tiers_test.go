//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Closed sales, role changes and a store subscription cannot open a
// second subscription. An eligible tier uses the network's own checkout.
func TestSidecarComputeTierPurchaseRights(t *testing.T) {
	for _, test := range []struct {
		buy    bool
		open   bool
		store  string
		reason string
	}{
		{open: true, reason: "may_not_buy"},
		{buy: false, open: false, reason: "may_not_buy"},
		{buy: true, reason: "plans_closed"},
		// a plan another store bills stops no payment (COMPUTE §48.6)
		{buy: true, open: true, store: "app_store"},
		{buy: true, open: true, store: "google_play"},
		{buy: true, open: true},
	} {
		network := sidecar.NewId()
		tiers := &sidecar.ComputeTiers{NetworkId: &network, NetworkPlan: "community", Plans: []*sidecar.ComputePlan{{Plan: "pro", Tier: "pro", MonthNanoUsd: 29_990_000_000}}, SalesOpen: test.open, MayBuy: test.buy, PriceList: json.RawMessage(`{}`)}
		if test.store != "" {
			tiers.Period = &sidecar.ComputePeriod{Market: test.store, Tier: "mini"}
		}
		daemon := newTestComputeDaemon(map[string]any{
			sidecarControlMethodComputeTiers:    tiers,
			sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Url: "https://checkout.example/plan"},
		})
		client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
		if _, err := client.Tiers(); err != nil {
			t.Fatal(err)
		}
		url, err := client.Subscribe("pro")
		if test.reason != "" {
			if err == nil || !strings.Contains(err.Error(), test.reason) || len(daemon.taken()) != 2 {
				t.Fatalf("incorrect purchase decision %+v %v", test, err)
			}
		} else if err != nil || url != "https://checkout.example/plan" {
			t.Fatalf("checkout %q %v", url, err)
		} else {
			calls := daemon.taken()
			var sent struct {
				Review *sidecar.ComputeTierReview `json:"review"`
			}
			if len(calls) != 3 || !calls[2].confirmed || json.Unmarshal(calls[2].params, &sent) != nil || sent.Review == nil || sent.Review.NetworkId != network || sent.Review.Tier != sidecar.ComputeTierPro || sent.Review.MonthNanoUsd != 29_990_000_000 {
				t.Fatal("subscription did not send the confirmed display price on this network")
			}
			if _, err := client.Checkout(`{"tier":2}`); err == nil || len(daemon.taken()) != 3 {
				t.Fatal("unreviewed tier bypassed Subscribe")
			}
		}
	}
}

// TIER-13. The person's request uses the fixed action only. A budget or a
// local model never even asks for a price list.
func TestSidecarComputePlanSheetAndRequest(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTiers:   &sidecar.ComputeTiers{NetworkPlan: "team", PriceList: json.RawMessage(`{}`)},
		sidecarControlMethodComputeRequest: &struct{}{},
		sidecarControlMethodComputeInvoice: &sidecar.ComputeInvoice{Asset: "btc", Quantity: 2, IntentId: "synthetic", Network: "Bitcoin", NetworkWarning: "Bitcoin only", Address: "example", Amount: "0.01", ExpiresAt: time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)},
	})
	client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	for _, action := range []string{"local", `{"action":"model","reason":"budget"}`} {
		if reply, err := client.Upsell(action); err != nil || reply != `{"sheet":""}` {
			t.Fatalf("%s %v", reply, err)
		}
	}
	if len(daemon.taken()) != 0 {
		t.Fatal("priced a local call or budget")
	}
	if reply, err := client.Upsell("model"); err != nil || reply != `{"sheet":"request","plan":"pro"}` {
		t.Fatalf("%s %v", reply, err)
	}
	if err := client.Request("model"); err != nil {
		t.Fatal(err)
	}
	if answer, err := client.BuyCredits(10, "crypto:btc"); err != nil || !strings.Contains(answer, "example") {
		t.Fatalf("invoice %s %v", answer, err)
	}
	calls := daemon.taken()
	if len(calls) != 3 || !calls[1].confirmed || calls[1].method != sidecarControlMethodComputeRequest || calls[2].method != sidecarControlMethodComputeInvoice {
		t.Fatal("unexpected daemon request")
	}
}

// The event reveals only bytes. Every mobile binding can reconstruct
// the same two prices without a second account read.
func TestSidecarComputeStorageEstimate(t *testing.T) {
	compute := &SidecarCompute{}
	if got, err := compute.StorageEstimate(10_000_000_000); err != nil || got != "" {
		t.Fatalf("small copy: %q, %v", got, err)
	}
	word, err := compute.StorageEstimate(40_000_000_000)
	estimate := &sidecar.ComputeStorageEstimate{}
	if err != nil || json.Unmarshal([]byte(word), estimate) != nil || estimate.ByteCount != 40_000_000_000 || estimate.RetentionNanoUsd != 1_972_602_740 || estimate.MonthNanoUsd != 2_000_000_000 {
		t.Fatalf("40 GB: %q, %v", word, err)
	}
}

// QD-1983. The app and the subsequent SDK review use the same network.
// A server-supplied id cannot substitute for the local enrollment.
func TestSidecarComputeTierDisplayUsesEnrollment(t *testing.T) {
	network, other, zero := sidecar.Id{1}, sidecar.Id{2}, sidecar.Id{}
	offer := func() *sidecar.ComputeTiers {
		return &sidecar.ComputeTiers{
			NetworkId: &other, NetworkPlan: "community", SalesOpen: true, MayBuy: true,
			Plans:     []*sidecar.ComputePlan{{Plan: "mini", Tier: "mini", MonthNanoUsd: 14_990_000_000}},
			PriceList: json.RawMessage(`{}`),
		}
	}
	word, plans, err := sidecarLocalComputeTiers(offer(), &network, &network)
	shown := &sidecar.ComputeTiers{}
	if err != nil || json.Unmarshal([]byte(word), shown) != nil || shown.NetworkId == nil || *shown.NetworkId != network {
		t.Fatalf("wrong displayed network: %q, %v", word, err)
	}
	review := plans.Review(sidecar.ComputeTierMini)
	if review == nil || review.NetworkId != network || review.MonthNanoUsd != shown.Plans[0].MonthNanoUsd {
		t.Fatal("the confirmation differs from the displayed offer")
	}
	for _, pair := range [][2]*sidecar.Id{{nil, nil}, {nil, &network}, {&network, nil}, {&network, &other}, {&zero, &zero}} {
		if word, plans, err := sidecarLocalComputeTiers(offer(), pair[0], pair[1]); err == nil || word != "" || plans != nil {
			t.Fatal("displayed or saved a plan without one current enrollment")
		}
	}
}

// QD-1983. A confirmed subscription cannot move to another network,
// use a changed price or run twice on a repeated Continue.
func TestSidecarComputeTierReviewRequired(t *testing.T) {
	network := sidecar.NewId()
	plan := &sidecar.ComputePlan{Plan: "mini", Tier: "mini", MonthNanoUsd: 14_990_000_000}
	tiers := &sidecar.ComputeTiers{
		NetworkId: &network, SalesOpen: true, MayBuy: true, NetworkPlan: "community",
		PriceList: json.RawMessage(`{}`), Plans: []*sidecar.ComputePlan{plan},
	}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTiers:    tiers,
		sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Changed: true},
	})
	client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	read := func() {
		t.Helper()
		if _, err := client.Tiers(); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func() {
		t.Helper()
		if _, err := client.Subscribe(plan.Tier); err == nil {
			t.Fatal("unreviewed subscription went through")
		}
	}
	refuse()
	read()
	plan.MonthNanoUsd++
	refuse()
	read()
	network = sidecar.NewId()
	refuse()
	read()
	tiers.Period = &sidecar.ComputePeriod{Market: "stripe", Tier: "pro", State: "active"}
	refuse()
	read()
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := client.Subscribe(plan.Tier)
			results <- err
		}()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("wanted one subscription, got %v, %v", first, second)
	}
	refuse()
	checkouts := 0
	for _, call := range daemon.taken() {
		if call.method == sidecarControlMethodComputeCheckout {
			checkouts++
		}
	}
	if checkouts != 1 {
		t.Fatalf("subscription sent %d times", checkouts)
	}
}

// A person whose plan a store sold still buys the next one here (COMPUTE 48.6):
// each read of the plans has its own copy of the id of the device that reported
// the store's plan, and the review of one read holds at the next.
func TestSidecarComputeSubscribeBesideAStoresPlan(t *testing.T) {
	network, phone := sidecar.NewId(), sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTiers: &sidecar.ComputeTiers{
			NetworkId: &network, SalesOpen: true, MayBuy: true, NetworkPlan: "community",
			PriceList: json.RawMessage(`{}`), Plans: []*sidecar.ComputePlan{{Plan: "pro", Tier: "pro", MonthNanoUsd: 29_990_000_000}},
			Period: &sidecar.ComputePeriod{Market: "app_store", Tier: "mini", State: "active", StoreSidecarId: &phone},
		},
		sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Changed: true},
	})
	client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	if _, err := client.Tiers(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Subscribe("pro"); err != nil {
		t.Fatalf("a plan beside one of the App Store's: %v", err)
	}
	checkouts := 0
	for _, call := range daemon.taken() {
		if call.method == sidecarControlMethodComputeCheckout {
			checkouts++
		}
	}
	if checkouts != 1 {
		t.Fatalf("the plan was asked for %d times", checkouts)
	}
}

// Test the actual paired device call. Never return a different amount,
// credentials or arbitrary refusal text, even from a successful daemon.
func TestSidecarComputeInvoiceMatchesReviewedPurchase(t *testing.T) {
	const base = `{"intent_id":"synthetic","network":"Bitcoin","network_warning":"Bitcoin only","amount":"0.01","address":"example","expires_at":"2027-01-15T00:00:00Z",`
	for _, answer := range []string{
		base + `"asset":"btc","quantity":1}`, base + `"asset":"eth","quantity":2}`,
		base + `"asset":"btc","quantity":2,"status_token":"private"}`,
		base + `"asset":"btc","quantity":2,"status":{"code":"private"}}`,
		base + `"asset":"btc","quantity":2,"refund_code":"private"}`,
		`{"refusal":{"code":"rate_limited","message":"private"}}`,
	} {
		daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeInvoice: json.RawMessage(answer)})
		client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
		if body, err := client.BuyCredits(10, "crypto:btc"); body != "" || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("returned an unmatched or overbroad paired invoice")
		}
	}
	const refused = `{"refusal":{"code":"sales_closed","retry_after_ms":17}}`
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeInvoice: json.RawMessage(refused)})
	client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	if body, err := client.BuyCredits(10, "crypto:btc"); err != nil || body != refused {
		t.Fatal("lost the sanitized refusal")
	}
	if body, err := client.BuyCredits(105, "crypto:btc"); err == nil || body != "" || len(daemon.taken()) != 1 {
		t.Fatal("requested an invoice above the ledger's bound")
	}
}

// A paired meter is only a read. Never expose web setup or subscription
// identifiers, even on an earlier daemon. Both reserve choices are explicit.
func TestSidecarComputePairedMeterAndReserve(t *testing.T) {
	id := sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputePaygo:   json.RawMessage(`{"state":"on","period_blocks_nano_usd":53,"checkout_url":"private","subscription":"private"}`),
		sidecarControlMethodComputeReserve: &sidecar.ComputeReserveResult{Reserve: &sidecar.ComputeReserve{EnclaveId: id, Open: true}},
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	usage, err := compute.Paygo()
	var meter sidecar.ComputePaygo
	if err != nil || json.Unmarshal([]byte(usage), &meter) != nil || meter.State != "on" || meter.PeriodBlocksNanoUsd != 53 || strings.Contains(usage, "private") {
		t.Fatal("the paired meter lost usage or exposed setup data")
	}
	if _, err := compute.Reserve("invalid", true); err == nil || len(daemon.taken()) != 1 {
		t.Fatal("accepted a malformed enclave")
	}
	if _, err := compute.Reserve(id.String(), true); err != nil {
		t.Fatal(err)
	}
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeReserve, &sidecar.ComputeReserveResult{ReturnedNanoUsd: 18})
	if word, err := compute.Reserve(id.String(), false); err != nil || !strings.Contains(word, `"returned_nano_usd":18`) {
		t.Fatalf("lost a returned reserve: %v", err)
	}
	calls := daemon.taken()
	if len(calls) != 3 || calls[0].method != sidecarControlMethodComputePaygo || calls[0].confirmed || string(calls[0].params) != `{"network":"the paired network"}` {
		t.Fatal("meter was not a single read of the paired network")
	}
	for i, call := range calls[1:] {
		var request struct {
			Network   string     `json:"network"`
			EnclaveId sidecar.Id `json:"enclave_id"`
			On        *bool      `json:"on"`
		}
		if call.method != sidecarControlMethodComputeReserve || !call.confirmed || json.Unmarshal(call.params, &request) != nil ||
			request.Network != "the paired network" || request.EnclaveId != id || request.On == nil || *request.On != (i == 0) {
			t.Fatalf("reserve lost the reviewed call at %d", i)
		}
	}
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeReserve, &sidecar.ComputeReserveResult{Reserve: &sidecar.ComputeReserve{EnclaveId: sidecar.NewId(), Open: true}})
	if word, err := compute.Reserve(id.String(), true); word != "" || err == nil {
		t.Fatal("accepted a different enclave")
	}
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeReserve, &sidecar.ComputeReserveResult{Unfunded: true, NeedNanoUsd: 65})
	if word, err := compute.Reserve(id.String(), true); err != nil || !strings.Contains(word, `"unfunded":true`) {
		t.Fatal("lost unfunded result")
	}
	for _, bad := range []string{`{}`, `null`, `{"returned_nano_usd":0,"returned_nano_usd":1}`, `{"returned_nano_usd":null}`, `{"returned_nano_usd":1,"reserve":null,"unfunded":true}`} {
		testComputeListenerSetReply(daemon, sidecarControlMethodComputeReserve, json.RawMessage(bad))
		if word, err := compute.Reserve(id.String(), false); word != "" || err == nil {
			t.Fatal("presented an unverifiable release")
		}
	}
	for _, method := range []string{sidecarControlMethodComputeReserve, sidecarControlMethodComputePaygo} {
		testComputeListenerSetReply(daemon, method, json.RawMessage(`{"refusal":{"code":"role_required"},"status_token":"private"}`))
	}
	read, readErr := compute.Paygo()
	reserved, reserveErr := compute.Reserve(id.String(), false)
	if readErr != nil || reserveErr != nil || read != `{"refusal":{"code":"role_required"}}` || reserved != read {
		t.Fatal("refusals must be returned as codes only")
	}
}

// A daemon that refuses to read the plans is quoted, and asked once, without a person's confirmation.
func TestSidecarComputeTiersPassesTheDaemonsRefusalOn(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTiers: &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "not_built"}},
	})
	answer, err := newSidecarCompute(&sidecarComputeArgs{remote: daemon}).Tiers()
	if err != nil || answer != `{"refusal":{"code":"not_built"}}` {
		t.Errorf("Tiers answered %s, %v", answer, err)
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodComputeTiers || calls[0].confirmed {
		t.Errorf("the daemon was asked %+v", calls)
	}
}
