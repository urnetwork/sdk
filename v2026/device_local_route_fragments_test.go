//go:build !windows

package sdk

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A fragment of 208 or 232 payload bytes, neither its datagram's last nor
// complete with any other, in a packet of at most 256 bytes.
func routeFragmentPacket(ipVersion int, identification int, index int) []byte {
	if ipVersion == 4 {
		const payloadByteCount = 232
		packet := make([]byte, 20+payloadByteCount)
		packet[0] = 0x45
		binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
		binary.BigEndian.PutUint16(packet[4:6], uint16(identification))
		binary.BigEndian.PutUint16(packet[6:8], 0x2000|uint16(index*payloadByteCount/8))
		packet[8], packet[9] = 64, 17
		copy(packet[12:16], []byte{192, 0, 2, 10})
		copy(packet[16:20], []byte{203, 0, 113, 1})
		return packet
	}
	const payloadByteCount = 208
	packet := make([]byte, 40+8+payloadByteCount)
	packet[0] = 0x60
	binary.BigEndian.PutUint16(packet[4:6], uint16(8+payloadByteCount))
	packet[6], packet[7] = 44, 64
	copy(packet[8:24], []byte{0xfd, 15: 1})
	copy(packet[24:40], []byte{0x20, 0x01, 0x0d, 0xb8, 15: 1})
	packet[40] = 17
	binary.BigEndian.PutUint16(packet[42:44], uint16(index*payloadByteCount)|1)
	binary.BigEndian.PutUint32(packet[44:48], uint32(identification))
	return packet
}

// Apps send many small fragments while the device has no window and routes
// them itself, through each entry the apps' tunnels use: the packed batch, the
// descriptor loop's copies and the single packet. The nat keeps every one its
// caches have room for, in the smallest packet of the pool, and the device's
// ledger counts it until its datagram expires. It runs in a fresh process: the
// device drops a new flow's first packet while the process is over its memory
// line, and a process that ran other tests holds theirs.
func TestDeviceLocalRouteKeepsAndCountsSmallFragments(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	const (
		// what connect counts beside a fragment's packet and for a datagram
		// (natFragmentRowBytes, natFragmentDatagramBytes)
		fragmentRowByteCount      = ByteCount(256)
		fragmentDatagramByteCount = ByteCount(256)
		// what one nat's fragments may take (natFragmentMemoryBytes)
		natFragmentsByteCount = ByteCount(96 * 1024)
		cacheByteCount        = 16 * 1024
		datagramCount         = 16
	)
	smallest := connect.MessagePoolGet(1)
	packetByteCount := ByteCount(cap(smallest))
	connect.MessagePoolReturn(smallest)

	fixture := testingAuthClientShapeSpace(t)
	for _, entry := range []struct {
		name string
		send func(device *DeviceLocal, packet []byte) bool
	}{
		{name: "packed batch", send: func(device *DeviceLocal, packet []byte) bool {
			batch := binary.BigEndian.AppendUint16(nil, uint16(len(packet)))
			return device.SendPacketBatch(append(batch, packet...)) == 1
		}},
		{name: "descriptor loop", send: func(device *DeviceLocal, packet []byte) bool {
			var readBuffer [2048]byte
			n := copy(readBuffer[:], packet)
			return device.sendPacketsNoCopy([][]byte{ioLoopCopyPacket(readBuffer[:], n)}) == 1
		}},
		{name: "single packet", send: func(device *DeviceLocal, packet []byte) bool {
			return device.SendPacket(packet, int32(len(packet)))
		}},
	} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "android", true)
		settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, settings, true)
		device.SetRouteLocal(true)
		nat := device.transferMemory.nat
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()

		want := ByteCount(0)
		for i := range 2 * (cacheByteCount / int(packetByteCount)) {
			ipVersion, i := 4+2*(i%2), i/2
			want += packetByteCount + fragmentRowByteCount
			if i < datagramCount {
				want += fragmentDatagramByteCount
			}
			if !entry.send(device, routeFragmentPacket(ipVersion, 1+i%datagramCount, i/datagramCount)) {
				t.Fatalf("%s: the device refused IPv%d fragment %d", entry.name, ipVersion, i)
			}
			for {
				// the nat gives back the packet's own charge once it is done
				// with it
				changed := nat.CapacityNotify()
				counted, uncounted := nat.CountedCounts()
				if counted == want && uncounted == 0 {
					break
				}
				select {
				case <-changed:
				case <-timer.C:
					t.Fatalf("%s, IPv%d fragment %d: the ledger counted %d bytes and gave back %d, want %d and 0", entry.name, ipVersion, i, counted, uncounted, want)
				}
			}
		}
		if natFragmentsByteCount < want {
			t.Fatalf("%s: the fragments hold %d bytes, want at most %d", entry.name, want, natFragmentsByteCount)
		}
		t.Logf("%s: %d bytes", entry.name, want)
	}
}
