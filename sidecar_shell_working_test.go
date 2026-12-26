//go:build !ios_extension && !sidecar_page

package sdk

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// The tabs whose icon moves, in the bar's order.
func testShellMoving(vc *SidecarShellViewController) string {
	synctest.Wait()
	moving := ""
	for _, tab := range vc.GetSnapshot().Tabs.getAll() {
		if tab.Working {
			moving += tab.Id + " "
		}
	}
	return moving
}

// A shell that is open over owner.
func testShellOver(t *testing.T, vc *SidecarShellViewController, source *testShellSource, owner sidecarShellOwner) {
	t.Helper()
	vc.Start()
	source.answer(t, true, nil)
	vc.attach(owner)
	synctest.Wait()
}

func TestSidecarShellMovesTheIconsOfBotAndBurner(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{}
		testShellOver(t, vc, source, owner)
		connect.AssertEqual(t, testShellMoving(vc), "")
		owner.working.bot(true)
		connect.AssertEqual(t, testShellMoving(vc), "bot ")
		owner.working.burner(true)
		connect.AssertEqual(t, testShellMoving(vc), "burner bot ")
		time.Sleep(time.Minute)
		connect.AssertEqual(t, testShellMoving(vc), "burner bot ")
		// one that worked for longer than the hold ends at once
		version := vc.GetSnapshot().Version
		owner.working.bot(true)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Version, version)
		time.Sleep(defaultSidecarShellSettings().WorkingHold)
		owner.working.bot(false)
		connect.AssertEqual(t, testShellMoving(vc), "burner ")
		owner.working.burner(false)
		connect.AssertEqual(t, testShellMoving(vc), "")
	})
}

// A yes shows for a second, however short it was. Another within it shows for a second from then.
func TestSidecarShellHoldsAMovingIcon(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{}
		testShellOver(t, vc, source, owner)
		hold := defaultSidecarShellSettings().WorkingHold
		connect.AssertEqual(t, hold, time.Second)
		arrives := func() {
			owner.working.burner(true)
			owner.working.burner(false)
		}
		arrives()
		connect.AssertEqual(t, testShellMoving(vc), "burner ")
		time.Sleep(hold - time.Millisecond)
		connect.AssertEqual(t, testShellMoving(vc), "burner ")
		time.Sleep(time.Millisecond)
		connect.AssertEqual(t, testShellMoving(vc), "")

		arrives()
		time.Sleep(hold / 2)
		arrives()
		time.Sleep(hold - time.Millisecond)
		connect.AssertEqual(t, testShellMoving(vc), "burner ")
		time.Sleep(time.Millisecond)
		connect.AssertEqual(t, testShellMoving(vc), "")

		// one that begins again within it goes on past it
		arrives()
		time.Sleep(hold / 2)
		owner.working.burner(true)
		time.Sleep(5 * hold)
		connect.AssertEqual(t, testShellMoving(vc), "burner ")
		owner.working.burner(false)
		connect.AssertEqual(t, testShellMoving(vc), "")
	})
}

// Hidden, both icons are still at once and nothing is listened to; shown again, they are heard anew.
func TestSidecarShellIsStillWhileTheAppIsHidden(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{}
		testShellOver(t, vc, source, owner)
		connect.AssertEqual(t, owner.workingSubs, 1)
		vc.SetForeground(true)
		synctest.Wait()
		connect.AssertEqual(t, owner.workingSubs, 1)
		before := owner.working
		before.bot(true)
		before.burner(true)
		before.burner(false)
		connect.AssertEqual(t, testShellMoving(vc), "burner bot ")
		vc.SetForeground(false)
		connect.AssertEqual(t, testShellMoving(vc), "")
		connect.AssertEqual(t, owner.workingSubs, 0)
		connect.AssertEqual(t, owner.subs, 1)
		// what was still on its way moves nothing, nor does the end of its hold
		before.bot(true)
		time.Sleep(2 * time.Second)
		connect.AssertEqual(t, testShellMoving(vc), "")
		vc.SetForeground(true)
		vc.SetForeground(true)
		connect.AssertEqual(t, testShellMoving(vc), "")
		connect.AssertEqual(t, owner.workingSubs, 1)
		owner.working.bot(true)
		connect.AssertEqual(t, testShellMoving(vc), "bot ")

		// a Sidecar attached while the app is hidden is heard once it is shown
		vc.SetForeground(false)
		next := &testShellOwner{}
		vc.attach(next)
		synctest.Wait()
		connect.AssertEqual(t, next.workingSubs, 0)
		vc.SetForeground(true)
		synctest.Wait()
		connect.AssertEqual(t, next.workingSubs, 1)
		connect.AssertEqual(t, owner.workingSubs, 0)
	})
}

