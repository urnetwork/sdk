//go:build !ios_extension

package sdk

// The blocked locations screen (BlockedLocationsViewController). Each app kept
// its own: android and apple offered the location list's countries as they
// were, searched and post-quantum filtered, apple waited for good on an empty
// offer, and the four disagreed on when a block or an unblock shows (owner
// 2026-12-08: "Fix now, through the SDK").

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
)

// One request of the blocked locations screen, held until the test answers.
type testingBlockedRequest struct {
	route      string
	locationId string
	answer     chan testingHeldLocationsAnswer
}

// An api whose blocked-location and provider-location requests wait for the
// test's answer; every request names its route.
func testingBlockedApi(t *testing.T) (*Api, chan testingBlockedRequest) {
	t.Helper()
	held := make(chan testingBlockedRequest)
	hold := func(ctx context.Context, request testingBlockedRequest) ([]byte, error) {
		request.answer = make(chan testingHeldLocationsAnswer, 1)
		select {
		case held <- request:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case answer := <-request.answer:
			return answer.body, answer.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	api := newApi(t.Context(), nil, "https://blocked.invalid")
	// a network credential: the edits are network routes
	api.SetByJwt("synthetic-network-credential")
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, _ string) ([]byte, error) {
		return hold(ctx, testingBlockedRequest{route: "GET " + filepath.Base(requestUrl)})
	})
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, _ string) ([]byte, error) {
		fields := map[string]any{}
		if err := json.Unmarshal(body, &fields); err != nil {
			return nil, err
		}
		locationId, _ := fields["location_id"].(string)
		return hold(ctx, testingBlockedRequest{route: "POST " + filepath.Base(requestUrl), locationId: locationId})
	})
	t.Cleanup(api.Close)
	return api, held
}

// The requests made, by route, until none is waiting.
func testingBlockedRequests(t *testing.T, held chan testingBlockedRequest) map[string]testingBlockedRequest {
	t.Helper()
	requests := map[string]testingBlockedRequest{}
	for {
		synctest.Wait()
		select {
		case request := <-held:
			requests[request.route] = request
		default:
			return requests
		}
	}
}

func testingBlockedRequest1(t *testing.T, held chan testingBlockedRequest, route string) testingBlockedRequest {
	t.Helper()
	requests := testingBlockedRequests(t, held)
	request, ok := requests[route]
	if !ok || len(requests) != 1 {
		t.Fatalf("the controller asked %v, want only %s", testingBlockedRoutes(requests), route)
	}
	return request
}

func testingBlockedRoutes(requests map[string]testingBlockedRequest) []string {
	var routes []string
	for route := range requests {
		routes = append(routes, route)
	}
	return routes
}

const (
	testingBlockedIdAlpha   = "00000000-0000-0000-0000-000000000a01"
	testingBlockedIdBravo   = "00000000-0000-0000-0000-000000000b02"
	testingBlockedIdCharlie = "00000000-0000-0000-0000-000000000c03"
)

// The provider countries: Charlie, alpha and Bravo, in no order, as the
// platform answers them (no post-quantum filter: the request is a GET).
var testingBlockedCountries = []byte(`{"groups":[],"devices":[],"locations":[` +
	`{"location_id":"` + testingBlockedIdCharlie + `","location_type":"country","name":"Charlie","country_code":"cc","provider_count":9,"match_distance":0},` +
	`{"location_id":"` + testingBlockedIdAlpha + `","location_type":"country","name":"alpha","country_code":"aa","provider_count":1,"match_distance":0},` +
	`{"location_id":"00000000-0000-0000-0000-000000000d04","location_type":"city","name":"Delta City","country_code":"bb","provider_count":3,"match_distance":0},` +
	`{"location_id":"` + testingBlockedIdBravo + `","location_type":"country","name":"Bravo","country_code":"bb","provider_count":5,"match_distance":0}]}`)

