//go:build !ios_extension && !js

package sdk

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A VPN component whose network's zones move as a hand-off reaches it.
type testingMovingNameZonesDevice struct {
	*testingNameZonesDevice
	moved func()
}

func (self *testingMovingNameZonesDevice) forwardingHandOff(handOff *bridge.ForwardingHandOff) error {
	self.moved()
	return self.testingNameZonesDevice.forwardingHandOff(handOff)
}

// A label that landed after the core made the hand-off and before the component held it follows at the setup's own end:
// the change woke the loop while the component could take no zone.
func TestNameZonesThatMoveDuringTheSetupFollowIt(t *testing.T) {
	labelZone, aliasZone := "a7q2m9x4k1.zone.example", "team-alpha.zone.example"
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNoneLive, nameZones: []string{labelZone}}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	device := &testingMovingNameZonesDevice{
		testingNameZonesDevice: &testingNameZonesDevice{testingForwardingChannel: channel, zones: make(chan []string, 8)},
		moved:                  func() { core.setNameZones(labelZone, aliasZone) },
	}
	local := testingSetupSidecar(t, core, channel)
	forwarding := local.forwardingState()
	forwarding.stateLock.Lock()
	forwarding.device = device
	forwarding.stateLock.Unlock()
	if err := local.runForwardingSetup(false); err != nil {
		t.Fatal(err)
	}
	if handOffs := channel.handOffs; len(handOffs) != 1 || !slices.Equal(handOffs[0].GetNameZones(), []string{labelZone}) {
		t.Fatalf("the hand-offs: %v", handOffs)
	}
	select {
	case zones := <-device.zones:
		if !slices.Equal(zones, []string{labelZone, aliasZone}) {
			t.Fatalf("the component was handed %v", zones)
		}
	default:
		t.Fatal("the zones that moved during the setup were not handed")
	}
}
