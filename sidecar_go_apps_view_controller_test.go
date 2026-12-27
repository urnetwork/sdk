//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
)

func TestGoAppsReadNothingUntilShownThenEachWithItsState(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		notBuilt, notRun := testGoApp(1, "draft"), testGoApp(2, "notes")
		notBuilt.file = nil
		running, waiting := testGoApp(3, "board"), testGoApp(4, "inbox")
		running.runs = []*sidecarGoAppRun{testGoAppRun("nas", SidecarGoAppStateRunning), testGoAppRun("", SidecarGoAppStateStopped)}
		running.runs[0].names = []*sidecarGoAppName{
			{host: "board.home.ur.example", url: "https://board.home.ur.example/", audienceId: SidecarBridgeAudienceMembers},
			{host: "api.home.ur.example", url: "https://api.home.ur.example/", audienceId: SidecarBridgeAudienceMembers},
		}
		waiting.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
		waiting.questions = []*sidecarGoAppQuestion{{key: "q1", digest: "d1", kindId: SidecarGoAppAskUse, thisDevice: true, area: "mail"}}
		failed := testGoApp(5, "sync")
		failed.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateFailed)}
		source := newTestGoAppsSource(notBuilt, notRun, running, waiting, failed)
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		connect.AssertEqual(t, SidecarReadLoading, app.settle().Read.State)
		connect.AssertEqual(t, 0, source.readCount+source.openCount)

		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, "needs_you:inbox:waiting running:board:running not_running:sync:failed not_running:notes:not_run not_running:draft:not_built", app.shown())
		connect.AssertEqual(t, 5, snapshot.Count)
		connect.AssertEqual(t, 1, snapshot.NeedsYouCount)
		connect.AssertEqual(t, SidecarSizeSmall, snapshot.Size)
		connect.AssertEqual(t, 0, snapshot.Groups.Len())
		connect.AssertEqual(t, false, snapshot.CanSearch)
		board := app.holder.rows[1]
		connect.AssertEqual(t, false, board.OnThisDevice)
		connect.AssertEqual(t, "nas", board.DeviceNames.Get(0))
		connect.AssertEqual(t, "board.home.ur.example", board.Host)
		connect.AssertEqual(t, 1, board.MoreHostCount)

		app.vc.Stop()
		app.settle()
		connect.AssertEqual(t, 0, source.openCount)
	})
}

func TestGoAppsNoneIsEmptyAndAnOlderAppSaysUnavailable(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource()
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().Read.State)

		source.change(func(source *testGoAppsSource) { source.err = errSidecarViewNotBuilt() })
		app.vc.Refresh()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Read.State)
		connect.AssertEqual(t, 0, snapshot.Count)
	})
}

func TestGoAppsHearAChangeAndNotALineOfALog(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource(testGoApp(1, "notes"))
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
		})
		source.tell(testGoAppKey(1), true)
		app.settle()
		connect.AssertEqual(t, 1, source.readCount)
		source.tell(testGoAppKey(1), false)
		app.settle()
		connect.AssertEqual(t, 2, source.readCount)
		connect.AssertEqual(t, "running:notes:running", app.shown())
	})
}

func TestGoAppsAMediumListHasGroupsAndALargeOneASearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		apps := []*sidecarGoApp{}
		for i := range 150 {
			app := testGoApp(i+1, fmt.Sprintf("app-%03d", i+1))
			if i < 20 {
				app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
				app.runs[0].idle = i == 0
			}
			apps = append(apps, app)
		}
		source := newTestGoAppsSource(apps[:30]...)
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSizeMedium, snapshot.Size)
		connect.AssertEqual(t, false, snapshot.CanSearch)
		connect.AssertEqual(t, 30, snapshot.List.Count)
		connect.AssertEqual(t, 3, snapshot.Groups.Len())
		connect.AssertEqual(t, SidecarGoAppGroup{Id: SidecarGoAppGroupNeedsYou, Count: 1, Urgent: true}, *snapshot.Groups.Get(0))
		connect.AssertEqual(t, SidecarGoAppGroup{Id: SidecarGoAppGroupRunning, Count: 19}, *snapshot.Groups.Get(1))
		connect.AssertEqual(t, SidecarGoAppGroup{Id: SidecarGoAppGroupNotRunning, Count: 10}, *snapshot.Groups.Get(2))

		source.change(func(source *testGoAppsSource) {
			for _, app := range apps[30:] {
				source.pages = append(source.pages, testGoAppPageOf(app))
			}
		})
		source.tell("", false)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarSizeLarge, snapshot.Size)
		connect.AssertEqual(t, true, snapshot.CanSearch)
		connect.AssertEqual(t, 50, snapshot.List.Count)
		app.vc.LoadOlder()
		connect.AssertEqual(t, 100, app.settle().List.Count)

		app.vc.SetSearch(" APP-14")
		snapshot = app.settle()
		connect.AssertEqual(t, 10, snapshot.Found)
		connect.AssertEqual(t, 150, snapshot.Count)
		connect.AssertEqual(t, SidecarSizeLarge, snapshot.Size)
		app.vc.SetSearch("")
		connect.AssertEqual(t, 50, app.settle().List.Count)
		connect.AssertEqual(t, 2, source.readCount)
	})
}

func TestGoAppsKeepTheListWhenOfflineAndLoseItWithTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource(testGoApp(1, "notes"))
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.change(func(source *testGoAppsSource) { source.err = &sidecarReadError{offline: true} })
		app.vc.Refresh()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarStaleOffline, snapshot.Read.Stale)
		connect.AssertEqual(t, "not_running:notes:not_run", app.shown())

		source.change(func(source *testGoAppsSource) { source.err, source.left = errors.New("refused"), true })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.Read.State)
		connect.AssertEqual(t, 0, snapshot.Count)
		connect.AssertEqual(t, "", app.shown())
	})
}

// A device that is off says how it was, with the time.
func TestGoAppsOnADeviceThatIsOffKeepTheirLastStateWithItsTime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		away := testGoApp(1, "notes")
		away.runs = []*sidecarGoAppRun{testGoAppRun("nas", SidecarGoAppStateRunning)}
		away.runs[0].online, away.runs[0].seenAtMillis = false, 7000
		app := newTestGoAppsApp(t, ownerCtx, newTestGoAppsSource(away))
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, SidecarGoAppStateRunning, app.holder.rows[0].StateId)
		connect.AssertEqual(t, int64(7000), app.holder.rows[0].SeenAtMillis)
	})
}