func testingBlockedList(entries ...string) []byte {
	body := `{"blocked_locations":[`
	for i := 0; i+1 < len(entries); i += 2 {
		if 0 < i {
			body += ","
		}
		body += `{"location_id":"` + entries[i] + `","location_name":"` + entries[i+1] + `","location_type":"country","country_code":"xx"}`
	}
	return []byte(body + `]}`)
}

func testingBlockedNames(snapshot *BlockedLocationsSnapshot) []string {
	var names []string
	for i := 0; i < snapshot.BlockedLocations.Len(); i += 1 {
		names = append(names, snapshot.BlockedLocations.Get(i).LocationName)
	}
	return names
}

func testingCandidateNames(snapshot *BlockedLocationsSnapshot) []string {
	var names []string
	for i := 0; i < snapshot.Candidates.Len(); i += 1 {
		names = append(names, snapshot.Candidates.Get(i).Name)
	}
	return names
}

func testingSameNames(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Opens a controller and answers its first reads with the lists.
func testingStartedBlocked(t *testing.T, blocked []byte) (*BlockedLocationsViewController, chan testingBlockedRequest) {
	t.Helper()
	api, held := testingBlockedApi(t)
	vc := api.OpenBlockedLocationsViewController()
	t.Cleanup(vc.Close)
	vc.Start()
	requests := testingBlockedRequests(t, held)
	blockedRequest, ok := requests["GET blocked-locations"]
	countriesRequest, ok2 := requests["GET provider-locations"]
	if !ok || !ok2 || len(requests) != 2 {
		t.Fatalf("the controller asked %v, want the blocked list and the provider locations", testingBlockedRoutes(requests))
	}
	blockedRequest.answer <- testingHeldLocationsAnswer{body: blocked}
	countriesRequest.answer <- testingHeldLocationsAnswer{body: testingBlockedCountries}
	synctest.Wait()
	return vc, held
}

// The candidates are every provider country, by name without case, less the
// blocked ones, matched by the screen's own query as trimmed and without
// case; they come from the platform's whole list, with no post-quantum filter
// and no search of the location list.
func TestBlockedLocationsCandidatesAreTheProviderCountries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		vc, _ := testingStartedBlocked(t, testingBlockedList(testingBlockedIdCharlie, "Charlie"))
		snapshot := vc.GetSnapshot()
		if got := testingCandidateNames(snapshot); !testingSameNames(got, []string{"alpha", "Bravo"}) {
			t.Fatalf("candidates %v, want alpha and Bravo: the countries, by name, Charlie blocked", got)
		}
		if snapshot.CandidatesNotice != LocationsFeedNoticeNone || snapshot.BlockedState != BlockedLocationsStateLoaded {
			t.Fatalf("notice %q state %q, want none and loaded", snapshot.CandidatesNotice, snapshot.BlockedState)
		}

		vc.SetCandidateQuery("  BRA ")
		if got := testingCandidateNames(vc.GetSnapshot()); !testingSameNames(got, []string{"Bravo"}) {
			t.Fatalf("candidates for \"BRA\" %v, want Bravo", got)
		}
		vc.SetCandidateQuery("zulu")
		snapshot = vc.GetSnapshot()
		if snapshot.Candidates.Len() != 0 || snapshot.CandidatesNotice != LocationsFeedNoticeNoResults {
			t.Fatalf("candidates for \"zulu\" %v with notice %q, want none with %q",
				testingCandidateNames(snapshot), snapshot.CandidatesNotice, LocationsFeedNoticeNoResults)
		}
	})
}

