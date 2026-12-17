//go:build !ios_extension

package sdk

// What the location list says over its rows, and which rows show
// (LocationsSnapshot). The four apps each decided it: apple showed no error and
// no "no results", android replaced the rows with its "check internet" card on
// any error and on a cold load, and the desktop apps kept their own copy of
// the rule (owner 2026-12-08: "Fix now, through the SDK").

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

// One request of the list, held until the test answers it.
type testingHeldLocationsRequest struct {
	query  string
	answer chan testingHeldLocationsAnswer
}

type testingHeldLocationsAnswer struct {
	body []byte
	err  error
}

// An api whose provider location requests wait for the test's answer.
func testingHeldLocationsApi(t *testing.T) (*Api, chan testingHeldLocationsRequest) {
	t.Helper()
	held := make(chan testingHeldLocationsRequest)
	api := locationsRequestApi(t, func(ctx context.Context, query string) ([]byte, error) {
		request := testingHeldLocationsRequest{query: query, answer: make(chan testingHeldLocationsAnswer, 1)}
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
	})
	return api, held
}

// The next request, which must be for the query.
func testingNextHeldLocationsRequest(t *testing.T, held chan testingHeldLocationsRequest, query string) testingHeldLocationsRequest {
	t.Helper()
	synctest.Wait()
	select {
	case request := <-held:
		if request.query != query {
			t.Fatalf("the controller asked for %q, want %q", request.query, query)
		}
		return request
	default:
		t.Fatalf("the controller asked nothing, want a request for %q", query)
	}
	return testingHeldLocationsRequest{}
}

// Fails when the controller asked anything.
func testingNoHeldLocationsRequest(t *testing.T, held chan testingHeldLocationsRequest, why string) {
	t.Helper()
	synctest.Wait()
	select {
	case request := <-held:
		t.Fatalf("the controller asked for %q: %s", request.query, why)
	default:
	}
}

// The snapshot's notice, and the name of its first country row ("" for no
// rows showing).
func testingLocationsShown(vc *LocationsViewController) (string, string) {
	snapshot := vc.GetSnapshot()
	if !snapshot.ShowLocations {
		if snapshot.Locations != nil {
			return snapshot.FeedNotice, "rows set while none show"
		}
		return snapshot.FeedNotice, ""
	}
	if snapshot.Locations == nil {
		return snapshot.FeedNotice, "no rows while they show"
	}
	if snapshot.Locations.Countries.Len() == 0 {
		return snapshot.FeedNotice, "(empty)"
	}
	return snapshot.FeedNotice, snapshot.Locations.Countries.Get(0).Name
}

func TestLocationsSnapshotFeedNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, held := testingHeldLocationsApi(t)
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()
		want := func(when string, notice string, rows string) {
			t.Helper()
			synctest.Wait()
			gotNotice, gotRows := testingLocationsShown(vc)
			if gotNotice != notice || gotRows != rows {
				t.Fatalf("%s: notice %q with rows %q, want %q with rows %q", when, gotNotice, gotRows, notice, rows)
			}
		}
		empty := []byte(`{"groups":[],"devices":[],"locations":[]}`)

		want("before the first request", LocationsFeedNoticeLoading, "")

		vc.FilterLocations("")
		request := testingNextHeldLocationsRequest(t, held, "")
		want("the first load", LocationsFeedNoticeLoading, "")
		request.answer <- testingHeldLocationsAnswer{body: locationsRequestBody("Alpha")}
		want("loaded", LocationsFeedNoticeNone, "Alpha")

		// a new query: the last rows stay while its answer comes, and go once
		// its request failed, since they answer another query
		vc.FilterLocations("be")
		request = testingNextHeldLocationsRequest(t, held, "be")
		want("a search on its way", LocationsFeedNoticeLoading, "Alpha")
		request.answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		want("a failed search", LocationsFeedNoticeFailed, "")

		// back to the query the rows answer: they show at once, and a failed
		// refresh keeps them, with no notice
		vc.FilterLocations("")
		request = testingNextHeldLocationsRequest(t, held, "")
		want("a refresh on its way", LocationsFeedNoticeNone, "Alpha")
		request.answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		want("a failed refresh", LocationsFeedNoticeNone, "Alpha")

		// an answer with no rows, and its refreshes, say so
		vc.FilterLocations("")
		request = testingNextHeldLocationsRequest(t, held, "")
		request.answer <- testingHeldLocationsAnswer{body: empty}
		want("an empty answer", LocationsFeedNoticeNoResults, "(empty)")
		vc.FilterLocations("")
		request = testingNextHeldLocationsRequest(t, held, "")
		want("an empty answer's refresh on its way", LocationsFeedNoticeNoResults, "(empty)")
		request.answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		want("an empty answer's failed refresh", LocationsFeedNoticeNoResults, "(empty)")

		// a first request that fails has no rows to keep
		other := NewLocationsViewControllerWithApi(t.Context(), api)
		defer other.Close()
		other.FilterLocations("")
		request = testingNextHeldLocationsRequest(t, held, "")
		request.answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		synctest.Wait()
		if notice, rows := testingLocationsShown(other); notice != LocationsFeedNoticeFailed || rows != "" {
			t.Fatalf("a failed first load: notice %q with rows %q, want %q and none", notice, rows, LocationsFeedNoticeFailed)
		}
	})
}

// The snapshot names the query it answers, as trimmed, and the request state.
func TestLocationsSnapshotQueryAndState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, held := testingHeldLocationsApi(t)
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()
		vc.FilterLocations("  sample ")
		request := testingNextHeldLocationsRequest(t, held, "sample")
		if snapshot := vc.GetSnapshot(); snapshot.Query != "sample" || snapshot.State != LocationsLoading {
			t.Fatalf("query %q state %q, want %q %q", snapshot.Query, snapshot.State, "sample", LocationsLoading)
		}
		request.answer <- testingHeldLocationsAnswer{body: locationsRequestBody("Alpha")}
		synctest.Wait()
		if snapshot := vc.GetSnapshot(); snapshot.Query != "sample" || snapshot.State != LocationsLoaded {
			t.Fatalf("query %q state %q, want %q %q", snapshot.Query, snapshot.State, "sample", LocationsLoaded)
		}
	})
}

// SetQuery asks when the query moved, as trimmed, or the last request failed,
// and nothing for the query the controller answers or is asking for: each
// showing of a list sets its box's query, and is the retry of a failure.
func TestLocationsSetQueryAsksWhenTheQueryMovedOrFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, held := testingHeldLocationsApi(t)
		vc := NewLocationsViewControllerWithApi(t.Context(), api)
		defer vc.Close()

		vc.SetQuery(" alpha ")
		request := testingNextHeldLocationsRequest(t, held, "alpha")
		vc.SetQuery("alpha")
		testingNoHeldLocationsRequest(t, held, "the query is on its way")
		request.answer <- testingHeldLocationsAnswer{body: locationsRequestBody("Alpha")}
		synctest.Wait()
		vc.SetQuery("alpha ")
		testingNoHeldLocationsRequest(t, held, "the controller answers the query")

		vc.SetQuery("beta")
		request = testingNextHeldLocationsRequest(t, held, "beta")
		request.answer <- testingHeldLocationsAnswer{err: errors.New("synthetic outage")}
		synctest.Wait()
		vc.SetQuery("beta")
		request = testingNextHeldLocationsRequest(t, held, "beta")
		request.answer <- testingHeldLocationsAnswer{body: locationsRequestBody("Beta")}
		synctest.Wait()

		// FilterLocations asks always: a refresh
		vc.FilterLocations("beta")
		request = testingNextHeldLocationsRequest(t, held, "beta")
		request.answer <- testingHeldLocationsAnswer{body: locationsRequestBody("Beta")}
		synctest.Wait()
	})
}
