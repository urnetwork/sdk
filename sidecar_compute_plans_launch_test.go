//go:build !ios_extension && !js

package sdk

// T67 over machines that are not real. No start leaves these tests. The rules
// are ported from Android's ComputeMachineTest, ComputeConnectedTest and
// ComputeEnclaveReviewTest, which this replaces.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func testComputeSeller(provider string, shape string, hourNanoUsd int64) sidecarComputeSeller {
	return sidecarComputeSeller{shape: shape, provider: provider, hourNanoUsd: hourNanoUsd, reserveNanoUsd: hourNanoUsd * 720}
}

var (
	testComputeMachineA = sidecarComputeMachine{shape: "cpu-1", provider: "tee-a", hourNanoUsd: 6_000_000, label: "AP", regionClaim: "Finland"}
	testComputeSellerA  = testComputeSeller("tee-a", "cpu-1", 6_000_000)
)

// A seller's 30 days are 720 of its hours. An average month never stands in for
// them, and what does not fit a price is not offered.
func TestSidecarComputeSellerMustQuoteTheThirtyDays(t *testing.T) {
	market := &sidecarComputeEnclaveMarket{sellers: []sidecarComputeSeller{
		{shape: "cpu-1", provider: "second", hourNanoUsd: 7_000_000, reserveNanoUsd: 5_040_000_000},
		{shape: "cpu-1", provider: "first", hourNanoUsd: 6_000_000, reserveNanoUsd: 4_320_000_000},
		{shape: "cpu-1", provider: "stale", hourNanoUsd: 6_000_000, reserveNanoUsd: 4_320_000_001},
		{shape: "cpu-1", provider: "average", hourNanoUsd: 6_000_000, reserveNanoUsd: 4_380_000_000},
		{shape: "cpu-1", provider: "overflow", hourNanoUsd: math.MaxInt64, reserveNanoUsd: 1},
		{shape: "cpu-1", provider: " ", hourNanoUsd: 1, reserveNanoUsd: 720},
		{shape: "cpu-2", provider: "different", hourNanoUsd: 1, reserveNanoUsd: 720},
	}}
	providers := []string{}
	for _, seller := range market.sellersOf("cpu-1") {
		providers = append(providers, seller.provider)
	}
	connect.AssertEqual(t, providers, []string{"first", "second"})
}

// The cheapest first, and a tie in the listing's own order.
func TestSidecarComputeOffersFollowTheirPrice(t *testing.T) {
	high, tie := testComputeMachineA, testComputeMachineA
	high.provider, high.hourNanoUsd = "high", 7_000_000
	tie.provider = "tee-b"
	market := &sidecarComputeEnclaveMarket{
		sellers:  []sidecarComputeSeller{testComputeSellerA, testComputeSeller("high", "cpu-1", 7_000_000), testComputeSeller("tee-b", "cpu-1", 6_000_000)},
		machines: []sidecarComputeMachine{high, tie, testComputeMachineA},
	}
	providers := []string{}
	for _, offer := range market.offers("cpu-1", nil) {
		providers = append(providers, offer.seller.provider)
	}
	connect.AssertEqual(t, providers, []string{"tee-b", "tee-a", "high"})
}

// A listing row that is unpriced, named twice, priced otherwise by its seller,
// or that can't say who holds it, is no offer.
func TestSidecarComputeConflictingSellerIsNoOffer(t *testing.T) {
	with := func(change func(machine *sidecarComputeMachine)) []sidecarComputeMachine {
		machine := testComputeMachineA
		change(&machine)
		return []sidecarComputeMachine{machine}
	}
	for i, machines := range [][]sidecarComputeMachine{
		nil,
		{testComputeMachineA, testComputeMachineA},
		with(func(machine *sidecarComputeMachine) { machine.hourNanoUsd = 0 }),
		with(func(machine *sidecarComputeMachine) { machine.hourNanoUsd = 1 }),
		with(func(machine *sidecarComputeMachine) { machine.label = "" }),
		with(func(machine *sidecarComputeMachine) { machine.regionClaim = "Finland\nA2" }),
		with(func(machine *sidecarComputeMachine) { machine.regionClaim = "custodian: cloud" }),
		with(func(machine *sidecarComputeMachine) { machine.regionClaim = "Finland\u202e" }),
		with(func(machine *sidecarComputeMachine) { machine.provider = "cathedral" }),
	} {
		market := &sidecarComputeEnclaveMarket{sellers: []sidecarComputeSeller{testComputeSellerA}, machines: machines}
		if offers := market.offers("cpu-1", nil); 0 < len(offers) {
			t.Errorf("case %d offers %+v", i, offers)
		}
	}
	twice := &sidecarComputeEnclaveMarket{
		sellers: []sidecarComputeSeller{testComputeSellerA, testComputeSellerA}, machines: []sidecarComputeMachine{testComputeMachineA},
	}
	connect.AssertEqual(t, len(twice.offers("cpu-1", nil)), 0)
}

