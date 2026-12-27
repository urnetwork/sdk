//go:build !ios_extension && !sidecar_http && !js

// Check the native billing adapters as an SDK consumer, including replies from older daemons.
package sdk_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/internal/computecompat"
	"github.com/urnetwork/sidecar"
)

// The native compatibility API accepts only a reader. This fixture has
// no payment, subscription or renewal methods.
type testLegacyComputeMember struct {
	catalog     *sidecar.ComputeTiers
	balance     string
	reads       int
	unavailable bool
}

// Count failed reads too, so a refusal cannot mask a retry.
func (self *testLegacyComputeMember) Tiers() (string, error) {
	self.reads++
	if self.unavailable {
		return "", errors.New("session unavailable")
	}
	b, err := json.Marshal(self.catalog)
	return string(b), err
}

// Return the exact balance payload chosen by the case.
func (self *testLegacyComputeMember) Balance() (string, error) {
	self.reads++
	return self.balance, nil
}

// Begin with the current store products and both old renewal modes disabled.
func newTestLegacyComputeMember() *testLegacyComputeMember {
	tiers := &sidecar.ComputeTiers{
		NetworkPlan: "community", MayBuy: true, SalesOpen: true, CreditOpen: true, Paygo: &sidecar.ComputePaygo{State: "off"},
		PriceList: json.RawMessage(`{"credits":{"step_nano_usd":5000000000,"card_min_nano_usd":5000000000,"card_max_nano_usd":50000000000}}`),
		Plans:     []*sidecar.ComputePlan{{Plan: "community"}, {Plan: "network_pro"}},
	}
	for _, p := range sidecar.ComputeStoreProducts(nil) {
		tiers.Plans = append(tiers.Plans, &sidecar.ComputePlan{Plan: p.Tier.String(), Tier: p.Tier.String(),
			AppStoreProductId: p.ProductId, PlayProductId: p.ProductId, MonthNanoUsd: p.PriceNanoUsd, ComputeCredits: p.ComputeCredits})
	}
	tiers.Plans = append(tiers.Plans, &sidecar.ComputePlan{Plan: "team"})
	return &testLegacyComputeMember{catalog: tiers, balance: `{"may_buy":true,"auto_renew":{"monthly":{"on":false},"threshold":{"on":false}}}`}
}

// Decode the compatibility wire through the original Go schema.
type testLegacyComputePackList struct {
	Market    string                 `json:"market"`
	MayBuy    bool                   `json:"may_buy"`
	SalesOpen bool                   `json:"sales_open"`
	Packs     []*sidecar.ComputePack `json:"packs"`
}

// Check the legacy menu against live product definitions and both purchase gates.
func TestLegacyComputePacksMatchCurrentStoreAndMember(t *testing.T) {
	for _, market := range []string{"app_store", "google_play", "stripe"} {
		reader := newTestLegacyComputeMember()
		raw, err := computecompat.Packs(reader, market)
		list := &testLegacyComputePackList{}
		if err != nil || json.Unmarshal([]byte(raw), list) != nil || list.Market != market || !list.MayBuy || !list.SalesOpen || reader.reads != 1 {
			t.Fatalf("%s returned %s, %v", market, raw, err)
		}
		var monthly, once int
		for _, pack := range list.Packs {
			if pack.Market.String() != market {
				t.Fatalf("wrong market %+v", pack)
			}
			if pack.Monthly {
				monthly++
				if !pack.IncludesPro || pack.ProductId != sidecar.ComputeStoreProductId(pack.Tier) || pack.PriceNanoUsd <= 0 || pack.Tier.String() == "" {
					t.Fatalf("bad tier %+v", pack)
				}
			} else {
				once++
				if pack.Credits != sidecar.DefaultComputeClientSettings().StripePackCredits[once-1] {
					t.Fatalf("unexpected legacy menu amount %d", pack.Credits)
				}
				if market != "stripe" || pack.Credits < 5 || pack.Credits > 50 || pack.Credits%5 != 0 {
					t.Fatalf("bad pack %+v", pack)
				}
			}
		}
		if monthly != 3 || market == "stripe" && once != 3 {
			t.Fatalf("%s saw %d monthly and %d one-time", market, monthly, once)
		}
	}
	for _, gate := range []struct {
		mayBuy    bool
		salesOpen bool
	}{
		{mayBuy: false, salesOpen: true},
		{mayBuy: true, salesOpen: false},
		{mayBuy: false, salesOpen: false},
	} {
		reader := newTestLegacyComputeMember()
		reader.catalog.MayBuy = gate.mayBuy
		reader.catalog.SalesOpen, reader.catalog.CreditOpen = gate.salesOpen, gate.salesOpen
		raw, err := computecompat.Packs(reader, "stripe")
		list := &testLegacyComputePackList{}
		if err != nil || json.Unmarshal([]byte(raw), list) != nil || list.Packs == nil || len(list.Packs) != 0 ||
			list.Market != "stripe" || list.MayBuy != gate.mayBuy || list.SalesOpen != gate.salesOpen || reader.reads != 1 {
			t.Fatalf("closed purchase gate %+v returned %s, %v", gate, raw, err)
		}
	}
	// credits without the plans, and the plans without credits
	for _, creditOpen := range []bool{true, false} {
		reader := newTestLegacyComputeMember()
		reader.catalog.SalesOpen, reader.catalog.CreditOpen = !creditOpen, creditOpen
		raw, err := computecompat.Packs(reader, "stripe")
		list := &testLegacyComputePackList{}
		if err != nil || json.Unmarshal([]byte(raw), list) != nil || !list.SalesOpen || len(list.Packs) != 3 {
			t.Fatalf("credits on sale %t: %s, %v", creditOpen, raw, err)
		}
		for _, pack := range list.Packs {
			if pack.Monthly == creditOpen {
				t.Fatalf("credits on sale %t, and the menu has %+v", creditOpen, pack)
			}
		}
	}
}

