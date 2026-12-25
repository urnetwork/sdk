//go:build !ios_extension && !js && !ios && !android

package sdk

// The page of a deleted account or team over a scripted source, and the source of a computer over a scripted daemon.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
)

type testDeletedSource struct {
	stateLock sync.Mutex
	kept      []sidecarDeletedNetwork
	erased    []string
	done      []func(err error)
	listeners *connect.CallbackList[func()]
	// answers a count, at once where it is nil
	count func(ctx context.Context) (*sidecarUnsavedSessions, error)
	// how many counts were asked for
	countCount int
}

func newTestDeletedSource(kept ...sidecarDeletedNetwork) *testDeletedSource {
	return &testDeletedSource{kept: kept, listeners: connect.NewCallbackList[func()]()}
}

func (self *testDeletedSource) networks() []sidecarDeletedNetwork {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.kept)
}

func (self *testDeletedSource) unsaved(ctx context.Context, id string) (*sidecarUnsavedSessions, error) {
	count := func() func(ctx context.Context) (*sidecarUnsavedSessions, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.countCount += 1
		return self.count
	}()
	if count == nil {
		return &sidecarUnsavedSessions{}, nil
	}
	return count(ctx)
}

func (self *testDeletedSource) erase(id string, done func(err error)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.erased = append(self.erased, id)
	self.done = append(self.done, done)
	for i := range self.kept {
		if self.kept[i].id == id {
			self.kept[i].erase = sidecarDeletedNetworkEraseRuns
		}
	}
}

func (self *testDeletedSource) listen(changed func()) (stop func()) {
	id := self.listeners.Add(changed)
	return func() { self.listeners.Remove(id) }
}

// The source says other networks now.
func (self *testDeletedSource) says(kept ...sidecarDeletedNetwork) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.kept = kept
	}()
	for _, changed := range self.listeners.Get() {
		changed()
	}
	sidecarViewSettle()
}

// The last erase came to err; without one the network is gone.
func (self *testDeletedSource) answers(err error) {
	done := func() func(err error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		id := self.erased[len(self.erased)-1]
		if err == nil {
			self.kept = slices.DeleteFunc(self.kept, func(network sidecarDeletedNetwork) bool { return network.id == id })
		} else {
			for i := range self.kept {
				if self.kept[i].id == id {
					self.kept[i].erase = sidecarDeletedNetworkEraseFailed
				}
			}
		}
		return self.done[len(self.done)-1]
	}()
	done(err)
	sidecarViewSettle()
}

func testDeletedPage(t *testing.T, ownerCtx context.Context, source sidecarDeletedNetworkSource) (page *SidecarDeletedNetworkViewController, shows func(stateId string, key string)) {
	t.Helper()
	page = newSidecarDeletedNetworkViewController(ownerCtx, source)
	page.Start()
	sidecarViewSettle()
	return page, func(stateId string, key string) {
		t.Helper()
		sidecarViewSettle()
		snapshot := page.GetSnapshot()
		if snapshot.StateId != stateId || snapshot.Key != key {
			t.Fatalf("the page shows %q of %q, not %q of %q", snapshot.StateId, snapshot.Key, stateId, key)
		}
	}
}