const testComputeCloudRow = `{"cloud":"gcp","region_claim":"us-central1","shape_id":"cpu-2","label":"A1","holder":"Google Cloud",` +
	`"disclosure":"Your devices check everything it boots","hour_nano_usd":8500000}`

// A connected cloud's price stands among the sellers and can never be chosen.
func TestSidecarComputeCloudPriceIsOnlyCompared(t *testing.T) {
	clouds := sidecarComputeCloudOffersFor(sidecarComputeCloudOffersOf([]byte("["+testComputeCloudRow+"]")), "cpu-2")
	connect.AssertEqual(t, len(clouds), 1)
	machine := testComputeMachineA
	machine.shape = "cpu-2"
	market := &sidecarComputeEnclaveMarket{
		sellers: []sidecarComputeSeller{testComputeSeller("tee-a", "cpu-2", 6_000_000)}, machines: []sidecarComputeMachine{machine}, clouds: clouds,
	}
	offers := market.offers("cpu-2", nil)
	connect.AssertEqual(t, len(offers), 2)
	connect.AssertEqual(t, offers[0].cloud == nil, true)
	connect.AssertEqual(t, offers[1].hourNanoUsd(), int64(8_500_000))
	connect.AssertEqual(t, offers[1].cloud.holderLine("cpu-2"), SidecarComputeCloudChecked)
	choice := &sidecarComputeLaunchChoice{name: "a", role: sidecarComputeRoleTask, offer: offers[1]}
	_, stands := choice.spec(market)
	connect.AssertEqual(t, stands, false)
	clouds[0].hourNanoUsd = 5_000_000
	connect.AssertEqual(t, market.offers("cpu-2", nil)[0].cloud != nil, true)
	connect.AssertEqual(t, len(market.offers("cpu-4", nil)), 0)
}

func TestSidecarComputeCloudRowThatCantBeSaidIsNotShown(t *testing.T) {
	row := testComputeCloudRow
	for i, text := range []string{
		"", "{}", "[null]", "[" + row + "," + row + "]",
		"[" + strings.Replace(row, "{", `{"project":"other",`, 1) + "]",
		"[" + strings.Replace(row, "Google Cloud", "other", 1) + "]",
		"[" + strings.Replace(row, "A1", "AP", 1) + "]",
		"[" + strings.Replace(row, "8500000", "0", 1) + "]",
		"[" + strings.Replace(row, "8500000", fmt.Sprint(int64(math.MaxInt64)), 1) + "]",
		"[" + strings.Replace(row, "8500000", fmt.Sprint(uint64(math.MaxUint64)), 1) + "]",
		"[" + strings.Replace(row, "us-central1", "us/central", 1) + "]",
		"[" + strings.Replace(row, "cpu-2", "cpu-8", 1) + "]",
		"[" + strings.Replace(row, "everything", "nothing", 1) + "]",
	} {
		if offers := sidecarComputeCloudOffersFor(sidecarComputeCloudOffersOf([]byte(text)), "cpu-2"); 0 < len(offers) {
			t.Errorf("case %d shows %+v", i, offers)
		}
	}
}

// The terms of a new indexer with its month, from the holder that is named.
func testComputeIndexerTerms() *sidecarComputeLaunchTerms {
	return &sidecarComputeLaunchTerms{
		enclaveId: "enclave-a", name: "mail-indexer", incarnation: 1, shape: "cpu-1", role: "indexer", provider: "cathedral", egress: "auto",
		hourNanoUsd: 6_000_000, reserveMonth: true, reserveNanoUsd: 4_320_000_000, disclosureVersion: 2,
	}
}

