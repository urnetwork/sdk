//go:build !ios_extension

package sdk

// A location search finds a country by the name the app shows for it
// (locations_shown_names.go). Every app names a country in its own language
// from the platform's names, while the server's index holds English names, so
// a search for 香港 found nothing while the list showed Hong Kong as 香港.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

// The app's names for countries, by lower case code.
type testingCountryNamer map[string]string

func (self testingCountryNamer) CountryName(countryCode string) string {
	return self[strings.ToLower(countryCode)]
}

// Sets the process's country namer for the test.
func testingSetCountryNamer(t *testing.T, namer CountryNamer) {
	t.Helper()
	previous := processCountryNamer()
	SetCountryNamer(namer)
	t.Cleanup(func() {
		SetCountryNamer(previous)
	})
}

const (
	testingShownNameIdHongKong = "00000000-0000-0000-0000-000000000e01"
	testingShownNameIdGermany  = "00000000-0000-0000-0000-000000000e02"
	testingShownNameIdBerlin   = "00000000-0000-0000-0000-000000000e03"
)

// The browse list: two countries and a city, in English, as the server names
// them.
var testingShownNameBrowse = []byte(`{"groups":[],"devices":[],"locations":[` +
	`{"location_id":"` + testingShownNameIdHongKong + `","location_type":"country","name":"Hong Kong","country_code":"hk","provider_count":118},` +
	`{"location_id":"` + testingShownNameIdGermany + `","location_type":"country","name":"Germany","country_code":"de","provider_count":40},` +
	`{"location_id":"` + testingShownNameIdBerlin + `","location_type":"city","name":"Berlin","country_code":"de","provider_count":12}]}`)

// What the server answers a search for a name its index does not hold.
var testingShownNameNoRows = []byte(`{"groups":[],"devices":[],"locations":[]}`)

// The queries an api was asked, in the order it took them.
type testingShownNameQueries struct {
	stateLock sync.Mutex
	queries   []string
}

func (self *testingShownNameQueries) add(query string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.queries = append(self.queries, query)
}

func (self *testingShownNameQueries) get() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.queries)
}

// An api that answers the browse list, the empty query, with
// testingShownNameBrowse and every search with the search's answer, and
// records the queries it was asked.
func testingShownNameApi(t *testing.T, search func(query string) []byte) (*Api, *testingShownNameQueries) {
	t.Helper()
	queries := &testingShownNameQueries{}
	api := locationsRequestApi(t, func(_ context.Context, query string) ([]byte, error) {
		queries.add(query)
		if query == "" {
			return testingShownNameBrowse, nil
		}
		return search(query), nil
	})
	return api, queries
}

// The names and provider counts of a section, as "name count".
func testingShownNameRows(locations *ConnectLocationList) []string {
	rows := []string{}
	if locations == nil {
		return rows
	}
	for i := 0; i < locations.Len(); i += 1 {
		location := locations.Get(i)
		rows = append(rows, fmt.Sprintf("%s %d", location.Name, location.ProviderCount))
	}
	return rows
}

// The list as the app reads it once the query's answer is in.
func testingShownNameAnswer(t *testing.T, vc *LocationsViewController, query string) *LocationsSnapshot {
	t.Helper()
	synctest.Wait()
	snapshot := vc.GetSnapshot()
	if snapshot.Query != query || snapshot.State != LocationsLoaded {
		t.Fatalf("the list holds query %q in state %q, want %q loaded", snapshot.Query, snapshot.State, query)
	}
	return snapshot
}

// The reported case: the list shows Hong Kong as 香港, the server's index holds
// only "Hong Kong", and a search for 香港 must find the row the list shows.
// Before, the search went to the server alone, which answered no rows, so the
// list said "no results" for a name it had just shown.
func TestLocationsSearchFindsACountryByTheNameTheAppShows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testingSetCountryNamer(t, testingCountryNamer{"hk": "香港", "de": "德国"})
		api, _ := testingShownNameApi(t, func(string) []byte { return testingShownNameNoRows })
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()

		vc.FilterLocations("")
		testingShownNameAnswer(t, vc, "")

		vc.FilterLocations("香港")
		snapshot := testingShownNameAnswer(t, vc, "香港")
		if snapshot.FeedNotice != LocationsFeedNoticeNone || !snapshot.ShowLocations {
			t.Fatalf("a search for 香港 says %q, want its row: the list shows Hong Kong as 香港", snapshot.FeedNotice)
		}
		if got := testingShownNameRows(snapshot.Locations.BestMatches); len(got) != 1 || got[0] != "Hong Kong 118" {
			t.Fatalf("a search for 香港 best matches %v, want [Hong Kong 118]", got)
		}
		if got := testingShownNameRows(snapshot.Locations.Countries); len(got) != 0 {
			t.Fatalf("a search for 香港 lists countries %v, want none beside the best match", got)
		}
	})
}

