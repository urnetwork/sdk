//go:build !ios_extension && !sidecar_page

package sdk

// What the shell costs. It is on screen for as long as the app is, so a badge
// that counts up is one of the most frequent changes there are. Counts are
// asserted, time is not.

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testShellApp struct {
	*sidecarTestApp[SidecarShellSnapshot]
}

func (self testShellApp) ShellChanged() {
	self.changed()
}

func newTestShellApp(t *testing.T, vc *SidecarShellViewController) testShellApp {
	t.Helper()
	app := testShellApp{&sidecarTestApp[SidecarShellSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarShellSnapshot) int64 { return snapshot.Version },
		apply:     func(snapshot *SidecarShellSnapshot) {},
	}}
	vc.AddListener(app)
	return app
}

// The bar draws before any read is made or answered.
func TestSidecarShellPerfOpens(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		app := newTestShellApp(t, vc)
		source.quiet(t)
		connect.AssertEqual(t, app.read().Tabs.Len(), 4)
		vc.Start()
		connect.AssertEqual(t, app.read().Tabs.Len(), 4)
		source.answer(t, true, nil)
		sidecarViewSettle()
		connect.AssertEqual(t, app.read().Tabs.Len(), 5)
		if 3 < app.calls() {
			t.Errorf("opening told the app %d times", app.calls())
		}
	})
}

// 1,000 counts in a second reach the app as a few calls, the last one with the
// last count, and none after the controller closed.
func TestSidecarShellPerfBurst(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		app := newTestShellApp(t, vc)
		owner := &testShellOwner{barKnown: true}
		vc.Start()
		vc.attach(owner)
		source.answer(t, true, nil)
		sidecarViewSettle()
		callCount, readCount := app.calls(), owner.reads
		for i := range 1000 {
			owner.changed.unread(sidecarShellUnread{support: testShellCount(int64(i % 98))})
			time.Sleep(time.Millisecond)
		}
		owner.changed.unread(sidecarShellUnread{support: testShellCount(98)})
		sidecarViewSettle()
		connect.AssertEqual(t, testShellBadge(app.read(), "support"), int64(98))
		connect.AssertEqual(t, owner.reads, readCount)
		callCount = app.calls() - callCount
		t.Logf("1,000 counts in a second: %d calls", callCount)
		if 64 < callCount {
			t.Errorf("1,000 counts in a second told the app %d times", callCount)
		}

		callCount = app.calls()
		vc.Close()
		owner.changed.unread(sidecarShellUnread{support: testShellCount(1)})
		sidecarViewSettle()
		connect.AssertEqual(t, app.calls(), callCount)
	})
}

// A badge's change costs the same with 10 skipped repos on the bar as with
// 1,000.
func TestSidecarShellPerfUpdate(t *testing.T) {
	costOf := func(repoCount int) (cost sidecarUpdateCost) {
		testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
			names := []string{}
			for i := range repoCount {
				names = append(names, fmt.Sprintf("repo-%d", i))
			}
			owner := &testShellOwner{barAnswer: sidecarShellBarState{kindId: "skipped", repoCount: int64(repoCount), skippedRepoNames: names}, barKnown: true}
			vc.Start()
			vc.attach(owner)
			source.answer(t, true, nil)
			sidecarViewSettle()
			version := vc.GetSnapshot().Version
			cost = measureSidecarUpdate(t, func(i int) {
				owner.changed.unread(sidecarShellUnread{burner: testShellCount(int64(i%2 + 1))})
				synctest.Wait()
				version = vc.GetSnapshotSince(version).Version
			})
		})
		return
	}
	checkSidecarUpdateCost(t, "a badge", costOf(10), costOf(1000))
}