func testComputeIndexerChoice() (*sidecarComputeEnclaveMarket, *sidecarComputeLaunchChoice) {
	market := &sidecarComputeEnclaveMarket{
		sellers:  []sidecarComputeSeller{testComputeSeller("cathedral", "cpu-1", 6_000_000)},
		machines: []sidecarComputeMachine{{shape: "cpu-1", provider: "cathedral", hourNanoUsd: 6_000_000}},
	}
	return market, &sidecarComputeLaunchChoice{
		name: "mail-indexer", role: sidecarComputeRoleIndexer, indexerShape: "cpu-1", reserve: true, offer: market.offers("cpu-1", nil)[0],
	}
}

// What is asked of the device is the choice, and its answer must be the choice to
// the last figure.
func TestSidecarComputeChangedTermsNeverReachAConfirmation(t *testing.T) {
	market, choice := testComputeIndexerChoice()
	spec, stands := choice.spec(market)
	connect.AssertEqual(t, stands, true)
	connect.AssertEqual(t, spec, sidecarComputeLaunchSpec{name: "mail-indexer", reserve: true, shape: "cpu-1", provider: "cathedral", role: "indexer"})
	connect.AssertEqual(t, choice.matches(testComputeIndexerTerms()), true)
	connect.AssertEqual(t, choice.matches(nil), false)
	for i, change := range []func(terms *sidecarComputeLaunchTerms){
		func(terms *sidecarComputeLaunchTerms) { terms.provider = "other" },
		func(terms *sidecarComputeLaunchTerms) { terms.hourNanoUsd += 1 },
		func(terms *sidecarComputeLaunchTerms) { terms.reserveNanoUsd += 1 },
		func(terms *sidecarComputeLaunchTerms) { terms.shape = "cpu-2" },
		func(terms *sidecarComputeLaunchTerms) { terms.reserveMonth = false },
		func(terms *sidecarComputeLaunchTerms) { terms.disclosureVersion = 1 },
		func(terms *sidecarComputeLaunchTerms) { terms.label = "AP" },
		func(terms *sidecarComputeLaunchTerms) { terms.role = "agents" },
		func(terms *sidecarComputeLaunchTerms) { terms.name = "other" },
		func(terms *sidecarComputeLaunchTerms) { terms.enclaveId = "" },
		func(terms *sidecarComputeLaunchTerms) { terms.incarnation = 2 },
		func(terms *sidecarComputeLaunchTerms) { terms.keeper = true },
		func(terms *sidecarComputeLaunchTerms) { terms.egress = "open" },
		func(terms *sidecarComputeLaunchTerms) { terms.regionClaim = "Norway" },
	} {
		terms := testComputeIndexerTerms()
		change(terms)
		if choice.matches(terms) {
			t.Errorf("case %d is shown to confirm", i)
		}
	}

	// the listing or the price moved, or the mail needs another shape
	moved := *market
	moved.machines = []sidecarComputeMachine{{shape: "cpu-1", provider: "cathedral", hourNanoUsd: 6_000_000, regionClaim: "Norway"}}
	_, stands = choice.spec(&moved)
	connect.AssertEqual(t, stands, false)
	moved = *market
	moved.sellers = []sidecarComputeSeller{testComputeSeller("cathedral", "cpu-1", 7_000_000)}
	_, stands = choice.spec(&moved)
	connect.AssertEqual(t, stands, false)
	for _, shape := range []string{"", "cpu-2s"} {
		other := *choice
		other.indexerShape = shape
		_, stands = other.spec(market)
		connect.AssertEqual(t, stands, false)
	}
	for _, name := range []string{"", "mail\nindexer", "mail\u202eindexer"} {
		other := *choice
		other.name = name
		_, stands = other.spec(market)
		connect.AssertEqual(t, stands, false)
	}
}