// A search the controller has no browse list for asks for it alongside, and
// answers once both are back; the searches after it use the list it kept.
func TestLocationsSearchAsksForTheBrowseListItLacks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testingSetCountryNamer(t, testingCountryNamer{"hk": "香港", "de": "德国"})
		api, queries := testingShownNameApi(t, func(string) []byte { return testingShownNameNoRows })
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()

		vc.FilterLocations("德国")
		snapshot := testingShownNameAnswer(t, vc, "德国")
		if got := testingShownNameRows(snapshot.Locations.BestMatches); len(got) != 1 || got[0] != "Germany 40" {
			t.Fatalf("a first search for 德国 best matches %v, want [Germany 40]", got)
		}
		if got := queries.get(); len(got) != 2 || !slices.Contains(got, "") || !slices.Contains(got, "德国") {
			t.Fatalf("the controller asked %q, want the search and the browse list", got)
		}

		vc.FilterLocations("香")
		snapshot = testingShownNameAnswer(t, vc, "香")
		if got := testingShownNameRows(snapshot.Locations.BestMatches); len(got) != 1 || got[0] != "Hong Kong 118" {
			t.Fatalf("a search for 香 best matches %v, want [Hong Kong 118]", got)
		}
		if got := queries.get(); len(got) != 3 || got[2] != "香" {
			t.Fatalf("the controller asked %q, want the browse list once", got)
		}
	})
}

// A name written without spaces holds the query in the middle: the country is
// found, after the names that start with it.
func TestLocationsSearchFindsAShownNameThatHoldsTheQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testingSetCountryNamer(t, testingCountryNamer{"hk": "中国香港特别行政区", "de": "德国"})
		api, _ := testingShownNameApi(t, func(string) []byte { return testingShownNameNoRows })
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()

		vc.FilterLocations("")
		testingShownNameAnswer(t, vc, "")
		vc.FilterLocations("香港")
		snapshot := testingShownNameAnswer(t, vc, "香港")
		if got := testingShownNameRows(snapshot.Locations.BestMatches); len(got) != 0 {
			t.Fatalf("a search for 香港 best matches %v, want none: the shown name holds it in the middle", got)
		}
		if got := testingShownNameRows(snapshot.Locations.Countries); len(got) != 1 || got[0] != "Hong Kong 118" {
			t.Fatalf("a search for 香港 lists countries %v, want [Hong Kong 118]", got)
		}
	})
}

// An app whose names are the server's leaves the search to the server: its
// answer is the list's, row for row.
func TestLocationsSearchInTheServersNamesIsTheServersAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testingSetCountryNamer(t, testingCountryNamer{"hk": "Hong Kong", "de": "GERMANY"})
		api, _ := testingShownNameApi(t, func(string) []byte { return testingShownNameNoRows })
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()

		vc.FilterLocations("")
		testingShownNameAnswer(t, vc, "")
		for _, query := range []string{"Hong", "kong", "germ"} {
			vc.FilterLocations(query)
			snapshot := testingShownNameAnswer(t, vc, query)
			if snapshot.FeedNotice != LocationsFeedNoticeNoResults {
				t.Errorf("a search for %q says %q with %v, want the server's answer: no results", query, snapshot.FeedNotice, testingShownNameRows(snapshot.Locations.Countries))
			}
		}
	})
}