// Before the countries come the candidates say loading, and a failed read of
// them says failed: an empty offer never waits for good.
func TestBlockedLocationsCandidatesNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, held := testingBlockedApi(t)
		vc := api.OpenBlockedLocationsViewController()
		defer vc.Close()
		if notice := vc.GetSnapshot().CandidatesNotice; notice != LocationsFeedNoticeLoading {
			t.Fatalf("before the first read the notice is %q, want loading", notice)
		}
		vc.Start()
		requests := testingBlockedRequests(t, held)
		if notice := vc.GetSnapshot().CandidatesNotice; notice != LocationsFeedNoticeLoading {
			t.Fatalf("while the countries load the notice is %q, want loading", notice)
		}
		requests["GET blocked-locations"].answer <- testingHeldLocationsAnswer{body: testingBlockedList()}
		requests["GET provider-locations"].answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		synctest.Wait()
		if notice := vc.GetSnapshot().CandidatesNotice; notice != LocationsFeedNoticeFailed {
			t.Fatalf("after a failed read of the countries the notice is %q, want failed", notice)
		}
	})
}

// A block joins the list, by name, once the server took it, and the country
// leaves the candidates; a refused block leaves the list as it was, with an
// error naming the country.
func TestBlockedLocationsBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		vc, held := testingStartedBlocked(t, testingBlockedList(testingBlockedIdCharlie, "Charlie"))
		bravo := vc.GetSnapshot().Candidates.Get(1)

		vc.Block(bravo)
		request := testingBlockedRequest1(t, held, "POST block-location")
		if request.locationId != testingBlockedIdBravo {
			t.Fatalf("blocked %q, want Bravo's id", request.locationId)
		}
		snapshot := vc.GetSnapshot()
		if !snapshot.Processing || !testingSameNames(testingBlockedNames(snapshot), []string{"Charlie"}) {
			t.Fatalf("while the block is on its way processing=%t blocked=%v, want true and only Charlie",
				snapshot.Processing, testingBlockedNames(snapshot))
		}
		// another edit waits for this one
		vc.Block(vc.GetSnapshot().Candidates.Get(0))
		if requests := testingBlockedRequests(t, held); len(requests) != 0 {
			t.Fatalf("a block while another is on its way asked %v", testingBlockedRoutes(requests))
		}
		request.answer <- testingHeldLocationsAnswer{body: []byte(`{}`)}
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		if snapshot.Processing || !testingSameNames(testingBlockedNames(snapshot), []string{"Bravo", "Charlie"}) ||
			!testingSameNames(testingCandidateNames(snapshot), []string{"alpha"}) {
			t.Fatalf("after the block processing=%t blocked=%v candidates=%v, want false, Bravo and Charlie, alpha",
				snapshot.Processing, testingBlockedNames(snapshot), testingCandidateNames(snapshot))
		}

		vc.Block(snapshot.Candidates.Get(0))
		request = testingBlockedRequest1(t, held, "POST block-location")
		request.answer <- testingHeldLocationsAnswer{body: []byte(`{"error":{"message":"synthetic refusal"}}`)}
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		if snapshot.Error != BlockedLocationsErrorBlockFailed || snapshot.ErrorLocationName != "alpha" ||
			!testingSameNames(testingBlockedNames(snapshot), []string{"Bravo", "Charlie"}) {
			t.Fatalf("after a refused block error=%q %q blocked=%v, want %q alpha and the list as it was",
				snapshot.Error, snapshot.ErrorLocationName, testingBlockedNames(snapshot), BlockedLocationsErrorBlockFailed)
		}
		vc.ClearError()
		if snapshot := vc.GetSnapshot(); snapshot.Error != BlockedLocationsErrorNone || snapshot.ErrorLocationName != "" {
			t.Fatalf("after ClearError the error is %q %q", snapshot.Error, snapshot.ErrorLocationName)
		}
	})
}

