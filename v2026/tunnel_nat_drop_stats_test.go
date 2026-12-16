package sdk

// The device's packet stats count the packets its tunnel nat drops because no
// tun mapped their source (connect PacketStats.TunnelNatUnheldIpv4DropPacketCount
// and its siblings), where listeners, GetPacketStats and an app process's rpc
// copy read them.

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Keeps the last stats it was told of, and signals each.
type tunnelNatDropStatsTestListener struct {
	stateLock sync.Mutex
	last      *PacketStats
	changed   chan struct{}
}

func (self *tunnelNatDropStatsTestListener) PacketStatsChanged(packetStats *PacketStats) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.last = packetStats
	}()
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

func (self *tunnelNatDropStatsTestListener) lastStats() *PacketStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.last
}

// A device sends packets from sources its tunnel nat does not hold, an IPv4
// and an IPv6 address of its lan, as a weak-host OS routes into the tun for a
// socket bound to the Wi-Fi address, until the nat has dropped some of each
// family, which it does once the device's multi client takes its packets.
// Every send has returned by then, and a send crosses the nat and the multi
// client's count before it returns, so the stats GetPacketStats reads count
// every drop the nat counted, by family; the rpc's copy for an app's process
// keeps them; and the packet stats listener is told of them within an epoch.
// Before, no stat counted them.
func TestDeviceLocalPacketStatsCountUnheldSourceDrops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	providerClient, _ := startTunnelAddressTestProvider(t, ctx)
	device := newTunnelAddressTestDevice(t, ctx, providerClient, tunnelAddressTestLans[0], connect.NewId())
	listener := &tunnelNatDropStatsTestListener{changed: make(chan struct{}, 1)}
	sub := device.AddPacketStatsChangeListener(listener)
	defer sub.Close()
	natCounts := func() [3]int64 {
		ipv4, ipv6, other := device.tunnelNat.UnheldSourceDropCounts()
		return [3]int64{int64(ipv4), int64(ipv6), int64(other)}
	}

	round := 0
	send := func() {
		for _, source := range []string{"192.168.1.23", "2001:db8:aaaa::1234"} {
			packet := tunnelAddressTestDatagram(netip.MustParseAddr(source), fmt.Sprintf("unheld %d", round))
			device.SendPacket(packet, int32(len(packet)))
		}
		round += 1
	}
	resend := time.NewTicker(50 * time.Millisecond)
	defer resend.Stop()
	timeout := time.After(60 * time.Second)
	for {
		send()
		if counts := natCounts(); 0 < counts[0] && 0 < counts[1] {
			break
		}
		select {
		case <-resend.C:
		case <-timeout:
			t.Fatalf("the nat counted unheld drops %v (ipv4, ipv6, other) after %d rounds", natCounts(), round)
		}
	}

	want := natCounts()
	if int64(round) < want[0] || int64(round) < want[1] || want[2] != 0 {
		t.Fatalf("the nat counted unheld drops %v (ipv4, ipv6, other) for %d rounds", want, round)
	}
	stats := device.GetPacketStats()
	if got := tunnelNatDropStatsTestCounts(stats); got != want {
		t.Fatalf("the packet stats count unheld drops %v (ipv4, ipv6, other), the nat %v", got, want)
	}
	wired := gobRoundTrip(t, &DeviceRemotePacketStats{PacketStats: newPacketStatsRpc(stats, true)})
	if got := tunnelNatDropStatsTestCounts(wired.PacketStats.toPacketStats(true)); got != want {
		t.Fatalf("the rpc copy counts unheld drops %v (ipv4, ipv6, other), want %v", got, want)
	}
	reportTimeout := time.After(60 * time.Second)
	for {
		reported := [3]int64{}
		if last := listener.lastStats(); last != nil {
			reported = tunnelNatDropStatsTestCounts(last)
		}
		if reported == want {
			break
		}
		select {
		case <-listener.changed:
		case <-reportTimeout:
			t.Fatalf("the packet stats listener was told of unheld drops %v (ipv4, ipv6, other), want %v", reported, want)
		}
	}
}
