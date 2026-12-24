//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// The indicator says that work is kept whenever a folder is, and that nothing is left behind only when the review and
// the folders were read and there is nothing. Folders that can't be read are told as that (owner decision 1273).
func TestSidecarLeftOpenTellsOfKeptWork(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource()
		screen := openTestLeftOpen(t, ownerCtx, source)
		defer screen.Close()
		tells := func(what string, want string) {
			t.Helper()
			snapshot := screen.settled()
			if said := fmt.Sprintf("%q %d of %d open, nothing left %t", snapshot.KeptId, snapshot.KeptCount, snapshot.OpenCount, snapshot.NothingLeft); said != want {
				t.Errorf("%s: %s, not %s", what, said, want)
			}
		}
		unread := errors.New("a folder doesn't read")

		tells("nothing anywhere", `"none" 0 of 0 open, nothing left true`)
		source.holds(true)
		tells("a message that waits", `"none" 0 of 0 open, nothing left false`)
		source.holds(false)
		tells("no more message", `"none" 0 of 0 open, nothing left true`)
		source.set(func(source *testLeftOpenSource) { source.kept = 2 })
		tells("kept by itself, without news", `"kept" 2 of 0 open, nothing left false`)
		source.changes(testLeftOpenItem("w1"))
		tells("kept beside work that is open", `"kept" 2 of 1 open, nothing left false`)
		source.set(func(source *testLeftOpenSource) { source.keptErr = unread })
		tells("kept, and then unread", `"kept" 2 of 1 open, nothing left false`)
		source.set(func(source *testLeftOpenSource) { source.kept, source.keptErr = 0, nil })
		tells("no more kept", `"none" 0 of 1 open, nothing left false`)
		source.changes()
		tells("nothing open or kept", `"none" 0 of 0 open, nothing left true`)
		source.set(func(source *testLeftOpenSource) { source.keptErr = unread })
		tells("unread", `"unread" 0 of 0 open, nothing left false`)
		source.set(func(source *testLeftOpenSource) { source.keptErr = &sidecarReadError{state: SidecarReadUnavailable} })
		tells("no Bot", `"" 0 of 0 open, nothing left false`)

		// a review that can't be read is no word for nothing either, and the folders are told all the same
		source.set(func(source *testLeftOpenSource) { source.keptErr, source.readErr = nil, errors.New("no review") })
		source.changes()
		tells("a review that doesn't read", `"none" 0 of 0 open, nothing left false`)
		source.set(func(source *testLeftOpenSource) { source.kept = 1 })
		tells("kept, and a review that doesn't read", `"kept" 1 of 0 open, nothing left false`)
	})
}

// A start says nothing before it knows, one failure alone isn't told, and much news neither puts the read off nor
// makes it many.
func TestSidecarLeftOpenReadsKeptWorkAtItsPace(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource()
		source.keptDelay = time.Second
		source.keptErr = errors.New("not looked into yet")
		screen := openTestLeftOpen(t, ownerCtx, source)
		defer screen.Close()
		says := func(wait time.Duration, keptId string, nothingLeft bool) {
			t.Helper()
			time.Sleep(wait)
			if snapshot := screen.GetSnapshot(); snapshot.KeptId != keptId || snapshot.NothingLeft != nothingLeft {
				t.Errorf("after %s: %q, nothing left %t", wait, snapshot.KeptId, snapshot.NothingLeft)
			}
		}
		says(500*time.Millisecond, SidecarLeftOpenKeptUnknown, false)
		says(time.Second, SidecarLeftOpenKeptUnknown, false)
		source.set(func(source *testLeftOpenSource) { source.keptErr = nil })
		says(5*time.Second, SidecarLeftOpenKeptNone, true)

		screen.Stop()
		screen.Start()
		says(500*time.Millisecond, SidecarLeftOpenKeptUnknown, false)
		says(time.Second, SidecarLeftOpenKeptNone, true)

		source.set(func(source *testLeftOpenSource) { source.keptReads, source.kept = 0, 1 })
		for range 40 {
			source.changes()
			time.Sleep(100 * time.Millisecond)
		}
		says(0, SidecarLeftOpenKeptWork, false)
		source.set(func(source *testLeftOpenSource) {
			if source.keptReads < 1 || 5 < source.keptReads {
				t.Errorf("4 seconds of news: %d reads", source.keptReads)
			}
		})
	})
}