// An unblock takes the location off at once and offers the country again; a
// refused one puts it back, with an error naming it.
func TestBlockedLocationsUnblock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		vc, held := testingStartedBlocked(t, testingBlockedList(testingBlockedIdCharlie, "Charlie", testingBlockedIdAlpha, "alpha"))
		snapshot := vc.GetSnapshot()
		if !testingSameNames(testingBlockedNames(snapshot), []string{"alpha", "Charlie"}) {
			t.Fatalf("blocked %v, want alpha and Charlie by name", testingBlockedNames(snapshot))
		}
		charlie := snapshot.BlockedLocations.Get(1)

		vc.Unblock(charlie)
		request := testingBlockedRequest1(t, held, "POST unblock-location")
		snapshot = vc.GetSnapshot()
		if !snapshot.Processing || !testingSameNames(testingBlockedNames(snapshot), []string{"alpha"}) ||
			!testingSameNames(testingCandidateNames(snapshot), []string{"Bravo", "Charlie"}) {
			t.Fatalf("while the unblock is on its way processing=%t blocked=%v candidates=%v, want true, alpha, Bravo and Charlie",
				snapshot.Processing, testingBlockedNames(snapshot), testingCandidateNames(snapshot))
		}
		request.answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		if snapshot.Processing || snapshot.Error != BlockedLocationsErrorUnblockFailed || snapshot.ErrorLocationName != "Charlie" ||
			!testingSameNames(testingBlockedNames(snapshot), []string{"alpha", "Charlie"}) {
			t.Fatalf("after a refused unblock processing=%t error=%q %q blocked=%v, want false, %q Charlie, alpha and Charlie",
				snapshot.Processing, snapshot.Error, snapshot.ErrorLocationName, testingBlockedNames(snapshot), BlockedLocationsErrorUnblockFailed)
		}

		vc.Unblock(snapshot.BlockedLocations.Get(0))
		request = testingBlockedRequest1(t, held, "POST unblock-location")
		request.answer <- testingHeldLocationsAnswer{body: []byte(`{}`)}
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		if snapshot.Error != BlockedLocationsErrorNone || !testingSameNames(testingBlockedNames(snapshot), []string{"Charlie"}) ||
			!testingSameNames(testingCandidateNames(snapshot), []string{"alpha", "Bravo"}) {
			t.Fatalf("after an unblock error=%q blocked=%v candidates=%v, want none, Charlie, alpha and Bravo",
				snapshot.Error, testingBlockedNames(snapshot), testingCandidateNames(snapshot))
		}
	})
}

// A failed read of the blocked list keeps the rows and says the read failed;
// a read that started before a block does not take the block back.
func TestBlockedLocationsReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		vc, held := testingStartedBlocked(t, testingBlockedList(testingBlockedIdCharlie, "Charlie"))

		vc.Refresh()
		requests := testingBlockedRequests(t, held)
		requests["GET provider-locations"].answer <- testingHeldLocationsAnswer{body: testingBlockedCountries}
		requests["GET blocked-locations"].answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		synctest.Wait()
		snapshot := vc.GetSnapshot()
		if snapshot.BlockedState != BlockedLocationsStateFailed || snapshot.Error != BlockedLocationsErrorLoadFailed ||
			!testingSameNames(testingBlockedNames(snapshot), []string{"Charlie"}) {
			t.Fatalf("after a failed read state=%q error=%q blocked=%v, want failed, %q and Charlie kept",
				snapshot.BlockedState, snapshot.Error, testingBlockedNames(snapshot), BlockedLocationsErrorLoadFailed)
		}

		vc.Refresh()
		requests = testingBlockedRequests(t, held)
		requests["GET provider-locations"].answer <- testingHeldLocationsAnswer{body: testingBlockedCountries}
		stale := requests["GET blocked-locations"]
		vc.Block(vc.GetSnapshot().Candidates.Get(1))
		request := testingBlockedRequest1(t, held, "POST block-location")
		request.answer <- testingHeldLocationsAnswer{body: []byte(`{}`)}
		synctest.Wait()
		stale.answer <- testingHeldLocationsAnswer{body: testingBlockedList(testingBlockedIdCharlie, "Charlie")}
		synctest.Wait()
		if got := testingBlockedNames(vc.GetSnapshot()); !testingSameNames(got, []string{"Bravo", "Charlie"}) {
			t.Fatalf("after a read that started before the block, blocked %v, want Bravo and Charlie", got)
		}
	})
}