// A country the server's answer has keeps its row, at the closer of the two
// distances; the answer's other rows stay as they are.
func TestLocationsSearchKeepsTheServersRowOfAShownCountry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testingSetCountryNamer(t, testingCountryNamer{"hk": "香港", "de": "Deutschland"})
		api, _ := testingShownNameApi(t, func(string) []byte {
			// a fuzzy match of the server's, with its own count
			return []byte(`{"groups":[],"devices":[],"locations":[` +
				`{"location_id":"` + testingShownNameIdGermany + `","location_type":"country","name":"Germany","country_code":"de","provider_count":41,"match_distance":2},` +
				`{"location_id":"` + testingShownNameIdBerlin + `","location_type":"city","name":"Berlin","country_code":"de","provider_count":12,"match_distance":2}]}`)
		})
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()

		vc.FilterLocations("")
		testingShownNameAnswer(t, vc, "")
		vc.FilterLocations("deutsch")
		snapshot := testingShownNameAnswer(t, vc, "deutsch")
		if got := testingShownNameRows(snapshot.Locations.BestMatches); len(got) != 1 || got[0] != "Germany 41" {
			t.Fatalf("a search for deutsch best matches %v, want the server's row [Germany 41]", got)
		}
		if got := testingShownNameRows(snapshot.Locations.Cities); len(got) != 1 || got[0] != "Berlin 12" {
			t.Fatalf("a search for deutsch lists cities %v, want the server's [Berlin 12]", got)
		}
	})
}

// The fold and the match a search compares shown names with.
func TestShownNameMatchDistance(t *testing.T) {
	for _, c := range []struct {
		name     string
		query    string
		distance int
		ok       bool
	}{
		{name: "香港", query: "香港", distance: 0, ok: true},
		{name: "香港", query: "香", distance: 0, ok: true},
		{name: "中国香港特别行政区", query: "香港", distance: 1, ok: true},
		{name: "Türkiye", query: "turk", distance: 0, ok: true},
		{name: "İran", query: "iran", distance: 0, ok: true},
		{name: "États-Unis", query: "unis", distance: 0, ok: true},
		{name: "États-Unis", query: "ETATS", distance: 0, ok: true},
		{name: "Deutschland", query: "ＤＥＵ", distance: 0, ok: true},
		{name: "Deutschland", query: "land", distance: 1, ok: true},
		{name: "Deutschland", query: "germany", ok: false},
		{name: "Deutschland", query: " ", ok: false},
	} {
		distance, ok := shownNameMatchDistance(foldShownName(c.name), foldShownName(c.query))
		if ok != c.ok || (ok && distance != c.distance) {
			t.Errorf("%q for %q: distance %d match %t, want %d %t", c.name, c.query, distance, ok, c.distance, c.ok)
		}
	}
}

// The app's lookup is the process's, until it is set again or dropped.
func TestSetCountryNamerIsTheProcesss(t *testing.T) {
	testingSetCountryNamer(t, nil)
	if processCountryNamer() != nil {
		t.Fatal("a dropped namer still names countries")
	}
	namer := testingCountryNamer{"hk": "香港"}
	SetCountryNamer(namer)
	if got := processCountryNamer(); got == nil || got.CountryName("HK") != "香港" {
		t.Fatalf("the process names hk %v, want the app's 香港", got)
	}
	SetCountryNamer(nil)
	if processCountryNamer() != nil {
		t.Fatal("a dropped namer still names countries")
	}
}

// The blocked locations screen offers a country by the name the app shows for
// it too. Before, it matched the server's English name alone, so the app's
// candidate list, which names countries as the location list does, found
// nothing for a name it showed.
func TestBlockedLocationsCandidatesMatchTheNameTheAppShows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testingSetCountryNamer(t, testingCountryNamer{"aa": "Ålandia", "bb": "布拉沃", "cc": "Charlie"})
		vc, _ := testingStartedBlocked(t, testingBlockedList())

		vc.SetCandidateQuery("布拉")
		if got := testingCandidateNames(vc.GetSnapshot()); !testingSameNames(got, []string{"Bravo"}) {
			t.Fatalf("candidates for 布拉 %v, want Bravo, which the app shows as 布拉沃", got)
		}
		vc.SetCandidateQuery("aland")
		if got := testingCandidateNames(vc.GetSnapshot()); !testingSameNames(got, []string{"alpha"}) {
			t.Fatalf("candidates for aland %v, want alpha, which the app shows as Ålandia", got)
		}
		vc.SetCandidateQuery("BRA")
		if got := testingCandidateNames(vc.GetSnapshot()); !testingSameNames(got, []string{"Bravo"}) {
			t.Fatalf("candidates for BRA %v, want Bravo by the server's name", got)
		}
		vc.SetCandidateQuery("zulu")
		if snapshot := vc.GetSnapshot(); snapshot.Candidates.Len() != 0 || snapshot.CandidatesNotice != LocationsFeedNoticeNoResults {
			t.Fatalf("candidates for zulu %v notice %q, want none and no results", testingCandidateNames(snapshot), snapshot.CandidatesNotice)
		}
	})
}