// A saved enclave goes back to its own seller and settings: only its id and the
// month are asked, and only one that is stopped can be.
func TestSidecarComputeRestartKeepsItsSavedTerms(t *testing.T) {
	market, _ := testComputeIndexerChoice()
	restart := sidecarComputeEnclave{
		enclaveId: "enclave-a", name: "mail-indexer", state: "stopped", incarnation: 1, role: "indexer", shape: "cpu-1", provider: "cathedral", keeper: true,
	}
	choice := &sidecarComputeLaunchChoice{
		name: restart.name, role: sidecarComputeRoleIndexer, offer: market.offers("cpu-1", &restart)[0], restart: &restart,
	}
	spec, stands := choice.spec(market)
	connect.AssertEqual(t, stands, true)
	connect.AssertEqual(t, spec, sidecarComputeLaunchSpec{name: "mail-indexer", startId: "enclave-a"})
	terms := testComputeIndexerTerms()
	terms.incarnation, terms.keeper, terms.reserveMonth, terms.reserveNanoUsd = 2, true, false, 0
	connect.AssertEqual(t, choice.matches(terms), true)
	terms.incarnation = 1
	connect.AssertEqual(t, choice.matches(terms), false)
	for _, change := range []func(enclave *sidecarComputeEnclave){
		func(enclave *sidecarComputeEnclave) { enclave.state = "running" },
		func(enclave *sidecarComputeEnclave) { enclave.state = "unavailable" },
		func(enclave *sidecarComputeEnclave) { enclave.incarnation = math.MaxInt64 },
		func(enclave *sidecarComputeEnclave) { enclave.provider = "other" },
		func(enclave *sidecarComputeEnclave) { enclave.role = "agents" },
	} {
		changed := restart
		change(&changed)
		other := *choice
		other.restart = &changed
		_, stands := other.spec(market)
		connect.AssertEqual(t, stands, false)
	}
}

func TestSidecarComputeReservedMonthIsTheRunningEnclavesOwn(t *testing.T) {
	enclave := sidecarComputeEnclave{enclaveId: "a", name: "mail-indexer", state: "running", incarnation: 2, role: "indexer"}
	month := sidecarComputeReserve{enclaveId: "a", endMillis: 1_798_156_800_000, leftNanoUsd: 4_320_000_000, open: true}
	other, closed := month, month
	other.enclaveId = "b"
	closed.open = false
	connect.AssertEqual(t, *enclave.reservedMonth([]sidecarComputeReserve{other, closed, month}), month)
	connect.AssertEqual(t, enclave.reservedMonth([]sidecarComputeReserve{other, closed}) == nil, true)
	connect.AssertEqual(t, enclave.reservedMonth([]sidecarComputeReserve{month, month}) == nil, true)
	for _, enclaveState := range []string{"stopped", "unavailable"} {
		still := enclave
		still.state = enclaveState
		connect.AssertEqual(t, still.reservedMonth([]sidecarComputeReserve{month}) == nil, true)
	}
}

// The controller's part: a source whose device answers what is asked.
func testComputeEnclaveSource() *testComputePlansSource {
	catalog := testComputeCatalog()
	catalog.sellers = []sidecarComputeSeller{testComputeSellerA, testComputeSeller("tee-b", "cpu-1", 8_000_000)}
	catalog.shapeMonths = []sidecarComputeShapeMonth{{shape: "cpu-1", monthNanoUsd: 4_380_000_000}}
	source := newTestComputePlansSource(catalog)
	second := testComputeMachineA
	second.provider, second.hourNanoUsd = "tee-b", 8_000_000
	source.machineRows = []sidecarComputeMachine{testComputeMachineA, second}
	source.amounts = &sidecarComputeAmounts{availableNanoUsd: 50_000_000_000}
	return source
}

func (self *testComputePlansSource) enclaves(ctx context.Context) ([]sidecarComputeEnclave, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["enclaves"] += 1
	return self.enclaveRows, nil
}

func (self *testComputePlansSource) indexerShape(ctx context.Context) (string, error) {
	self.count("shape")
	return "cpu-1", nil
}

func (self *testComputePlansSource) machines(ctx context.Context) ([]sidecarComputeMachine, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.machinesErr != nil {
		return nil, self.machinesErr
	}
	return self.machineRows, nil
}

func (self *testComputePlansSource) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["clouds"] += 1
	return self.cloudRows
}

func (self *testComputePlansSource) cloudsWait() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.cloudsAskOnly
}