// An earlier daemon can accept both obsolete product and renewal
// requests. The native adapters must fail when it offers no Tiers.
func TestPacksHiddenWhenSalesClosedOrMayNotBuy(t *testing.T) {
	for _, mayBuy := range []bool{false, true} {
		for _, salesOpen := range []bool{false, true} {
			client, verify := sdk.NewLegacyComputeForTest(t, mayBuy, salesOpen)
			for _, market := range []string{"stripe", "google_play", "app_store", "bitcoin"} {
				if body, err := computecompat.Packs(client, market); err == nil || body != "" {
					t.Fatal("used legacy products")
				}
			}
			for _, change := range []string{`{"mode":"threshold","on":true}`, `{"mode":"monthly","on":true}`,
				`{"mode":"monthly","on":false}`, `{"mode":"threshold","on":false}`,
				`{}`, `{"mode":"weekly"}`, `{"mode":`, `{"mode":"monthly","on":false,"on":true}`} {
				if computecompat.AlreadyOff(client, change) == nil {
					t.Fatal("unverifiable renewal")
				}
			}
			verify()
		}
	}
}

// The daemon still returns its typed refusal. The old C product list
// fails closed when it cannot establish the current member's rights.
func TestLegacyComputePacksRespectDaemonRefusal(t *testing.T) {
	client, tierReads := sdk.NewRefusingComputeForTest(t)
	if raw, err := computecompat.Packs(client, "bitcoin"); err == nil || raw != "" || tierReads() != 0 {
		t.Fatalf("unsupported market returned %s, %v", raw, err)
	}
	if raw, err := client.Tiers(); err != nil || raw != `{"refusal":{"code":"not_built"}}` {
		t.Fatalf("refused tier read returned %s, %v", raw, err)
	}
	if raw, err := computecompat.Packs(client, "app_store"); err == nil || raw != "" {
		t.Fatalf("refused member received products %s, %v", raw, err)
	}
	if reads := tierReads(); reads != 2 {
		t.Fatalf("expected exactly two member reads, got %d", reads)
	}
}

// Unknown markets, mismatched product IDs and incomplete membership must fail.
func TestLegacyComputePacksRejectPartialOrMisboundProducts(t *testing.T) {
	reader := newTestLegacyComputeMember()
	if _, err := computecompat.Packs(reader, "crypto"); err == nil || reader.reads != 0 {
		t.Fatal("unsupported market read current products")
	}
	reader.catalog.Plans[2].PlayProductId = "other"
	if _, err := computecompat.Packs(reader, "google_play"); err == nil {
		t.Fatal("wrong store id")
	}
	reader.catalog.NetworkPlan = ""
	if _, err := computecompat.Packs(reader, "stripe"); err == nil {
		t.Fatal("public response")
	}
}

// Accept only an explicit shutdown with both renewal modes verified inactive.
func TestLegacyComputeAlreadyOffOnlyConfirmsVerifiedState(t *testing.T) {
	for _, request := range []string{`{"mode":"monthly","on":false}`, `{"on":false,"mode":"threshold"}`} {
		reader := newTestLegacyComputeMember()
		if err := computecompat.AlreadyOff(reader, request); err != nil || reader.reads != 2 {
			t.Fatalf("could not confirm %s: %v", request, err)
		}
		reader.balance = `{"may_buy":true,"auto_renew":{"monthly":{"on":true},"threshold":{"on":true}}}`
		if err := computecompat.AlreadyOff(reader, request); err == nil {
			t.Fatal("active mode")
		}
		for _, invalid := range []string{"", `{}`, `{"may_buy":true,"auto_renew":{"monthly":{},"threshold":{}}}`, `{"may_buy":false,"auto_renew":{"monthly":{"on":false},"threshold":{"on":false}}}`} {
			reader.balance = invalid
			if err := computecompat.AlreadyOff(reader, request); err == nil {
				t.Fatalf("unverified status %s", invalid)
			}
		}
		reader = newTestLegacyComputeMember()
		reader.catalog.Paygo.State = "on"
		reader.catalog.Period = &sidecar.ComputePeriod{Tier: "pro", State: "active"}
		if err := computecompat.AlreadyOff(reader, request); err == nil {
			t.Fatal("replacement mode active")
		}
		reader = newTestLegacyComputeMember()
		reader.unavailable = true
		if err := computecompat.AlreadyOff(reader, request); err == nil {
			t.Fatal("missing current member")
		}
	}
}
