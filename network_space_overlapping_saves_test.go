package sdk

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Settings saves that overlap. A save writes the values of its space and then
// puts them in force, which can take long: replaced DoH servers join the
// lookups in flight on the old ones. A save wrote the extender values after
// that, from the copy it had read before, so a private extender saved meanwhile
// was gone again, in the running space and on disk, with no error anywhere.

const overlappingSavesTestWait = 10 * time.Second

func testingOverlappingSavesSpace(t *testing.T) (networkSpaceManager *NetworkSpaceManager, networkSpace *NetworkSpace, storagePath string) {
	t.Helper()
	storagePath = t.TempDir()
	networkSpaceManager = NewNetworkSpaceManager(storagePath)
	t.Cleanup(networkSpaceManager.Close)
	networkSpace = networkSpaceManager.updateNetworkSpace(
		NewNetworkSpaceKey("space.example", "main"),
		func(values *NetworkSpaceValues) {},
	)
	return
}

// Starts a save that changes the DoH servers, and what `apply` sets beside
// them, and holds it where it has written its servers and not yet returned.
// `finish` lets it go on and waits for its end.
func testingHeldDohSave(
	t *testing.T,
	networkSpace *NetworkSpace,
	dohUrl string,
	apply func(values *NetworkSpaceValues),
) (finish func()) {
	t.Helper()
	held := make(chan struct{})
	release := make(chan struct{})
	ended := make(chan struct{})
	var holding atomic.Bool
	releaseOnce := sync.OnceFunc(func() { close(release) })
	unsub := networkSpace.addIngressDnsChangeCallback(func(ingressDns *DeviceRemoteIngressDns, revision uint64) {
		// the first change alone: a save beside it goes on. A sync.Once would
		// hold that one too, until the first has returned
		if holding.CompareAndSwap(false, true) {
			close(held)
			<-release
		}
	})
	t.Cleanup(unsub)
	t.Cleanup(releaseOnce)
	go func() {
		defer close(ended)
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.ControlDohUrlsIpv4 = []string{dohUrl}
			apply(values)
		})
	}()
	testingOverlappingSavesWait(t, held, "the DoH save never wrote its servers")
	return func() {
		t.Helper()
		releaseOnce()
		testingOverlappingSavesWait(t, ended, "the DoH save never ended")
	}
}

func testingOverlappingSavesWait(t *testing.T, done chan struct{}, failure string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(overlappingSavesTestWait):
		t.Fatal(failure)
	}
}

// Runs a save that must end while the DoH save is held.
func testingSaveBeside(t *testing.T, save func()) {
	t.Helper()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		save()
	}()
	testingOverlappingSavesWait(t, ended, "a save waited for the DoH save beside it")
}

// Checks the values of the running space and of the document on disk.
func testingAssertSavedValues(
	t *testing.T,
	networkSpaceManager *NetworkSpaceManager,
	storagePath string,
	assert func(where string, values *NetworkSpaceValues),
) {
	t.Helper()
	key := NewNetworkSpaceKey("space.example", "main")
	values := networkSpaceManager.GetNetworkSpace(key).valuesCopy()
	assert("the space", &values)
	storedValues, ok := testingStateKeys(testingReadNetworkSpaceManagerState(t, storagePath))[*key]
	if !ok {
		t.Fatal("the space is not on disk")
	}
	assert("the document on disk", &storedValues)
}

// The root cause: a private extender saved while a DoH save runs. It is saved
// at once, and both changes stay.
func TestNetworkSpaceSaveDuringADohSaveIsKept(t *testing.T) {
	networkSpaceManager, networkSpace, storagePath := testingOverlappingSavesSpace(t)
	dohUrl := "https://192.0.2.53/dns-query"
	finishDohSave := testingHeldDohSave(t, networkSpace, dohUrl, func(values *NetworkSpaceValues) {})

	testingSaveBeside(t, func() {
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.NetExtender = &NetExtender{Ip: "192.0.2.2", Secret: "secret"}
		})
	})
	testingSaveBeside(t, func() {
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.ExtenderHosts = []string{"192.0.2.3"}
		})
	})
	finishDohSave()

	testingAssertSavedValues(t, networkSpaceManager, storagePath, func(where string, values *NetworkSpaceValues) {
		t.Helper()
		if !slices.Equal(values.ControlDohUrlsIpv4, []string{dohUrl}) {
			t.Errorf("%s has the DoH servers %v", where, values.ControlDohUrlsIpv4)
		}
		if !netExtenderEqual(values.NetExtender, &NetExtender{Ip: "192.0.2.2", Secret: "secret"}) {
			t.Errorf("%s lost the private extender saved during the DoH save", where)
		}
		if !slices.Equal(values.ExtenderHosts, []string{"192.0.2.3"}) {
			t.Errorf("%s lost the extender hosts saved during the DoH save", where)
		}
	})
}