// An agent that waits for the person puts a dot on Bot's tab alone, which moves nothing and goes at once: when it was
// answered, while the app is hidden, and with the Sidecar.
func TestSidecarShellPutsADotOnBotWhileAnAgentWaits(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		dots := func() string {
			synctest.Wait()
			dotted := ""
			for _, tab := range vc.GetSnapshot().Tabs.getAll() {
				if tab.NeedsYou {
					dotted += tab.Id + " "
				}
			}
			return dotted
		}
		owner := &testShellOwner{}
		testShellOver(t, vc, source, owner)
		connect.AssertEqual(t, dots(), "")
		owner.working.botNeedsYou(true)
		connect.AssertEqual(t, dots(), "bot ")
		connect.AssertEqual(t, testShellMoving(vc), "")
		owner.working.botNeedsYou(false)
		connect.AssertEqual(t, dots(), "")

		before := owner.working
		before.botNeedsYou(true)
		vc.SetForeground(false)
		connect.AssertEqual(t, dots(), "")
		before.botNeedsYou(true)
		connect.AssertEqual(t, dots(), "")
		vc.SetForeground(true)
		connect.AssertEqual(t, dots(), "")
		owner.working.botNeedsYou(true)
		connect.AssertEqual(t, dots(), "bot ")
		vc.attach(nil)
		connect.AssertEqual(t, dots(), "")
	})
}

func TestSidecarShellMovesNothingOfASidecarThatLeft(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{}
		testShellOver(t, vc, source, owner)
		owner.working.bot(true)
		connect.AssertEqual(t, testShellMoving(vc), "bot ")
		vc.attach(nil)
		connect.AssertEqual(t, testShellMoving(vc), "")
		owner.working.bot(true)
		connect.AssertEqual(t, testShellMoving(vc), "")
		connect.AssertEqual(t, owner.workingSubs, 0)

		vc.attach(owner)
		synctest.Wait()
		owner.working.bot(true)
		connect.AssertEqual(t, testShellMoving(vc), "bot ")
		vc.Stop()
		connect.AssertEqual(t, testShellMoving(vc), "")
		connect.AssertEqual(t, owner.workingSubs, 0)
		vc.SetForeground(false)
		vc.SetForeground(true)
		synctest.Wait()
		connect.AssertEqual(t, owner.workingSubs, 0)
		vc.Start()
		synctest.Wait()
		connect.AssertEqual(t, owner.workingSubs, 1)
		// the shell closes with the sign-in
		owner.working.bot(true)
		source.signIn(0)
		vc.RefreshAvailability()
		connect.AssertEqual(t, testShellMoving(vc), "")
	})
}

// Early access draws the same icons over the explainers, and they are still.
func TestSidecarShellIsStillInEarlyAccess(t *testing.T) {
	state := &sidecarShellState{gate: testShellPreview, botWorking: true, burnerWorking: true}
	snapshot := state.snapshot(1)
	connect.AssertEqual(t, snapshot.Tabs.Len(), 5)
	for _, tab := range snapshot.Tabs.getAll() {
		connect.AssertEqual(t, tab.Working, false)
	}
	state.gate = testShellOpen
	moving := 0
	for _, tab := range state.snapshot(1).Tabs.getAll() {
		if tab.Working {
			moving += 1
		}
	}
	connect.AssertEqual(t, moving, 2)
}
