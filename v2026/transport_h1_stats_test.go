package sdk

import (
	"bytes"
	"encoding/gob"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestH1ConnectionStatsRpcRoundTripAndLegacyDefaults(t *testing.T) {
	stats := packetStatsFromConnect(testConnectTransportPacketStats())
	want := connect.H1ConnectionStatsSnapshot{WebSocketConnectionCount: 2, H1PlusConnectionCount: 3}
	applyH1ConnectionStats(stats, want)
	wired := gobRoundTrip(t, &DeviceRemotePacketStats{PacketStats: newPacketStatsRpc(stats, true)})
	got := wired.PacketStats.toPacketStats(true)
	if connections := h1ConnectionStatsFromPacketStats(got); connections != want {
		t.Fatalf("RPC lost active H1 selection: got %+v want %+v", connections, want)
	}
	assertSdkTransportStatsReconcile(t, got)
	for _, row := range got.TransportStats.getAll() {
		if row.TransportType != TransportTypeH1 && (row.H1PlusConnectionCount != 0 || row.H1WebSocketConnectionCount != 0) {
			t.Fatal("H1 negotiation leaked to another carrier")
		}
	}
	// An old peer's Gob shape omits the additive fields. Absence must mean H1,
	// never an assumed successful H1+ upgrade.
	legacy := struct {
		TransportType string
		Stats         *PacketStatsRpc
	}{TransportTypeH1, &PacketStatsRpc{RemoteEgressByteCount: 42}}
	var wire bytes.Buffer
	if err := gob.NewEncoder(&wire).Encode(legacy); err != nil {
		t.Fatal(err)
	}
	var decoded TransportPacketStatsRpc
	if err := gob.NewDecoder(&wire).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.H1PlusConnectionCount != 0 || decoded.H1WebSocketConnectionCount != 0 || decoded.Stats.RemoteEgressByteCount != 42 {
		t.Fatalf("legacy stats changed: %+v", decoded)
	}
}
