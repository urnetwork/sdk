//go:build !ios_extension && !js && !ios && !android

package sdk

// What the page of a deleted network costs: one count before its button, a small snapshot, and a burst of changes as a few
// calls that count nothing again.

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
)

func TestSidecarDeletedNetworkCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestDeletedSource(sidecarDeletedNetwork{id: "a", name: "atlas"})
		page, shows := testDeletedPage(t, ownerCtx, source)
		shows(SidecarDeletedNetworkOffer, "a")
		if encoded, _ := json.Marshal(page.GetSnapshot()); 512 < len(encoded) {
			t.Errorf("the page crosses as %d B", len(encoded))
		}
		calls := 0
		sub := page.AddListener(testDeletedChanged(func() { calls += 1 }))
		defer sub.Close()
		version := page.GetSnapshot().Version
		for i := range 1000 {
			func() {
				source.stateLock.Lock()
				defer source.stateLock.Unlock()
				source.kept = []sidecarDeletedNetwork{{id: "a", name: fmt.Sprint(i % 7)}}
			}()
			for _, changed := range source.listeners.Get() {
				changed()
			}
		}
		synctest.Wait()
		sidecarViewSettle()
		if 4 < calls || page.GetSnapshot().Version == version || page.GetSnapshot().NetworkName != fmt.Sprint(999%7) {
			t.Errorf("%d calls for a burst, %+v", calls, *page.GetSnapshot())
		}
		if source.countCount != 1 {
			t.Errorf("%d counts", source.countCount)
		}
		// nothing new costs the app nothing
		calls = 0
		for range 1000 {
			page.Dismiss("b")
			page.Erase("b")
		}
		sidecarViewSettle()
		if calls != 0 {
			t.Errorf("%d calls for nothing new", calls)
		}
	})
}

type testDeletedChanged func()

// See SidecarDeletedNetworkListener.
func (self testDeletedChanged) DeletedNetworkChanged() { self() }
