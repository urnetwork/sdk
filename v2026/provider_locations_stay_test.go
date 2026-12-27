//go:build !ios_extension

package sdk

// "Stay on this exit" pins the row's extender (connect EXTENDER.md K10, the
// user's decision of 2026-10-22). Apple did it since 50d2a8c8; android,
// windows and linux never set ConnectLocation.ExtenderIp, so a stay through an
// extender was not held to it. The stay decision is the sdk's now (owner
// 2026-12-08: "Fix now, through the SDK").

import (
	"context"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device with a window of providers, a connect location and an answer to
// whether it keeps a pin; nothing else of a device is called.
type testingStayDevice struct {
	Device
	locations       *ConnectedProviderLocationList
	connectLocation *ConnectLocation
	pinsExtender    bool
}

func (self *testingStayDevice) AddConnectedProviderLocationChangeListener(ConnectedProviderLocationChangeListener) Sub {
	return newSub(func() {})
}

func (self *testingStayDevice) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	return self.locations
}

func (self *testingStayDevice) GetConnectLocation() *ConnectLocation {
	return self.connectLocation
}

func (self *testingStayDevice) GetSupportsExtenderPin() bool {
	return self.pinsExtender
}

// Two providers in the window: one reached through two extenders (a
// migration, the lower address first) in Berlin, one direct with no known
// location.
func testingStayWindow(t *testing.T) (*testingStayDevice, *Id, *Id) {
	t.Helper()
	extended := NewId()
	direct := NewId()
	locations := NewConnectedProviderLocationList()
	locations.Add(&ConnectedProviderLocation{
		ClientId:    extended,
		HasLocation: true,
		City:        "Berlin",
		Region:      "Berlin State",
		Country:     "Germany",
		CountryCode: "de",
		ExtenderIps: "192.0.2.10, 198.51.100.20",
	})
	locations.Add(&ConnectedProviderLocation{
		ClientId: direct,
	})
	return &testingStayDevice{locations: locations}, extended, direct
}

func testingStayController(t *testing.T, device *testingStayDevice) *ProviderLocationsViewController {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	vc := newProviderLocationsViewController(ctx, device)
	t.Cleanup(vc.Close)
	return vc
}

// The selected row offers the stay, through its first extender when the
// device keeps a pin; the location it connects to is the provider alone, by
// client id, not a network peer, and carries the extender. Before, three apps
// built the location without the extender, so the stay was not held to it.
func TestStayOnExitOfferPinsTheRowsExtender(t *testing.T) {
	device, extended, _ := testingStayWindow(t)
	device.pinsExtender = true
	vc := testingStayController(t, device)
	vc.SetSelectedClientId(extended.String())

	stay := vc.GetStayOnExit(extended.String())
	if stay.State != StayOnExitOffer || stay.ExtenderIp != "192.0.2.10" {
		t.Fatalf("the selected row shows %q through %q, want an offer through the first extender", stay.State, stay.ExtenderIp)
	}
	location := vc.GetStayOnExitLocation(extended.String())
	if location == nil {
		t.Fatal("the selected row offers no location to stay on")
	}
	if location.ConnectLocationId == nil || location.ConnectLocationId.ClientId == nil ||
		location.ConnectLocationId.ClientId.Cmp(extended) != 0 {
		t.Fatalf("the stay connects to %v, want the provider's client id", location.ConnectLocationId)
	}
	if location.NetworkPeer {
		t.Fatal("the stay is a network peer: the provider must stay a public exit")
	}
	if location.ExtenderIp != "192.0.2.10" {
		t.Fatalf("the stay pins %q, want the row's first extender", location.ExtenderIp)
	}
	wantName := ShortClientId(extended.String()) + " · Berlin, Germany"
	if location.Name != wantName || location.City != "Berlin" || location.Country != "Germany" || location.CountryCode != "de" {
		t.Fatalf("the stay is named %q in %q %q %q, want %q in Berlin, Germany, de",
			location.Name, location.City, location.Country, location.CountryCode, wantName)
	}
}