// An import saves DoH servers and extender values together. A reset made while
// it runs clears the extender values the import wrote, and they do not come
// back when the import goes on; a private extender saved after the reset stays.
func TestNetworkSpaceResetDuringAnImportIsKept(t *testing.T) {
	networkSpaceManager, networkSpace, storagePath := testingOverlappingSavesSpace(t)
	dohUrl := "https://192.0.2.53/dns-query"
	finishImport := testingHeldDohSave(t, networkSpace, dohUrl, func(values *NetworkSpaceValues) {
		values.ExtenderDnsName = "import.example"
		values.NetExtender = &NetExtender{Ip: "192.0.2.2", Secret: "imported"}
	})

	resetId := ""
	testingSaveBeside(t, func() {
		resetId = networkSpace.ResetExtenders()
	})
	testingSaveBeside(t, func() {
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.NetExtender = &NetExtender{Ip: "192.0.2.4", Secret: "after"}
		})
	})
	finishImport()

	testingAssertSavedValues(t, networkSpaceManager, storagePath, func(where string, values *NetworkSpaceValues) {
		t.Helper()
		if !slices.Equal(values.ControlDohUrlsIpv4, []string{dohUrl}) {
			t.Errorf("%s has the DoH servers %v", where, values.ControlDohUrlsIpv4)
		}
		if values.ExtenderDnsName != "" || values.ExtenderResetId != resetId {
			t.Errorf("%s has the extender values the reset cleared", where)
		}
		if !netExtenderEqual(values.NetExtender, &NetExtender{Ip: "192.0.2.4", Secret: "after"}) {
			t.Errorf("%s lost the private extender saved after the reset", where)
		}
	})
}

// The later of two saves of the DoH servers stays, in the values and in the
// client strategy, when the earlier one ends last.
func TestNetworkSpaceLaterDohSaveStays(t *testing.T) {
	networkSpaceManager, networkSpace, storagePath := testingOverlappingSavesSpace(t)
	finishDohSave := testingHeldDohSave(t, networkSpace, "https://192.0.2.53/dns-query", func(values *NetworkSpaceValues) {})

	laterDohUrl := "https://192.0.2.54/dns-query"
	testingSaveBeside(t, func() {
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.ControlDohUrlsIpv4 = []string{laterDohUrl}
		})
	})
	finishDohSave()

	testingAssertSavedValues(t, networkSpaceManager, storagePath, func(where string, values *NetworkSpaceValues) {
		t.Helper()
		if !slices.Equal(values.ControlDohUrlsIpv4, []string{laterDohUrl}) {
			t.Errorf("%s has the DoH servers %v", where, values.ControlDohUrlsIpv4)
		}
	})
	inForce := networkSpace.clientStrategy.DohSettings().DnsResolverSettings.RemoteDohUrlsIpv4
	if !slices.Contains(inForce, laterDohUrl) || slices.Contains(inForce, "https://192.0.2.53/dns-query") {
		t.Errorf("the client strategy asks %v", inForce)
	}
}

// A save made between another one's read and its write: the other makes its
// change again over it, with a manager and without one.
func TestNetworkSpaceSaveIsMadeAgainOverAnother(t *testing.T) {
	for _, withManager := range []bool{true, false} {
		networkSpaceManager, networkSpace, _ := testingOverlappingSavesSpace(t)
		if !withManager {
			networkSpace.setNetworkSpaceManager(nil)
		}
		saveBeside := sync.OnceFunc(func() {
			networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
				values.NetExtender = &NetExtender{Ip: "192.0.2.2", Secret: "secret"}
			})
		})
		save := func(values *NetworkSpaceValues) {
			// after the values were read, before the change is written
			saveBeside()
			values.ExtenderHosts = []string{"192.0.2.3"}
		}
		if withManager {
			// the manager reads and writes. Through updateInPlaceValues it
			// would read after a first call, which only looks for a change
			networkSpaceManager.updateNetworkSpace(networkSpace.GetKey(), save)
		} else {
			networkSpace.updateInPlaceValues(save)
		}
		values := networkSpace.valuesCopy()
		if !netExtenderEqual(values.NetExtender, &NetExtender{Ip: "192.0.2.2", Secret: "secret"}) {
			t.Errorf("with a manager %t: the private extender saved in between is lost", withManager)
		}
		if !slices.Equal(values.ExtenderHosts, []string{"192.0.2.3"}) {
			t.Errorf("with a manager %t: the extender hosts are %v", withManager, values.ExtenderHosts)
		}
	}
}
