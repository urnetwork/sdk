//go:build !ios_extension && !sidecar_page

package sdk

import (
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The delays of a PeerViewController's questions, each ended by the test.
type testingPeerListOff struct {
	t      *testing.T
	delays chan time.Duration
	timers chan chan time.Time
	told   chan struct{}
}

func (self *testingPeerListOff) after(delay time.Duration) <-chan time.Time {
	timer := make(chan time.Time, 1)
	self.delays <- delay
	self.timers <- timer
	return timer
}

func (self *testingPeerListOff) PeersChanged(*NetworkPeerList) {
	self.told <- struct{}{}
}

// Waits for the next delay, which is asserted, and gives its timer.
func (self *testingPeerListOff) next(want time.Duration) chan time.Time {
	self.t.Helper()
	select {
	case delay := <-self.delays:
		connect.AssertEqual(self.t, delay, want)
		return <-self.timers
	case <-time.After(testingScaled(30 * time.Second)):
		self.t.Fatal("the list is never asked about")
		return nil
	}
}

func (self *testingPeerListOff) heard() {
	self.t.Helper()
	select {
	case <-self.told:
	case <-time.After(testingScaled(30 * time.Second)):
		self.t.Fatal("no listener was told")
	}
}

// An empty list is asked about once it stays empty: in a network of too many
// devices it is off, and says so until a peer comes. The next controller of the
// same api asks nothing. Before, such a network read as one with no other
// device online.
func TestPeerViewControllerSaysThatTheListIsOff(t *testing.T) {
	server := &testingManageDevicesServer{devices: testingManagedClients(3, func(int) bool { return true }), peersOff: true}
	api := newTestingManageDevicesApi(t, credentialTestNetworkJwt(t, NewId().String()))
	server.install(t, api)
	device := newTestingPeersDevice(testingNetworkPeers(0))
	device.api = api

	open := func() (*PeerViewController, *testingPeerListOff, *peerListOffSettings) {
		self := &testingPeerListOff{t: t, delays: make(chan time.Duration, 8), timers: make(chan chan time.Time, 8), told: make(chan struct{}, 8)}
		settings := defaultPeerListOffSettings()
		settings.after = self.after
		vc := newPeerViewControllerWithSettings(t.Context(), device, settings)
		t.Cleanup(vc.Close)
		vc.AddPeersListener(self)
		vc.Start()
		self.heard()
		return vc, self, settings
	}
	vc, asks, settings := open()
	connect.AssertEqual(t, vc.GetListOff(), false)
	timer := asks.next(settings.EmptyDelay)
	connect.AssertEqual(t, len(server.sentQueries()), 0)
	timer <- time.Time{}
	asks.heard()
	connect.AssertEqual(t, vc.GetListOff(), true)
	connect.AssertEqual(t, len(server.sentQueries()), 1)
	connect.AssertEqual(t, server.sentQueries()[0].Get("limit"), "1")
	asks.next(settings.AnswerMaxAge)

	// another page of the app
	other, otherAsks, _ := open()
	otherAsks.next(settings.EmptyDelay) <- time.Time{}
	otherAsks.heard()
	connect.AssertEqual(t, other.GetListOff(), true)
	connect.AssertEqual(t, len(server.sentQueries()), 1)

	// the network got smaller, and a peer comes
	device.change(testingNetworkPeers(0, &NetworkPeer{ClientId: NewId(), DeviceName: "peer"}))
	asks.heard()
	connect.AssertEqual(t, vc.GetListOff(), false)
	connect.AssertEqual(t, vc.GetConnectedCount(), 1)
}

// A question that fails is asked again, and a device without a network
// credential asks nothing.
func TestPeerViewControllerAsksAgainAfterAFailure(t *testing.T) {
	server := &testingManageDevicesServer{listStatus: http.StatusBadGateway}
	api := newTestingManageDevicesApi(t, credentialTestNetworkJwt(t, NewId().String()))
	server.install(t, api)
	device := newTestingPeersDevice(testingNetworkPeers(0))
	device.api = api
	asks := &testingPeerListOff{t: t, delays: make(chan time.Duration, 8), timers: make(chan chan time.Time, 8), told: make(chan struct{}, 8)}
	settings := defaultPeerListOffSettings()
	settings.after = asks.after
	vc := newPeerViewControllerWithSettings(t.Context(), device, settings)
	t.Cleanup(vc.Close)
	vc.Start()
	asks.next(settings.EmptyDelay) <- time.Time{}
	timer := asks.next(settings.RetryDelay)
	connect.AssertEqual(t, vc.GetListOff(), false)
	api.SetByJwt("")
	getCount := server.getCount()
	timer <- time.Time{}
	asks.next(settings.AnswerMaxAge)
	connect.AssertEqual(t, server.getCount(), getCount)
}
