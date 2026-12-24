package sdk

// Tests for ConnectViewController.GetLocationMatch and its listener: the
// connect screen's "No providers in <city>; showing <region>" signal, derived
// from the window-level location match the connect window monitor publishes
// (connect location_match.go), over a local device and across the device rpc.

import (
	"reflect"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A synthetic provider location with every id set.
func testingProviderLocation(region string, country string) *connect.ProviderLocation {
	regionLocationId := connect.NewId()
	countryLocationId := connect.NewId()
	return &connect.ProviderLocation{
		Country:           country,
		CountryCode:       "zz",
		Region:            region,
		City:              "City " + region,
		RegionLocationId:  &regionLocationId,
		CountryLocationId: &countryLocationId,
	}
}

// Signals every ConnectionStatusChanged.
type testingConnectionStatusListener struct {
	notify chan struct{}
}

func newTestingConnectionStatusListener() *testingConnectionStatusListener {
	return &testingConnectionStatusListener{
		notify: make(chan struct{}, 1024),
	}
}

// ConnectionStatusListener
func (self *testingConnectionStatusListener) ConnectionStatusChanged() {
	self.notify <- struct{}{}
}

// Every field of the window monitor event crosses the rpc, the location
// match's included, so a field added later that gob cannot carry fails here.
func TestRpcGobWindowMonitorEventComplete(t *testing.T) {
	seed := 0
	event := &DeviceRemoteWindowMonitorEvent{}
	fillNonZero(t, reflect.ValueOf(event), &seed)
	if event.WindowExpandEvent.LocationMatch == (connect.WindowLocationMatch{}) {
		t.Fatal("the fixture did not fill the location match")
	}
	received := gobRoundTrip(t, event)
	if !reflect.DeepEqual(received, event) {
		t.Fatalf("window monitor event changed in the gob round trip:\nsent %+v\ngot  %+v", event, received)
	}
}