// Nothing is erased but by the person's yes for the network that the page shows.
func TestSidecarDeletedNetworkErasesOnlyWhatIsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestDeletedSource()
		page, shows := testDeletedPage(t, ownerCtx, source)
		shows(SidecarDeletedNetworkNone, "")
		page.Erase("")
		page.Dismiss("")
		source.says(sidecarDeletedNetwork{id: "a", networkId: "its own id", kindId: SidecarDeletedNetworkAccount, name: "atlas"}, sidecarDeletedNetwork{id: "b", kindId: SidecarDeletedNetworkTeam})
		shows(SidecarDeletedNetworkOffer, "a")
		connect.AssertEqual(t, page.GetSnapshot().NetworkName, "atlas")
		connect.AssertEqual(t, page.GetSnapshot().NetworkId, "its own id")
		page.Erase("")
		page.Erase("b")
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.erased), 0)

		page.Erase("a")
		page.Erase("a")
		shows(SidecarDeletedNetworkErasing, "a")
		connect.AssertEqual(t, source.erased, []string{"a"})
		source.answers(errors.New("busy"))
		shows(SidecarDeletedNetworkFailed, "a")
		page.Erase("a")
		shows(SidecarDeletedNetworkErasing, "a")
		source.answers(nil)
		shows(SidecarDeletedNetworkErased, "a")
		page.Erase("a")
		sidecarViewSettle()
		connect.AssertEqual(t, source.erased, []string{"a", "a"})

		// the next one after Done, which can be put off
		page.Dismiss("a")
		shows(SidecarDeletedNetworkOffer, "b")
		connect.AssertEqual(t, page.GetSnapshot().KindId, SidecarDeletedNetworkTeam)
		page.Dismiss("b")
		shows(SidecarDeletedNetworkNone, "")
		source.says(sidecarDeletedNetwork{id: "b", kindId: SidecarDeletedNetworkTeam})
		shows(SidecarDeletedNetworkNone, "")
	})
}

// An erase that runs by itself shows nothing, and one that left something does.
func TestSidecarDeletedNetworkLeavesARunningEraseAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestDeletedSource(sidecarDeletedNetwork{id: "a", erase: sidecarDeletedNetworkEraseRuns})
		page, shows := testDeletedPage(t, ownerCtx, source)
		shows(SidecarDeletedNetworkNone, "")
		source.says(sidecarDeletedNetwork{id: "a", erase: sidecarDeletedNetworkEraseWaits})
		shows(SidecarDeletedNetworkWaits, "a")
		page.Erase("a")
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.erased), 0)
		source.says(sidecarDeletedNetwork{id: "a", erase: sidecarDeletedNetworkEraseFailed})
		shows(SidecarDeletedNetworkFailed, "a")
		source.says()
		shows(SidecarDeletedNetworkNone, "")
	})
}

// The button waits until the unsaved work is counted, and a count that failed is no zero.
func TestSidecarDeletedNetworkCountsBeforeItErases(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestDeletedSource(sidecarDeletedNetwork{id: "a"})
		answers := make(chan error)
		source.count = func(ctx context.Context) (*sidecarUnsavedSessions, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case err := <-answers:
				return &sidecarUnsavedSessions{sessionCount: 2, unreadCount: 1}, err
			}
		}
		page, shows := testDeletedPage(t, ownerCtx, source)
		counted := func(unsavedId string, sessionCount int, unreadCount int, canErase bool) {
			t.Helper()
			sidecarViewSettle()
			snapshot := page.GetSnapshot()
			if snapshot.UnsavedId != unsavedId || snapshot.UnsavedSessionCount != sessionCount || snapshot.UnreadSessionCount != unreadCount || snapshot.CanErase != canErase {
				t.Fatalf("%+v", *snapshot)
			}
		}
		counted(SidecarDeletedNetworkUnsavedReading, 0, 0, false)
		page.Erase("a")
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.erased), 0)
		// what the source says meanwhile starts no second count
		source.says(sidecarDeletedNetwork{id: "a", name: "atlas"})
		connect.AssertEqual(t, source.countCount, 1)
		answers <- nil
		counted(SidecarDeletedNetworkUnsavedKnown, 2, 1, true)
		source.says(sidecarDeletedNetwork{id: "a", name: "atlas"})
		connect.AssertEqual(t, source.countCount, 1)

		// counted again as the page comes back
		page.Stop()
		sidecarViewSettle()
		page.Start()
		counted(SidecarDeletedNetworkUnsavedReading, 0, 0, false)
		answers <- errors.New("sealed")
		counted(SidecarDeletedNetworkUnsavedUnknown, 0, 0, true)
		page.Erase("a")
		shows(SidecarDeletedNetworkErasing, "a")
		connect.AssertEqual(t, source.countCount, 2)
	})
}
