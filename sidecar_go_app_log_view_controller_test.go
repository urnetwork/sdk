//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect"
)

func openTestGoAppLog(t *testing.T, ownerCtx context.Context, lineCount int) (*testGoAppLogApp, *testGoAppsSource) {
	t.Helper()
	source := newTestGoAppsSource(testGoApp(1, "notes"))
	source.logCounts[""] = lineCount
	app := newTestGoAppLogApp(t, ownerCtx, source)
	app.vc.Start()
	app.settle()
	return app, source
}

func TestGoAppLogEndsWithTheNewestLineAndFollowsIt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoAppLog(t, ownerCtx, 5000)
		defer app.vc.Close()
		snapshot := app.settle()
		first, last, count := app.held()
		connect.AssertEqual(t, int64(4999), last)
		connect.AssertEqual(t, last-first+1, int64(count))
		connect.AssertEqual(t, sidecarGoAppLogTailCount, snapshot.TailCount)
		connect.AssertEqual(t, true, snapshot.HasMore)
		connect.AssertEqual(t, true, snapshot.CanSearch)

		source.change(func(source *testGoAppsSource) { source.logCounts[""] = 5003 })
		source.tell(testGoAppKey(1), true)
		app.settle()
		_, last, _ = app.held()
		connect.AssertEqual(t, int64(5002), last)

		// up the log
		app.vc.LoadOlder()
		app.settle()
		older, _, _ := app.held()
		connect.AssertEqual(t, true, older < first)
	})
}

func TestGoAppLogOfAFewLinesIsWholeAndNoLogIsEmpty(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoAppLog(t, ownerCtx, 0)
		defer app.vc.Close()
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().Read.State)
		source.change(func(source *testGoAppsSource) { source.logCounts[""] = 3 })
		source.tell(testGoAppKey(1), true)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, 3, snapshot.TailCount)
		connect.AssertEqual(t, false, snapshot.HasMore)
		connect.AssertEqual(t, false, snapshot.CanSearch)
	})
}

func TestGoAppLogFindsLinesAndGoesBackToAll(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, _ := openTestGoAppLog(t, ownerCtx, 5000)
		defer app.vc.Close()
		app.vc.SetSearch("line 0012")
		snapshot := app.settle()
		connect.AssertEqual(t, "line 0012", snapshot.Search)
		_, last, count := app.held()
		connect.AssertEqual(t, int64(1299), last)
		connect.AssertEqual(t, 50, count)
		app.vc.LoadOlder()
		app.settle()
		first, _, count := app.held()
		connect.AssertEqual(t, int64(1200), first)
		connect.AssertEqual(t, 100, count)
		app.vc.SetSearch("nothing of the kind")
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadEmpty, snapshot.Read.State)
		connect.AssertEqual(t, true, snapshot.CanSearch)
		app.vc.SetSearch("")
		app.settle()
		_, last, _ = app.held()
		connect.AssertEqual(t, int64(4999), last)
	})
}

// The lines of one device are never shown as another's, not even for the moment
// its log is read.
func TestGoAppLogOfAnotherDeviceStartsWithNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoAppLog(t, ownerCtx, 40)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) {
			source.logErr = &sidecarReadError{offline: true}
		})
		app.vc.SetDevice("nas")
		snapshot := app.settle()
		connect.AssertEqual(t, "nas", snapshot.DeviceId)
		connect.AssertEqual(t, SidecarReadFailed, snapshot.Read.State)
		connect.AssertEqual(t, SidecarStaleOffline, snapshot.Read.Stale)
		connect.AssertEqual(t, 0, snapshot.TailCount)
		_, _, count := app.held()
		connect.AssertEqual(t, 0, count)

		source.change(func(source *testGoAppsSource) { source.logErr, source.logCounts["nas"] = nil, 7 })
		app.vc.Refresh()
		app.settle()
		_, last, count := app.held()
		connect.AssertEqual(t, int64(6), last)
		connect.AssertEqual(t, 7, count)
	})
}
