//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What Android's CloudSetupScreenModelTest and CloudRegionPriceTest held of the
// clouds' list and the regions compared.

import (
	"fmt"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

func testCloudListed() []sidecarCloudListed {
	listed := []sidecarCloudListed{}
	for _, cloud := range []struct {
		id        string
		regionIds []string
	}{
		{SidecarCloudAmazon, []string{"us-east-2", "eu-west-1"}},
		{SidecarCloudGoogle, []string{"us-central1", "europe-west4", "asia-southeast1"}},
	} {
		listed = append(listed, sidecarCloudListed{
			cloudId: cloud.id,
			kindIds: []string{SidecarCloudKindAgentsEnclave, SidecarCloudKindIndexer, SidecarCloudKindIndexerEnclave},
			kindRegionIds: map[string][]string{
				SidecarCloudKindIndexer: cloud.regionIds, SidecarCloudKindIndexerEnclave: cloud.regionIds, SidecarCloudKindAgentsEnclave: cloud.regionIds,
			},
			sizeIds: []string{"cpu-2", "cpu-4", "cpu-8"},
			signsIn: true,
		})
	}
	return listed
}

func testCloudOfferIds(t *testing.T, listed []sidecarCloudListed, purposeId string) []string {
	t.Helper()
	offers, err := sidecarCloudOffersOf(listed, purposeId)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, offer := range offers {
		for _, kind := range offer.Kinds.getAll() {
			ids = append(ids, fmt.Sprintf("%s %s %d", offer.CloudId, kind.Id, kind.RegionIds.Len()))
		}
	}
	return ids
}

func TestSidecarCloudOffers(t *testing.T) {
	connect.AssertEqual(t, testCloudOfferIds(t, testCloudListed(), SidecarCloudForAny), []string{
		"gcp indexer 3", "gcp indexer_enclave 3", "gcp agents_enclave 3",
		"aws indexer 2", "aws indexer_enclave 2", "aws agents_enclave 2",
	})
	connect.AssertEqual(t, testCloudOfferIds(t, testCloudListed(), SidecarCloudForStore), []string{
		"gcp indexer 3", "gcp indexer_enclave 3", "aws indexer 2", "aws indexer_enclave 2",
	})
	connect.AssertEqual(t, testCloudOfferIds(t, testCloudListed(), SidecarCloudForAgents), []string{"gcp agents_enclave 3", "aws agents_enclave 2"})
	connect.AssertEqual(t, len(testCloudOfferIds(t, nil, SidecarCloudForAny)), 0)

	// what cannot be made here is left out
	listed := testCloudListed()
	listed[1].signsIn = false
	listed[0].kindRegionIds[SidecarCloudKindAgentsEnclave] = nil
	connect.AssertEqual(t, len(testCloudOfferIds(t, listed, SidecarCloudForAgents)), 0)
	listed = testCloudListed()
	listed[0].sizeIds = nil
	connect.AssertEqual(t, testCloudOfferIds(t, listed, SidecarCloudForAgents), []string{"gcp agents_enclave 3"})
}

// Nothing of a list that is out of its form is shown, whatever the person came
// for.
func TestSidecarCloudOffersOutOfForm(t *testing.T) {
	for name, change := range map[string]func(listed []sidecarCloudListed){
		"another cloud":      func(listed []sidecarCloudListed) { listed[0].cloudId = "azure" },
		"a cloud twice":      func(listed []sidecarCloudListed) { listed[0].cloudId = SidecarCloudGoogle },
		"another kind":       func(listed []sidecarCloudListed) { listed[1].kindIds[0] = "phone" },
		"a kind twice":       func(listed []sidecarCloudListed) { listed[1].kindIds[0] = SidecarCloudKindIndexer },
		"regions of no kind": func(listed []sidecarCloudListed) { listed[1].kindRegionIds["phone"] = nil },
		"a region twice": func(listed []sidecarCloudListed) {
			listed[1].kindRegionIds[SidecarCloudKindIndexer] = []string{"a", "a"}
		},
		"an unnamed region":    func(listed []sidecarCloudListed) { listed[1].kindRegionIds[SidecarCloudKindIndexer] = []string{""} },
		"a size with a break":  func(listed []sidecarCloudListed) { listed[1].sizeIds = []string{"cpu\n2"} },
		"a size with a border": func(listed []sidecarCloudListed) { listed[1].sizeIds = []string{" cpu-2"} },
		"an AWS enclave elsewhere": func(listed []sidecarCloudListed) {
			listed[0].kindRegionIds[SidecarCloudKindAgentsEnclave] = []string{"us-west-2"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, purposeId := range []string{SidecarCloudForAny, SidecarCloudForStore, SidecarCloudForAgents} {
				listed := testCloudListed()
				change(listed)
				if offers, err := sidecarCloudOffersOf(listed, purposeId); err == nil {
					t.Fatalf("%d clouds were shown", len(offers))
				}
			}
		})
	}
}

func TestSidecarCloudRegions(t *testing.T) {
	offeredIds := []string{"a", "b"}
	regions := func() []*SidecarCloudRegion {
		return []*SidecarCloudRegion{
			{Id: "b", HourNanoUsd: 1, RoundTripMicros: 90_000},
			{Id: "a", HourNanoUsd: 2, RoundTripMicros: 50_000, Preferred: true},
		}
	}
	connect.AssertEqual(t, len(sidecarCloudRegionsOf(regions(), offeredIds)), 2)
	far := regions()
	far[1].RoundTripMicros, far[1].Preferred = 50_001, false
	connect.AssertEqual(t, len(sidecarCloudRegionsOf(far, offeredIds)), 2)

	// ur.io has the prices alone: the cheapest first, one that isn't known last, and none preferred
	priced := sidecarCloudRegionsOf([]*SidecarCloudRegion{{Id: "a", HourNanoUsd: 3}, {Id: "b"}, {Id: "c", HourNanoUsd: 2}}, []string{"a", "b", "c"})
	ids := ""
	for _, region := range priced {
		ids += region.Id
	}
	connect.AssertEqual(t, ids, "cab")
	if sidecarCloudRegionsOf([]*SidecarCloudRegion{{Id: "a"}, {Id: "b"}}, offeredIds) != nil ||
		sidecarCloudRegionsOf([]*SidecarCloudRegion{{Id: "a", HourNanoUsd: 1, Preferred: true}, {Id: "b", HourNanoUsd: 2}}, offeredIds) != nil {
		t.Error("regions without a price, or one preferred with no distance known, were shown")
	}

	for name, change := range map[string]func(regions []*SidecarCloudRegion) []*SidecarCloudRegion{
		"one is missing": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion { return regions[:1] },
		"another region": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion { regions[0].Id = "c"; return regions },
		"a region twice": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion { regions[0].Id = "a"; return regions },
		"no price":       func(regions []*SidecarCloudRegion) []*SidecarCloudRegion { regions[0].HourNanoUsd = 0; return regions },
		"not measured": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion {
			regions[1].RoundTripMicros = 0
			return regions
		},
		"out of order": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion { slices.Reverse(regions); return regions },
		"too far to prefer": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion {
			regions[1].RoundTripMicros = 50_001
			return regions
		},
		"none preferred": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion {
			regions[1].Preferred = false
			return regions
		},
		"the wrong preferred": func(regions []*SidecarCloudRegion) []*SidecarCloudRegion { regions[0].Preferred = true; return regions },
	} {
		if sidecarCloudRegionsOf(change(regions()), offeredIds) != nil {
			t.Errorf("%s: the regions were shown", name)
		}
	}
}

func TestSidecarCloudMakes(t *testing.T) {
	makes := func(machine SidecarCloudMachine) (ids []string) {
		for _, step := range sidecarCloudMakesOf(&machine) {
			ids = append(ids, step.Id+" "+step.StateId)
		}
		return
	}
	connect.AssertEqual(t, makes(SidecarCloudMachine{KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeBoot}), []string{
		"invite done", "create done", "boot current", "enroll waiting", "admit waiting", "designate waiting",
	})
	connect.AssertEqual(t, makes(SidecarCloudMachine{KindId: SidecarCloudKindAgentsEnclave, StateId: SidecarCloudMachineFailed, StepId: SidecarCloudMakeEvidence}), []string{
		"invite done", "create done", "boot done", "enroll done", "evidence failed", "admit waiting", "designate waiting",
	})
	connect.AssertEqual(t, makes(SidecarCloudMachine{KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineRunning})[5], "designate done")
}

func TestSidecarCloudDisk(t *testing.T) {
	const gib = int64(1) << 30
	connect.AssertEqual(t, sidecarCloudDiskOf(0), int64(10))
	connect.AssertEqual(t, sidecarCloudDiskOf(5*gib), int64(10))
	connect.AssertEqual(t, sidecarCloudDiskOf(5*gib+1), int64(20))
	connect.AssertEqual(t, sidecarCloudDiskOf(20_000*gib), int64(SidecarCloudDiskMaxGib))
}
