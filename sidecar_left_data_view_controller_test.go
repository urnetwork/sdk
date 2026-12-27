//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

type testLeftDataSource struct {
	left    *SidecarLeftData
	err     error
	changed func()
	looks   int
	erased  [][]string
	acts    func() error
}

func (self *testLeftDataSource) follow(changed func()) Sub {
	self.changed = changed
	return newSub(func() { self.changed = nil })
}

func (self *testLeftDataSource) leftData(ctx context.Context) (*SidecarLeftData, error) {
	self.looks += 1
	return self.left, self.err
}

func (self *testLeftDataSource) eraseLeftData(ctx context.Context, ids *StringList) error {
	self.erased = append(self.erased, slices.Clone(ids.getAll()))
	return self.acts()
}

func testLeftDataOf(networks ...*SidecarLeftNetwork) *SidecarLeftData {
	left := newSidecarLeftData()
	for _, network := range networks {
		left.Some = true
		left.Networks.Add(network)
		left.ByteCount += network.ByteCount
	}
	return left
}

// Nothing shows where nothing is left. Then a button, a question with every network chosen, and an erase of what the person
// left chosen: after a failure the same choices stand, and what they left out isn't among the erased.
func TestSidecarLeftDataIsErasedAsItWasChosen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLeftDataSource{left: testLeftDataOf()}
		view := newSidecarLeftDataViewController(ownerCtx, source)
		view.Start()
		shows := func(stateId string) *SidecarLeftDataSnapshot {
			t.Helper()
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			connect.AssertEqual(t, snapshot.StateId, stateId)
			return snapshot
		}
		shows(SidecarLeftDataNone)
		view.Ask()
		view.Erase()
		shows(SidecarLeftDataNone)

		// somebody signed out
		source.left = testLeftDataOf(&SidecarLeftNetwork{Id: "a", NetworkId: "atlas-id", NetworkName: "atlas", ByteCount: 5},
			&SidecarLeftNetwork{Id: "b", NetworkId: "works-id", NetworkName: "works", ByteCount: 7}, &SidecarLeftNetwork{Id: "c"})
		source.changed()
		offered := shows(SidecarLeftDataOffer)
		if offered.Rows.Len() != 3 || offered.ByteCount != 12 || offered.CanErase || offered.CanChoose {
			t.Fatalf("%+v", offered)
		}
		view.Choose("a", false)
		view.Erase()
		shows(SidecarLeftDataOffer)

		view.Ask()
		asked := shows(SidecarLeftDataAsked)
		if !asked.CanErase || !asked.CanChoose || !asked.Rows.Get(0).Chosen || !asked.Rows.Get(1).Chosen || !asked.Rows.Get(2).Chosen {
			t.Fatalf("all are chosen first: %+v", asked)
		}
		for _, id := range []string{"a", "b", "c"} {
			view.Choose(id, false)
		}
		view.Erase()
		if none := shows(SidecarLeftDataAsked); none.CanErase || len(source.erased) != 0 {
			t.Fatalf("none is chosen: %+v", none)
		}
		view.Choose("a", true)
		view.Choose("c", true)
		source.acts = func() error { return errors.New("a file is in use") }
		looks := source.looks
		view.Erase()
		if failed := shows(SidecarLeftDataFailed); !failed.CanErase || failed.Rows.Get(1).Chosen || failed.ErasedAll || source.looks != looks {
			t.Fatalf("after a failure: %+v", failed)
		}
		source.acts = func() error { return nil }
		view.Erase()
		done := shows(SidecarLeftDataErased)
		connect.AssertEqual(t, source.erased, [][]string{{"a", "c"}, {"a", "c"}})
		connect.AssertEqual(t, done.ErasedNetworkIds.getAll(), []string{"atlas-id"})
		connect.AssertEqual(t, done.ErasedAll, false)

		source.left = testLeftDataOf(&SidecarLeftNetwork{Id: "b", NetworkId: "works-id", ByteCount: 7})
		view.Dismiss()
		connect.AssertEqual(t, shows(SidecarLeftDataOffer).Rows.Len(), 1)
		view.Ask()
		sidecarViewSettle()
		view.Erase()
		connect.AssertEqual(t, shows(SidecarLeftDataErased).ErasedAll, true)
		source.left = testLeftDataOf()
		view.Dismiss()
		shows(SidecarLeftDataNone)
		view.Close()
	})
}

// Somebody signed in while the question stood: what is here is theirs, and nothing goes. A Mac's own ur is told of, and has
// no button.
func TestSidecarLeftDataOfWhoIsHereStays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLeftDataSource{left: testLeftDataOf(&SidecarLeftNetwork{Id: "a", NetworkId: "atlas-id"})}
		view := newSidecarLeftDataViewController(ownerCtx, source)
		view.Start()
		sidecarViewSettle()
		view.Ask()
		sidecarViewSettle()
		source.acts = func() error {
			source.left = testLeftDataOf()
			return errSidecarLeftDataInUse
		}
		view.Erase()
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarLeftDataNone)

		source.left = testLeftDataOf(&SidecarLeftNetwork{Id: "a"})
		source.left.OtherUr = true
		view.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarLeftDataOffersUrLogout)
		view.Ask()
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarLeftDataOffersUrLogout)
		view.Close()
	})
}
