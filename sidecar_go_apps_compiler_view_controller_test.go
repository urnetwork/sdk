//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect"
)

// An app that shows what the compiler takes.
type testGoCompilerApp struct {
	*sidecarTestApp[SidecarGoCompilerSnapshot]
	vc *SidecarGoCompilerViewController
}

func newTestGoCompilerApp(t *testing.T, ownerCtx context.Context, source *testGoAppsSource) *testGoCompilerApp {
	t.Helper()
	vc := newSidecarGoCompilerViewController(ownerCtx, source, defaultSidecarViewSettings())
	self := &testGoCompilerApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarGoCompilerSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarGoCompilerSnapshot) int64 { return snapshot.Version },
		apply:     func(snapshot *SidecarGoCompilerSnapshot) {},
	}
	vc.AddListener(self)
	return self
}

func (self *testGoCompilerApp) GoCompilerChanged() {
	self.changed()
}

func (self *testGoCompilerApp) settle() *SidecarGoCompilerSnapshot {
	self.t.Helper()
	return settleTestGoApp(self.sidecarTestApp)
}

// What it takes stands there until the person frees it, and comes back with the
// next build.
func TestGoAppCompilerPlaceIsFreed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource(testGoApp(1, "notes"))
		source.keptByteCount = 179000000
		source.did = func(source *testGoAppsSource, act string) { source.keptByteCount = 0 }
		app := newTestGoCompilerApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, int64(179000000), snapshot.KeptByteCount)
		connect.AssertEqual(t, true, snapshot.CanRemove)

		app.vc.Remove()
		snapshot = app.settle()
		connect.AssertEqual(t, "remove compiler", source.asked())
		connect.AssertEqual(t, SidecarReadEmpty, snapshot.Read.State)
		connect.AssertEqual(t, int64(0), snapshot.KeptByteCount)
		connect.AssertEqual(t, false, snapshot.CanRemove)
		// there is nothing left to free
		app.vc.Remove()
		app.settle()
		connect.AssertEqual(t, "remove compiler", source.asked())

		source.change(func(source *testGoAppsSource) { source.keptByteCount = 180000000 })
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, int64(180000000), app.settle().KeptByteCount)
	})
}

// While something is built it stays, and the row says why.
func TestGoAppCompilerPlaceStaysWhileOneIsBuilt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource()
		source.keptByteCount = 179000000
		source.actErr = &sidecarGoAppRefusal{id: SidecarGoAppErrorNotAllowed, text: "a Go app is being built"}
		app := newTestGoCompilerApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Remove()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarGoAppErrorNotAllowed, snapshot.ErrorId)
		connect.AssertEqual(t, int64(179000000), snapshot.KeptByteCount)
		connect.AssertEqual(t, false, snapshot.Removing)
		connect.AssertEqual(t, true, snapshot.CanRemove)
	})
}

// Where Go apps are built in no app, there is no row.
func TestGoAppCompilerPlaceIsLeftOutWhereNothingIsBuilt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestGoAppsSource()
		source.err = errSidecarViewNotBuilt()
		app := newTestGoCompilerApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Read.State)
		connect.AssertEqual(t, false, snapshot.CanRemove)
	})
}
