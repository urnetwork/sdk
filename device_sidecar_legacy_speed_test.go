//go:build !ios_extension && !js

package sdk

// Every packet of the VPN passes the device role's check, in networks without Sidecar too. This holds that such a
// network's device sends as one built without the role: on the same route, without an allocation, and it logs what a
// packet costs each. The times are a report alone, since a loaded machine moves them.
//
//	go test -run TestANetworkWithoutSidecarSendsAsBefore -v .

import (
	"slices"
	"testing"
	"time"

	"github.com/google/gopacket/layers"
)

func TestANetworkWithoutSidecarSendsAsBefore(t *testing.T) {
	const roundCount, packetCount, burstPacketCount = 41, 20_000, 32
	type side struct {
		name          string
		device        *DeviceLocal
		route         *testingCountingRoute
		single, burst []time.Duration
	}
	sides := []*side{{name: "without the role"}, {name: "with the whole role"}}
	for i, side := range sides {
		role := newTestingDeviceRole(t)
		side.device = role.device(t, func(settings *DeviceLocalSettings) {
			settings.setBridgeReleaseGates(i == 1, i == 1, i == 1)
		})
		// the device's own snapshot, its bridge among it, over a route that only counts
		side.route = &testingCountingRoute{}
		route := *side.device.sendRoute.Load()
		if route.bridge != nil {
			t.Fatalf("%s: a network without Sidecar has a bridge", side.name)
		}
		route.remoteUserNatClient, route.upgradeMux = side.route, nil
		side.device.sendRoute.Store(&route)
	}
	packet := testingDeviceRolePacket(t, testingDeviceRoleOutside, layers.IPProtocolUDP, 9, make([]byte, 1200))
	burst := make([][]byte, burstPacketCount)
	for i := range burst {
		burst[i] = packet
	}
	// the sides take turns, so the machine's other work falls on both
	for range roundCount {
		for _, side := range sides {
			started := time.Now()
			for range packetCount {
				if !side.device.sendPacket(packet) {
					t.Fatalf("%s: a packet was refused", side.name)
				}
			}
			side.single = append(side.single, time.Since(started)/packetCount)
			started = time.Now()
			for range packetCount / burstPacketCount {
				if side.device.sendPacketsWithPolicy(burst, true) != burstPacketCount {
					t.Fatalf("%s: a burst was refused", side.name)
				}
			}
			side.burst = append(side.burst, time.Since(started)/packetCount)
		}
	}
	for _, side := range sides {
		if want := roundCount * (packetCount + packetCount/burstPacketCount*burstPacketCount); side.route.packetCount != want {
			t.Errorf("%s: %d of %d packets took today's route", side.name, side.route.packetCount, want)
		}
		if allocs := profiledAllocsPerRun(t, 1000, func() { side.device.sendPacket(packet) }); allocs != 0 {
			t.Errorf("%s: a packet allocates %v", side.name, allocs)
		}
		if allocs := profiledAllocsPerRun(t, 1000, func() { side.device.sendPacketsWithPolicy(burst, true) }); allocs != 0 {
			t.Errorf("%s: a burst allocates %v", side.name, allocs)
		}
		slices.Sort(side.single)
		slices.Sort(side.burst)
		t.Logf("%s: a packet alone %v (least %v), in a burst of %d %v (least %v)", side.name,
			side.single[roundCount/2], side.single[0], burstPacketCount, side.burst[roundCount/2], side.burst[0])
	}
}