func (self *testComputePlansSource) launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["plan"] += 1
	terms := &sidecarComputeLaunchTerms{
		enclaveId: "enclave-a", name: spec.name, incarnation: 1, shape: spec.shape, role: spec.role, provider: spec.provider,
		label: "AP", regionClaim: "Finland", egress: "auto", hourNanoUsd: 6_000_000, reserveMonth: spec.reserve, disclosureVersion: 3,
		needsDisclosure: self.disclosed,
	}
	if spec.reserve {
		terms.reserveNanoUsd = 4_320_000_000
	}
	return &sidecarComputeLaunchPlan{terms: terms, origin: self.counts["plan"]}, nil
}

func (self *testComputePlansSource) launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["launch"] += 1
	self.launched = plan.origin
	if self.launchState != "" {
		self.enclaveRows = append(self.enclaveRows, sidecarComputeEnclave{
			enclaveId: plan.terms.enclaveId, name: plan.terms.name, state: self.launchState, incarnation: plan.terms.incarnation, role: plan.terms.role,
		})
	}
	return self.launchErr
}

func (self *testComputePlansHolder) openTask() {
	self.t.Helper()
	self.vc.OpenEnclave(SidecarComputeSheetTask)
	self.vc.SetEnclaveName("studio")
	self.await("the sellers", func(snapshot *SidecarComputePlansSnapshot) bool { return 0 < snapshot.Sellers.Len() })
}

// No seller is chosen for the person, not even the only one, and the button says
// that this is what it waits for.
func TestSidecarComputeNoSellerIsPreselected(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, sellerCount := range []int{1, 2} {
			source := testComputeEnclaveSource()
			source.catalog.sellers = source.catalog.sellers[:sellerCount]
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.openTask()
			snapshot := holder.vc.GetSnapshot()
			connect.AssertEqual(t, snapshot.Sellers.Len(), sellerCount)
			connect.AssertEqual(t, snapshot.Launch.Provider, "")
			connect.AssertEqual(t, snapshot.Launch.Reserve, false)
			connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonOff)
			connect.AssertEqual(t, snapshot.Button.Reason, SidecarComputeReasonChooseSeller)
			for _, row := range snapshot.Sellers.getAll() {
				connect.AssertEqual(t, row.Chosen, false)
				connect.AssertEqual(t, row.ProviderName, sidecarModelProviderName(row.Provider))
			}
			if sellerCount == 2 {
				connect.AssertEqual(t, snapshot.Sellers.Get(1).MoreNanoUsd, int64(1_440_000_000))
			}
		}
	})
}

// Choose, review the device's own terms, start once: with the very answer that
// was reviewed.
func TestSidecarComputeStartIsWhatWasReviewed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		snapshot := holder.await("the terms", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Launch.Terms != nil })
		connect.AssertEqual(t, snapshot.Launch.Terms.Name, "studio")
		connect.AssertEqual(t, []string{snapshot.Launch.ProviderName, snapshot.Launch.Terms.ProviderName}, []string{"tee-a", "tee-a"})
		offerId := holder.ready(SidecarComputeActStart).Button.OfferId
		holder.vc.Proceed(offerId)
		holder.vc.Proceed(offerId)
		holder.await("started", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Launch.State == SidecarComputeLaunchStarted
		})
		connect.AssertEqual(t, source.counted("launch"), 1)
		connect.AssertEqual(t, source.launched, any(1))
	})
}

// The text of a policy from before the page of the privacy tiers has nobody to ask
// any more: its enclave isn't started, and nothing waits for a page.
func TestSidecarComputeTextThatNoPageStandsFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.disclosed = true
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		snapshot := holder.await("the refusal", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Launch.ErrorId != "" })
		connect.AssertEqual(t, []any{snapshot.Launch.ErrorId, snapshot.Launch.NeedsTiers, snapshot.Launch.Terms == nil}, []any{SidecarComputeErrorFailed, false, true})
		connect.AssertEqual(t, source.counted("launch"), 0)
	})
}

// A changed choice takes the review back, so nothing else is started with it.
func TestSidecarComputeChangedChoiceTakesTheReviewBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, testComputeEnclaveSource())
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		offerId := holder.ready(SidecarComputeActStart).Button.OfferId
		holder.vc.SetReserve(true)
		holder.vc.Proceed(offerId)
		holder.settle()
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Launch.State, SidecarComputeLaunchChoosing)
		connect.AssertEqual(t, snapshot.Launch.ErrorId, SidecarComputeErrorTermsChanged)
		connect.AssertEqual(t, snapshot.Launch.Terms, (*SidecarComputeLaunchTerms)(nil))
		connect.AssertEqual(t, holder.source.counted("launch"), 0)
	})
}

