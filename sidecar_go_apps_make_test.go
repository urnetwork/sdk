//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A person who has none yet is offered one, and gets it with its key.
func TestGoAppIsMadeAndListed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource()
		source.actDelay = time.Second
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		connect.AssertEqual(t, false, app.settle().CanMake)
		app.vc.MakeGoApp("early")
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadEmpty, snapshot.Read.State)
		connect.AssertEqual(t, true, snapshot.CanMake)
		connect.AssertEqual(t, true, snapshot.Make == nil)

		app.vc.MakeGoApp("  ")
		app.vc.MakeGoApp(" notes\n")
		sidecarViewWait(ownerCtx, 100*time.Millisecond)
		connect.AssertEqual(t, SidecarGoAppMake{Name: "notes", Making: true}, *app.vc.GetSnapshot().Make)
		// neither a second press nor closing the sheet changes the one that is out
		app.vc.MakeGoApp("notes")
		app.vc.DismissMake()
		snapshot = app.settle()
		connect.AssertEqual(t, "make notes", source.asked())
		connect.AssertEqual(t, SidecarGoAppMake{Name: "notes", Key: testGoAppKey(1)}, *snapshot.Make)
		connect.AssertEqual(t, "not_running:notes:not_built", app.shown())
		app.vc.DismissMake()
		connect.AssertEqual(t, true, app.settle().Make == nil)
	})
}

func TestGoAppThatIsNotMadeSaysWhy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource(testGoApp(1, "notes"))
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		for _, each := range []struct {
			err     error
			errorId string
			text    string
		}{
			{&sidecarGoAppRefusal{id: SidecarGoAppErrorExists}, SidecarGoAppErrorExists, ""},
			{&sidecarGoAppRefusal{id: SidecarGoAppErrorFailed, text: "evs: \u202eno"}, SidecarGoAppErrorFailed, "evs: no"},
			{&sidecarReadError{offline: true}, SidecarStaleOffline, ""},
			{errors.New("internal"), SidecarGoAppErrorFailed, ""},
		} {
			source.change(func(source *testGoAppsSource) { source.actErr = each.err })
			app.vc.MakeGoApp("board")
			snapshot := app.settle()
			connect.AssertEqual(t, SidecarGoAppMake{Name: "board", ErrorId: each.errorId, ErrorText: each.text}, *snapshot.Make)
			connect.AssertEqual(t, 1, snapshot.Count)
		}
		// the next try clears it
		source.change(func(source *testGoAppsSource) { source.actErr = nil })
		app.vc.MakeGoApp("board")
		connect.AssertEqual(t, SidecarGoAppMake{Name: "board", Key: testGoAppKey(2)}, *app.settle().Make)
	})
}

// It goes on when the page closes, and nothing is made for a member who left.
func TestGoAppMakeOutlivesThePageAndNotTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource(testGoApp(1, "notes"))
		source.actDelay = time.Second
		app := newTestGoAppsApp(t, ownerCtx, source)
		app.vc.Start()
		app.settle()
		app.vc.MakeGoApp("board")
		sidecarViewWait(ownerCtx, 100*time.Millisecond)
		app.vc.Close()
		sidecarViewSettle()
		source.change(func(source *testGoAppsSource) { connect.AssertEqual(t, 2, len(source.pages)) })

		again := newTestGoAppsApp(t, ownerCtx, source)
		defer again.vc.Close()
		again.vc.Start()
		again.settle()
		source.change(func(source *testGoAppsSource) { source.left = true })
		again.vc.MakeGoApp("late")
		snapshot := again.settle()
		connect.AssertEqual(t, "make board", source.asked())
		connect.AssertEqual(t, true, snapshot.Make == nil)
		connect.AssertEqual(t, false, snapshot.CanMake)
	})
}

func TestGoAppIsNotOfferedWhereNoneCanBe(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource()
		source.err = errSidecarViewNotBuilt()
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, false, app.settle().CanMake)
		app.vc.MakeGoApp("notes")
		app.settle()
		connect.AssertEqual(t, "", source.asked())
	})
}