// A device that keeps no pin (an older device process) is offered the plain
// stay; a row with no extender has none to pin.
func TestStayOnExitWithoutAPin(t *testing.T) {
	device, extended, direct := testingStayWindow(t)
	vc := testingStayController(t, device)
	vc.SetSelectedClientId(extended.String())
	if stay := vc.GetStayOnExit(extended.String()); stay.State != StayOnExitOffer || stay.ExtenderIp != "" {
		t.Fatalf("with no pin kept the row shows %q through %q, want the plain offer", stay.State, stay.ExtenderIp)
	}
	if location := vc.GetStayOnExitLocation(extended.String()); location == nil || location.ExtenderIp != "" {
		t.Fatalf("with no pin kept the stay is %v, want one with no extender", location)
	}

	device.pinsExtender = true
	vc.SetSelectedClientId(direct.String())
	stay := vc.GetStayOnExit(direct.String())
	location := vc.GetStayOnExitLocation(direct.String())
	if stay.State != StayOnExitOffer || stay.ExtenderIp != "" || location == nil || location.ExtenderIp != "" {
		t.Fatalf("a direct row shows %q through %q with %v, want the plain offer", stay.State, stay.ExtenderIp, location)
	}
	if location.Name != ShortClientId(direct.String()) {
		t.Fatalf("a provider with no known place is named %q, want its short client id", location.Name)
	}
	// a row not selected shows nothing, and its menu still stays on it
	if stay := vc.GetStayOnExit(extended.String()); stay.State != StayOnExitNone {
		t.Fatalf("a row not selected shows %q, want none", stay.State)
	}
	if location := vc.GetStayOnExitLocation(extended.String()); location == nil || location.ExtenderIp != "192.0.2.10" {
		t.Fatalf("a row not selected stays through %v, want its first extender", location)
	}
	// a provider not in the window has no stay
	if location := vc.GetStayOnExitLocation(NewId().String()); location != nil {
		t.Fatalf("a provider not in the window stays through %v", location)
	}
}

// The provider the connection stays on says so, selected or not, naming the
// extender its stay pinned; a stay made before the pin names none and is not
// offered the pin.
func TestStayOnExitStaying(t *testing.T) {
	device, extended, direct := testingStayWindow(t)
	device.pinsExtender = true
	device.connectLocation = &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{ClientId: extended},
		ExtenderIp:        " 198.51.100.20 ",
	}
	vc := testingStayController(t, device)
	vc.SetSelectedClientId(direct.String())
	stay := vc.GetStayOnExit(extended.String())
	if stay.State != StayOnExitStaying || stay.ExtenderIp != "198.51.100.20" {
		t.Fatalf("the stayed-on row shows %q through %q, want staying through its pin", stay.State, stay.ExtenderIp)
	}
	if vc.GetStayingExtenderIp() != "198.51.100.20" {
		t.Fatalf("the stay waits through %q, want its pin", vc.GetStayingExtenderIp())
	}
	vc.SetSelectedClientId(extended.String())
	if location := vc.GetStayOnExitLocation(extended.String()); location != nil {
		t.Fatalf("the stayed-on row offers to stay again: %v", location)
	}

	device.connectLocation = &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{ClientId: extended},
	}
	if stay := vc.GetStayOnExit(extended.String()); stay.State != StayOnExitStaying || stay.ExtenderIp != "" {
		t.Fatalf("a stay made before the pin shows %q through %q, want staying with no extender", stay.State, stay.ExtenderIp)
	}

	// a place location stays on no provider and pins nothing
	device.connectLocation = &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{LocationId: NewId()},
		ExtenderIp:        "192.0.2.10",
	}
	if stay := vc.GetStayOnExit(extended.String()); stay.State != StayOnExitOffer {
		t.Fatalf("under a place location the selected row shows %q, want the offer", stay.State)
	}
	if vc.GetStayingExtenderIp() != "" {
		t.Fatalf("a place location waits through %q, want none", vc.GetStayingExtenderIp())
	}
}

func TestShortClientId(t *testing.T) {
	for _, c := range []struct {
		clientId string
		want     string
	}{
		{"018f2c3a-0000-4000-8000-00000000c6d", "018f…0c6d"},
		{" short-id ", "short-id"},
		{"123456789012", "123456789012"},
		{"1234567890123", "1234…0123"},
	} {
		connect.AssertEqual(t, ShortClientId(c.clientId), c.want)
	}
}
