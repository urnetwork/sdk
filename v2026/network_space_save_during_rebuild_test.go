package sdk

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Settings saves beside a change that rebuilds the space, a new api url or
// link host for example. The new space was built from the values read before
// it, so what was saved while it was built was gone once it replaced the old
// one.

// A private extender saved after a rebuild read the values is in the space the
// rebuild installs.
func TestNetworkSpaceSaveDuringARebuildIsKept(t *testing.T) {
	networkSpaceManager, networkSpace, storagePath := testingOverlappingSavesSpace(t)
	saveBeside := sync.OnceFunc(func() {
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.NetExtender = &NetExtender{Ip: "192.0.2.2", Secret: "secret"}
		})
	})

	rebuilt := networkSpaceManager.updateNetworkSpace(networkSpace.GetKey(), func(values *NetworkSpaceValues) {
		saveBeside()
		values.LinkHostName = "link.example"
	})
	if rebuilt == nil || rebuilt == networkSpace {
		t.Fatal("the test expected a rebuild")
	}

	testingAssertSavedValues(t, networkSpaceManager, storagePath, func(where string, values *NetworkSpaceValues) {
		t.Helper()
		if values.LinkHostName != "link.example" {
			t.Errorf("%s has the link host %q", where, values.LinkHostName)
		}
		if !netExtenderEqual(values.NetExtender, &NetExtender{Ip: "192.0.2.2", Secret: "secret"}) {
			t.Errorf("%s lost the private extender saved during the rebuild", where)
		}
	})
}

// The other order: a save read the values of a space that is replaced before
// it writes. It is made again on the replacement.
func TestNetworkSpaceSaveReachesTheReplacement(t *testing.T) {
	networkSpaceManager, networkSpace, storagePath := testingOverlappingSavesSpace(t)
	rebuildBeside := sync.OnceFunc(func() {
		networkSpaceManager.updateNetworkSpace(networkSpace.GetKey(), func(values *NetworkSpaceValues) {
			values.LinkHostName = "link.example"
		})
	})

	saved := networkSpaceManager.updateNetworkSpace(networkSpace.GetKey(), func(values *NetworkSpaceValues) {
		rebuildBeside()
		values.ExtenderHosts = []string{"192.0.2.3"}
	})
	if saved == nil || saved == networkSpace {
		t.Fatal("the test expected a rebuild beside the save")
	}

	testingAssertSavedValues(t, networkSpaceManager, storagePath, func(where string, values *NetworkSpaceValues) {
		t.Helper()
		if values.LinkHostName != "link.example" {
			t.Errorf("%s has the link host %q", where, values.LinkHostName)
		}
		if !slices.Equal(values.ExtenderHosts, []string{"192.0.2.3"}) {
			t.Errorf("%s lost the extender hosts saved beside the rebuild", where)
		}
	})
}

// A reset made while the new space is built, after that space loaded the
// directory the reset clears: neither the space that is given up nor the one
// installed writes back what was learned before.
func TestNetworkSpaceResetDuringARebuildIsKept(t *testing.T) {
	testEnableExtenderResetNetwork(t)
	networkSpaceManager, networkSpace := testExtenderResetSpace(t, t.TempDir(), testExtenderResetUserValues)
	testExtenderResetLearn(t, networkSpace)

	resetId := ""
	var building atomic.Bool
	configure := extenderNetworkClientConfigure
	extenderNetworkClientConfigure = func(settings *connect.ExtenderNetworkClientSettings) {
		// the network client is built after the directory is loaded; the
		// reset builds one too
		if building.CompareAndSwap(true, false) {
			resetId = networkSpace.ResetExtenders()
		}
		configure(settings)
	}
	rebuilt := networkSpaceManager.updateNetworkSpace(networkSpace.GetKey(), func(values *NetworkSpaceValues) {
		values.LinkHostName = "link.example"
		building.Store(resetId == "")
	})
	if rebuilt == nil || rebuilt == networkSpace || resetId == "" {
		t.Fatal("the test expected a rebuild with a reset in it")
	}

	values := rebuilt.valuesCopy()
	connect.AssertEqual(t, values.LinkHostName, "link.example")
	connect.AssertEqual(t, values.ExtenderResetId, resetId)
	if len(values.ExtenderHosts) != 0 || values.NetExtender != nil || values.ExtenderDnsName != "" {
		t.Fatal("the rebuilt space has the extender values the reset cleared")
	}
	testExtenderResetRequireFresh(t, "the rebuilt space", rebuilt)
	connect.AssertEqual(t, rebuilt.asyncLocalState.GetLocalState().getExtenderResetId(), resetId)
	if stored := testExtenderResetStoredDirectory(t, rebuilt); string(stored["addresses"]) != "[]" {
		t.Fatalf("the stored directory after the rebuild = %s", stored["addresses"])
	}
}
