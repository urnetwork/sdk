package sdk

// A platform tunnel that captures traffic claims the device's DNS with the
// resolver stand-ins whenever a query to them is either answered (the
// interceptor) or held (the kill switch with no window), never while the
// device routes locally (GetTunnelDnsClaimed). The root cause (the support
// inbox 10136 sweep, apple): the tunnel claimed DNS only while the interceptor
// was active, so with the kill switch on and no connection it captured every
// packet but left the system on the local network's resolver, outside the
// tunnel, and every lookup went to the local network in the clear.

import (
	"testing"
)

func TestTunnelDnsClaimedWhileTheKillSwitchHoldsTraffic(t *testing.T) {
	device := testingDnsOwnerDevice(t)
	device.SetRouteLocal(false)
	if !device.TunnelCapturesTraffic(false) {
		t.Fatal("the kill switch on: the tunnel does not capture traffic")
	}
	if device.GetTunnelDnsInterceptorActive() {
		t.Fatal("no connection: the interceptor is active")
	}
	if !device.GetTunnelDnsClaimed() {
		t.Fatal("the kill switch holds traffic with no connection: the tunnel leaves DNS to the local network's resolver")
	}
}

// With the kill switch off and no connection the device routes locally, and a
// stand-in cannot answer there: the platform's resolvers keep answering.
func TestTunnelDnsNotClaimedWhileRoutingLocally(t *testing.T) {
	device := testingDnsOwnerDevice(t)
	device.SetRouteLocal(true)
	if device.GetTunnelDnsClaimed() {
		t.Fatal("routing locally with no connection: the tunnel claims DNS no stand-in can answer")
	}
}

// The interceptor claims DNS whatever the kill switch says.
func TestTunnelDnsClaimedWhileTheInterceptorIsActive(t *testing.T) {
	device := testingDnsOwnerDevice(t)
	device.SetRouteLocal(true)
	device.SetUpgradeMuxSettings(testingDnsOwnerSettings())
	device.SetConnectLocation(testingStoredLocation("live-destination"))
	if !device.GetTunnelDnsInterceptorActive() {
		t.Fatal("connected with a resolver: the interceptor is not active")
	}
	if !device.GetTunnelDnsClaimed() {
		t.Fatal("the interceptor is active: the tunnel does not claim DNS")
	}
}