// After a lost answer the enclaves are read. One that is there or on its way is
// started, one that failed says so, and any other stays unknown. None is started a
// second time.
func TestSidecarComputeLostStartIsNeverSentAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for state, errorId := range map[string]string{
			"requested": "", "creating": "", "attesting": "", "provisioned": "", "joining": "", "running": "",
			"failed": SidecarComputeErrorFailed,
			"":       SidecarComputeErrorUnanswered, "stopping": SidecarComputeErrorUnanswered, "stopped": SidecarComputeErrorUnanswered,
			"deleting": SidecarComputeErrorUnanswered, "deleted": SidecarComputeErrorUnanswered, "unspecified": SidecarComputeErrorUnanswered,
			"refused": SidecarComputeErrorUnanswered, "unavailable": SidecarComputeErrorUnanswered, "synthetic": SidecarComputeErrorUnanswered,
		} {
			source := testComputeEnclaveSource()
			source.launchErr = errors.New("connection reset")
			source.launchState = state
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.openTask()
			holder.vc.ChooseSeller("tee-a")
			holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
			holder.vc.Proceed(holder.ready(SidecarComputeActStart).Button.OfferId)
			snapshot := holder.await("the answer to "+state, func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.Launch.State == SidecarComputeLaunchStarted || snapshot.Launch.ErrorId != SidecarComputeErrorNone
			})
			connect.AssertEqual(t, snapshot.Launch.ErrorId, errorId)
			connect.AssertEqual(t, snapshot.Launch.State == SidecarComputeLaunchStarted, errorId == "")
			if errorId != "" {
				// the next press reads the terms anew first
				connect.AssertEqual(t, snapshot.Button.Act, SidecarComputeActReview)
				connect.AssertEqual(t, snapshot.Launch.Name, "studio")
			}
			connect.AssertEqual(t, source.counted("launch"), 1)
		}
	})
}

// A balance that can't hold the month opens what pays for it, and the choice is
// there again after the payment. One that can't be read stops nothing.
func TestSidecarComputeReservePaysAndComesBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.amounts = &sidecarComputeAmounts{availableNanoUsd: 4_319_999_999}
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			source.set(func(source *testComputePlansSource) {
				source.catalog = source.catalog.testPaid(plan, "stripe")
				source.amounts = nil
			})
			return &sidecarComputePage{url: "https://checkout.example/" + plan}, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.SetReserve(true)
		holder.settle()
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		snapshot := holder.await("the plans", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Sheet == SidecarComputeSheetPlans })
		connect.AssertEqual(t, source.counted("plan"), 0)
		holder.vc.Proceed(snapshot.Button.OfferId)
		holder.purchase(SidecarComputePurchaseBrowser)
		holder.vc.Refresh()
		holder.purchase(SidecarComputePurchaseDone)
		holder.vc.Dismiss()
		snapshot = holder.await("the enclave again", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Sheet == SidecarComputeSheetTask && snapshot.Button.Act == SidecarComputeActReview && snapshot.Button.State == SidecarComputeButtonReady
		})
		connect.AssertEqual(t, snapshot.Launch.Name, "studio")
		connect.AssertEqual(t, snapshot.Launch.Provider, "tee-a")
		holder.vc.Proceed(snapshot.Button.OfferId)
		connect.AssertEqual(t, holder.ready(SidecarComputeActStart).Button.NanoUsd, int64(4_320_000_000))
	})
}

// A member who may not buy asks for the enclave they were about to start by its
// name. The request itself has the action alone.
func TestSidecarComputeRequestNamesTheEnclave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.catalog = source.catalog.testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false })
		source.amounts = &sidecarComputeAmounts{}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.SetReserve(true)
		holder.settle()
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		snapshot := holder.ready(SidecarComputeActRequest)
		connect.AssertEqual(t, []string{snapshot.Sheet, snapshot.Action, snapshot.RequestName}, []string{SidecarComputeSheetRequest, "enclave", "studio"})
		holder.vc.Proceed("")
		holder.await("sent", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.RequestState == SidecarComputeRequestSent
		})
		connect.AssertEqual(t, source.counted("request:enclave"), 1)

		// one that no enclave led to has no name
		holder.vc.Dismiss()
		holder.vc.Open(SidecarComputeSheetNone, "model")
		snapshot = holder.await("a request", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Sheet == SidecarComputeSheetRequest && snapshot.Action == "model"
		})
		connect.AssertEqual(t, snapshot.RequestName, "")
	})
}

