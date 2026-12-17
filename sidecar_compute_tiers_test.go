//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"strings"
	"testing"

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
		{buy: true, reason: "sales_closed"},
		{buy: true, open: true, store: "app_store", reason: "manage_in_store"},
		{buy: true, open: true, store: "google_play", reason: "manage_in_store"},
		{buy: true, open: true},
	} {
		tiers := &sidecar.ComputeTiers{SalesOpen: test.open, MayBuy: test.buy, PriceList: json.RawMessage(`{}`)}
		if test.store != "" {
			tiers.Period = &sidecar.ComputePeriod{Market: test.store, Tier: "mini"}
		}
		daemon := newTestComputeDaemon(map[string]any{
			sidecarControlMethodComputeTiers:    tiers,
			sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Url: "https://checkout.example/plan"},
		})
		client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
		url, err := client.Subscribe("pro")
		if test.reason != "" {
			if err == nil || !strings.Contains(err.Error(), test.reason) || len(daemon.taken()) != 1 {
				t.Fatalf("incorrect purchase decision %+v %v", test, err)
			}
		} else if err != nil || url != "https://checkout.example/plan" {
			t.Fatalf("checkout %q %v", url, err)
		}
	}
}

// TIER-13. The person's request uses the fixed action only. A budget or a
// local model never even asks for a price list.
func TestSidecarComputePlanSheetAndRequest(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTiers:   &sidecar.ComputeTiers{NetworkPlan: "team", PriceList: json.RawMessage(`{}`)},
		sidecarControlMethodComputeRequest: &struct{}{},
		sidecarControlMethodComputeInvoice: &sidecar.ComputeInvoice{Asset: "btc", Address: "example", Amount: "0.01"},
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
