//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The pages of a Go app that another device runs: its log from afar, and its start
// there from an app, or a page, that doesn't run it.

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Another device's log is read again while somebody looks, since no news of its lines
// comes by itself, and one that is off shows when its log ended.
func TestGoAppLogOfAnotherDeviceGoesOnWhileItShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoAppLog(t, ownerCtx, 40)
		defer app.vc.Close()
		reads := func() (count int) {
			source.change(func(source *testGoAppsSource) { count = source.logReadCount })
			return count
		}
		app.settle()
		before := reads()
		time.Sleep(10 * time.Minute)
		connect.AssertEqual(t, before, reads())

		source.change(func(source *testGoAppsSource) { source.logCounts["nas"] = 3 })
		app.vc.SetDevice("nas")
		connect.AssertEqual(t, int64(0), app.settle().AsOfMillis)
		source.change(func(source *testGoAppsSource) { source.logCounts["nas"] = 5 })
		app.settle()
		_, last, _ := app.held()
		connect.AssertEqual(t, int64(4), last)

		source.change(func(source *testGoAppsSource) { source.logAsOfMillis = 7000 })
		connect.AssertEqual(t, int64(7000), app.settle().AsOfMillis)
		// this device's own log is never of another time
		source.change(func(source *testGoAppsSource) { source.logAsOfMillis = 0 })
		app.vc.SetDevice("")
		connect.AssertEqual(t, int64(0), app.settle().AsOfMillis)

		app.vc.SetDevice("nas")
		app.settle()
		app.vc.Stop()
		app.settle()
		before = reads()
		time.Sleep(10 * time.Minute)
		connect.AssertEqual(t, before, reads())
	})
}

// A Go app that doesn't run here, or whose page is a browser's, starts on another device.
// A file that has never run shows on that card what it may do and what changed; the one
// yes takes what is ticked there, and nothing that was ticked for another file.
func TestGoAppStartsOnAnotherDeviceWithItsReview(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) { page.inPage = true })
		defer app.vc.Close()
		reviewOf := func(digest string) *sidecarGoAppReview {
			return &sidecarGoAppReview{
				digest: digest, areas: []string{"evs"}, rebuilt: true,
				changes:     []*sidecarGoAppChange{{path: "main.go", kindId: SidecarGoAppChangeChanged, before: "a\n", after: "b\n"}},
				permissions: []*sidecarGoAppPermission{{key: "one", area: "evs", thing: "ur://files.example/recipes", accessId: SidecarGoAppAccessRead}},
			}
		}
		placesOf := func(digest string, reviewDigest string) *sidecarGoAppPlaces {
			return &sidecarGoAppPlaces{digest: digest, review: reviewOf(reviewDigest), places: []*sidecarGoAppPlace{
				{deviceId: "nas", deviceName: "nas", placeId: SidecarGoAppPlaceDevice, online: true},
			}}
		}
		source.change(func(source *testGoAppsSource) { source.heldPlaces = placesOf("p1", "r1") })
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.CanRunOn)
		connect.AssertEqual(t, false, snapshot.RunsHere)
		app.vc.OpenPlaces(true)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Places.RunsHere)
		connect.AssertEqual(t, "r1", snapshot.Places.Review.Digest)
		connect.AssertEqual(t, false, snapshot.Places.Review.Permissions.Get(0).Kept)
		app.vc.OpenChange("main.go", true)
		app.vc.KeepPermission("one", true)
		app.vc.KeepPermission("another", true)
		app.vc.PickPlace("nas")
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Places.Review.Permissions.Get(0).Kept)
		connect.AssertEqual(t, true, snapshot.Places.Review.Changes.Get(0).Lines != nil)

		// another file was built meanwhile: nothing stays ticked for it
		source.change(func(source *testGoAppsSource) { source.heldPlaces = placesOf("p2", "r2") })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, "r2", snapshot.Places.Review.Digest)
		connect.AssertEqual(t, false, snapshot.Places.Review.Permissions.Get(0).Kept)
		app.vc.RunOn("nas", "p1")
		app.settle()
		connect.AssertEqual(t, "", source.asked())
		app.vc.KeepPermission("one", true)
		app.vc.PickPlace("nas")
		app.settle()
		app.vc.RunOn("nas", "p2")
		snapshot = app.settle()
		connect.AssertEqual(t, "run on nas p2 one", source.asked())
		connect.AssertEqual(t, true, snapshot.Places == nil)
	})
}

// One card at a time has a review: opening the other closes the first, with its ticks.
func TestGoAppHasOneReviewAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		review := &sidecarGoAppReview{digest: "r1", rebuilt: true, permissions: []*sidecarGoAppPermission{{key: "one", area: "mail", accessId: SidecarGoAppAccessAllow}}}
		source.change(func(source *testGoAppsSource) {
			source.heldReview = review
			source.heldPlaces = &sidecarGoAppPlaces{digest: "p1", review: review, places: []*sidecarGoAppPlace{
				{deviceId: "nas", deviceName: "nas", placeId: SidecarGoAppPlaceDevice, online: true},
			}}
		})
		app.settle()
		app.vc.Run()
		app.settle()
		app.vc.KeepPermission("one", true)
		connect.AssertEqual(t, true, app.settle().Review.Permissions.Get(0).Kept)
		app.vc.OpenPlaces(true)
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.Review == nil)
		connect.AssertEqual(t, false, snapshot.Places.Review.Permissions.Get(0).Kept)
		app.vc.KeepPermission("one", true)
		app.settle()
		app.vc.Run()
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Places == nil)
		connect.AssertEqual(t, false, snapshot.Review.Permissions.Get(0).Kept)
		connect.AssertEqual(t, "", source.asked())
	})
}