// An indexer that is there already goes on where it was, with nothing more read.
// Its month is set aside unless the person says no.
func TestSidecarComputeSavedIndexerGoesOnWhereItWas(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.enclaveRows = []sidecarComputeEnclave{
			{enclaveId: "enclave-b", name: "old-indexer", state: "stopped", incarnation: 3, role: "indexer", shape: "cpu-1", provider: "tee-a"},
			{enclaveId: "enclave-c", name: "studio", state: "stopped", incarnation: 1, role: "agents", shape: "cpu-1", provider: "tee-a"},
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.OpenEnclave(SidecarComputeSheetIndexer)
		snapshot := holder.ready(SidecarComputeActReview)
		connect.AssertEqual(t, snapshot.Enclaves.Len(), 1)
		connect.AssertEqual(t, snapshot.Launch.RestartId, "enclave-b")
		connect.AssertEqual(t, snapshot.Launch.Provider, "tee-a")
		connect.AssertEqual(t, snapshot.Launch.Reserve, true)
		connect.AssertEqual(t, source.counted("shape"), 0)

		holder.vc.ChooseEnclave("")
		snapshot = holder.await("a new indexer", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Launch.RestartId == "" && snapshot.Button.Reason == SidecarComputeReasonChooseSeller
		})
		connect.AssertEqual(t, snapshot.Launch.Name, "mail-indexer")
		connect.AssertEqual(t, snapshot.Launch.Provider, "")
	})
}

// The person's clouds are compared once for each tap that asks (Start an enclave, Refresh), and never where the sheet
// comes back or starts by itself. An app with its own core compares them at every read.
func TestSidecarComputeCloudsAreComparedForATapAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, askOnly := range []bool{true, false} {
			source := testComputeEnclaveSource()
			source.cloudsAskOnly = askOnly
			source.cloudRows = []sidecarComputeCloudOffer{{
				cloud: SidecarCloudGoogle, regionClaim: "us-central1", shape: "cpu-1", label: "A1", holder: "Google Cloud",
				disclosure: "Your devices check everything it boots", hourNanoUsd: 9_000_000,
			}}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			check := func(what string, asked bool, compared int) {
				t.Helper()
				sidecarViewSettle()
				snapshot := holder.vc.GetSnapshot()
				shown := asked || !askOnly
				sellers := 2
				if shown {
					sellers = 3
				}
				if snapshot.Launch == nil || snapshot.Sellers.Len() != sellers || snapshot.Launch.CloudsWait == shown {
					t.Fatalf("%s, ask only %v: %d rows, %+v", what, askOnly, snapshot.Sellers.Len(), snapshot.Launch)
				}
				if count := source.counted("clouds"); askOnly && count != compared {
					t.Fatalf("%s: compared %d times, want %d", what, count, compared)
				}
			}
			holder.openTask()
			check("a tap on Start an enclave", true, 1)
			// the page comes back
			holder.vc.Stop()
			holder.vc.Start()
			check("a start by itself", false, 1)
			holder.vc.Refresh()
			check("Refresh", true, 2)
			// as after a payment for the month
			holder.vc.do(func() { holder.vc.openEnclave(SidecarComputeSheetTask, false) })
			check("a sheet that came back", false, 2)
		}
	})
}

