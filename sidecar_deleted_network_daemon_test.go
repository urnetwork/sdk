//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// The page of a deleted network where nobody is signed in (sidecar_deleted_network_daemon.go), against a fake daemon that
// the app's start brings up: when the services run for it, that nothing but the person's yes erases, and that they stop.

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An app with the services in it, and what this computer has of the network.
type testingDeletedHost struct {
	*testingSignOutHost
	keeps atomic.Bool
	serve func()
}

func (self *testingDeletedHost) keepsNetwork(instance string, networkId sidecar.Id) (bool, error) {
	return self.keeps.Load(), nil
}

func (self *testingDeletedHost) startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error {
	self.starts.Add(1)
	self.inApp.Store(true)
	self.serve()
	return nil
}

func (self *testingDeletedHost) stopInApp(ctx context.Context) bool {
	self.inApp.Store(false)
	return self.testingSignOutHost.stopInApp(ctx)
}

type testingDeletedDaemon struct {
	*testingSidecarDaemon
	host *testingDeletedHost
	// what network.erase waits for, nil for nothing, and how often it came
	gate   chan struct{}
	erases atomic.Int32
}

func newTestingDeletedDaemon(t *testing.T, signedIn bool) *testingDeletedDaemon {
	t.Helper()
	api := testingSidecarDaemonApi(t)
	test := newTestingSidecarDaemon(t, api, &SidecarDaemonSettings{InApp: true})
	self := &testingDeletedDaemon{testingSidecarDaemon: test}
	self.host = &testingDeletedHost{testingSignOutHost: &testingSignOutHost{testingSidecarDaemonHost: test.host}, serve: test.daemon.start}
	self.host.keeps.Store(true)
	test.hold.host = self.host
	if !signedIn {
		api.SetByJwt("")
	}
	test.daemon.set("unenrolled", string(sidecar.SidecarReasonNetworkDeleted), 1)
	test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodNetworkUnsaved:
			return map[string]any{"session_count": 1}, nil, true
		case sidecarControlMethodNetworkErase:
			params := &sidecarDeletedNetworkParams{}
			if json.Unmarshal(request.Params, params) != nil || !request.UrConfirmed || params.Network != test.daemon.networkId.String() {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no"}, true
			}
			self.erases.Add(1)
			if self.gate != nil {
				<-self.gate
			}
			return nil, nil, true
		}
		return testingEmptyEvents(request)
	}
	return self
}

// The hold's own loop, which starts the services for a person who is signed in, isn't run.
func (self *testingDeletedDaemon) close() { self.hold.Close() }

func (self *testingDeletedDaemon) open(networkId string) *SidecarDeletedNetworkViewController {
	page := self.hold.OpenDeletedNetworkViewController(networkId, SidecarDeletedNetworkAccount, "atlas")
	page.Start()
	return page
}

func (self *testingDeletedDaemon) untilShown(page *SidecarDeletedNetworkViewController, stateId string) *SidecarDeletedNetworkSnapshot {
	self.t.Helper()
	var snapshot *SidecarDeletedNetworkSnapshot
	self.eventually("the page shows "+stateId, func() bool {
		snapshot = page.GetSnapshot()
		return snapshot.StateId == stateId
	})
	return snapshot
}

// After the app was quit: the page starts the services, names the network, and erases by the person's yes alone. The
// services stop once it is gone.
func TestSidecarDaemonShowsADeletedNetworkToNobodySignedIn(t *testing.T) {
	test := newTestingDeletedDaemon(t, false)
	defer test.close()
	networkId := test.daemon.networkId.String()
	page := test.open(networkId)
	defer page.Close()
	shown := test.untilShown(page, SidecarDeletedNetworkOffer)
	if shown.Key != networkId || shown.NetworkName != "atlas" || shown.KindId != SidecarDeletedNetworkAccount {
		t.Errorf("the page says %+v", shown)
	}
	test.eventually("the unsaved work", func() bool { return page.GetSnapshot().UnsavedSessionCount == 1 })
	if test.host.starts.Load() != 1 || test.host.stops.Load() != 0 || test.erases.Load() != 0 {
		t.Fatalf("%d starts, %d stops, %d erases", test.host.starts.Load(), test.host.stops.Load(), test.erases.Load())
	}
	page.Erase(networkId)
	test.eventually("the services stop", func() bool { return test.host.stops.Load() == 1 })
	if test.erases.Load() != 1 {
		t.Errorf("erased %d times", test.erases.Load())
	}
	test.eventually("nothing is offered any more", func() bool {
		stateId := page.GetSnapshot().StateId
		return stateId != SidecarDeletedNetworkOffer && stateId != SidecarDeletedNetworkFailed
	})
}

// A page that is closed stops the services it started, an erase under way first, also where the app closes its hold with it.
func TestSidecarDaemonStopsWithTheDeletedNetworksPage(t *testing.T) {
	for _, erases := range []bool{false, true} {
		func() {
			test := newTestingDeletedDaemon(t, false)
			defer test.close()
			test.gate = make(chan struct{})
			networkId := test.daemon.networkId.String()
			page := test.open(networkId)
			test.untilShown(page, SidecarDeletedNetworkOffer)
			if erases {
				test.eventually("the erase may be asked", func() bool { return page.GetSnapshot().CanErase })
				page.Erase(networkId)
				test.eventually("the erase", func() bool { return test.erases.Load() == 1 })
			}
			page.Close()
			test.hold.Close()
			if erases {
				time.Sleep(20 * time.Millisecond)
				if test.host.stops.Load() != 0 {
					t.Error("the services stopped while they erased")
				}
			}
			close(test.gate)
			test.eventually("the services stop", func() bool { return test.host.stops.Load() == 1 })
		}()
	}
}

// Nothing starts for a computer that has nothing of the network, for one the app can't name, or while somebody is signed
// in, whose services are theirs.
func TestSidecarDaemonStartsNothingForNoDeletedNetwork(t *testing.T) {
	for _, c := range []struct {
		name     string
		signedIn bool
		keeps    bool
		unnamed  bool
	}{
		{name: "nothing is here"},
		{name: "somebody is signed in", signedIn: true, keeps: true},
		{name: "the app knows no network", keeps: true, unnamed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingDeletedDaemon(t, c.signedIn)
			defer test.close()
			test.host.keeps.Store(c.keeps)
			networkId := test.daemon.networkId.String()
			if c.unnamed {
				networkId = ""
			}
			page := test.open(networkId)
			time.Sleep(50 * time.Millisecond)
			if stateId := page.GetSnapshot().StateId; stateId != SidecarDeletedNetworkNone {
				t.Errorf("the page shows %s", stateId)
			}
			page.Close()
			time.Sleep(20 * time.Millisecond)
			if test.host.starts.Load() != 0 || c.signedIn && test.host.stops.Load() != 0 {
				t.Errorf("%d starts, %d stops", test.host.starts.Load(), test.host.stops.Load())
			}
		})
	}
}