// A network that keeps its own log is rented no cloud computer of ours: the sheet says so in the place of the sellers and
// on its button, as no failed read, and still shows the clouds the person connected.
func TestSidecarComputeNoRoomForANetworkWithItsOwnLog(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.machinesErr = errSidecarComputeNoRoom
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.OpenEnclave(SidecarComputeSheetTask)
		holder.vc.SetEnclaveName("studio")
		sidecarViewSettle()
		snapshot := holder.vc.GetSnapshot()
		if snapshot.Launch == nil || snapshot.Sellers.Len() != 0 || snapshot.Launch.SellersReason != SidecarComputeReasonNoRoom ||
			snapshot.Button.Reason != SidecarComputeReasonNoRoom || snapshot.Button.Act != SidecarComputeActReview {
			t.Fatalf("the sheet of a free network: %+v, button %+v", snapshot.Launch, snapshot.Button)
		}
		source.stateLock.Lock()
		source.cloudRows = []sidecarComputeCloudOffer{{
			cloud: SidecarCloudGoogle, regionClaim: "us-central1", shape: "cpu-1", label: "A1", holder: "Google Cloud",
			disclosure: "Your devices check everything it boots", hourNanoUsd: 9_000_000,
		}}
		source.stateLock.Unlock()
		holder.vc.Refresh()
		sidecarViewSettle()
		if snapshot = holder.vc.GetSnapshot(); snapshot.Sellers.Len() != 1 || snapshot.Launch.SellersReason != "" {
			t.Fatalf("the person's own cloud: %d rows, %+v", snapshot.Sellers.Len(), snapshot.Launch)
		}
		// the core's word and the daemon's are the same answer
		if !sidecarComputeNoRoom(sidecar.ErrEnclaveOwnStorage) || !sidecarComputeNoRoom(&sidecarControlError{Reason: "own_storage"}) ||
			sidecarComputeNoRoom(&sidecarControlError{Message: "own_storage"}) || sidecarComputeNoRoom(nil) {
			t.Fatal("the core's answer isn't told")
		}
	})
}

// The service starts nothing while the network's compute is paused. The sheet says so,
// whether the core here heard it or its daemon, and a press reads the terms anew first.
func TestSidecarComputeHoldIsToldAfterAStart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, held := range []error{
			fmt.Errorf("the start: %w", &sidecar.ComputeServiceError{Status: http.StatusForbidden, Code: "suspended", Reason: "hold"}),
			&sidecarControlError{Reason: "compute_hold"},
		} {
			source := testComputeEnclaveSource()
			source.launchErr = sidecarComputePlansActError(held, true)
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.openTask()
			holder.vc.ChooseSeller("tee-a")
			holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
			holder.vc.Proceed(holder.ready(SidecarComputeActStart).Button.OfferId)
			snapshot := holder.await("the refusal", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.Launch.ErrorId != SidecarComputeErrorNone
			})
			connect.AssertEqual(t, []any{snapshot.Launch.ErrorId, snapshot.Button.Act, source.counted("launch")}, []any{SidecarComputeErrorHold, SidecarComputeActReview, 1})
			id, _ := sidecarComputeActErrorOf(sidecarComputePlansReadError(held))
			connect.AssertEqual(t, id, SidecarComputeErrorHold)
		}
		// another suspension isn't one, and neither is a text that only names it
		for _, other := range []error{
			&sidecar.ComputeServiceError{Status: http.StatusForbidden, Code: "suspended", Reason: "standing"},
			&sidecarControlError{Message: "compute_hold"},
		} {
			id, _ := sidecarComputeActErrorOf(sidecarComputePlansActError(other, true))
			connect.AssertEqual(t, id == SidecarComputeErrorHold, false)
		}
	})
}

// A tap on a saved indexer's sheet asks for the comparison that a new one beside it needs, once.
func TestSidecarComputeNewIndexerUsesTheTapThatOpenedIt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.cloudsAskOnly = true
		source.enclaveRows = []sidecarComputeEnclave{{
			enclaveId: "a", name: "mail-indexer", state: sidecarComputeEnclaveStopped, incarnation: 1, role: sidecarComputeRoleIndexer,
			shape: "cpu-1", provider: "tee-a",
		}}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.OpenEnclave(SidecarComputeSheetIndexer)
		sidecarViewSettle()
		if snapshot := holder.vc.GetSnapshot(); snapshot.Enclaves.Len() != 1 || snapshot.Launch.CloudsWait || source.counted("clouds") != 0 {
			t.Fatalf("a saved indexer compared clouds: %+v", snapshot.Launch)
		}
		holder.vc.ChooseEnclave("")
		sidecarViewSettle()
		if snapshot := holder.vc.GetSnapshot(); snapshot.Launch.CloudsWait || source.counted("clouds") != 1 {
			t.Fatalf("a new indexer compared clouds %d times: %+v", source.counted("clouds"), snapshot.Launch)
		}
	})
}
