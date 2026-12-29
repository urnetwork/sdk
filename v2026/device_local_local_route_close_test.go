package sdk

import (
	"context"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// An upstream of the local route whose reads return when the test hands them a
// datagram, also after its close: a read can have its datagram before the
// socket closes and return only after.
type lastDatagramUpstream struct {
	datagrams chan []byte
}

func (self *lastDatagramUpstream) Read(buffer []byte) (int, error) {
	return copy(buffer, <-self.datagrams), nil
}

func (self *lastDatagramUpstream) Write(payload []byte) (int, error) { return len(payload), nil }
func (self *lastDatagramUpstream) Close() error                      { return nil }
func (self *lastDatagramUpstream) LocalAddr() net.Addr               { return &net.UDPAddr{} }
func (self *lastDatagramUpstream) RemoteAddr() net.Addr              { return &net.UDPAddr{} }
func (self *lastDatagramUpstream) SetDeadline(time.Time) error       { return nil }
func (self *lastDatagramUpstream) SetReadDeadline(time.Time) error   { return nil }
func (self *lastDatagramUpstream) SetWriteDeadline(time.Time) error  { return nil }

// The generator of one connection's window, which the device closes last.
type closeNotedGenerator struct {
	testingDnsOwnerGenerator
	closeOnce sync.Once
	closed    chan struct{}
}

func (self *closeNotedGenerator) CloseAndWait(context.Context) error {
	self.closeOnce.Do(func() { close(self.closed) })
	return nil
}

// Waits until no goroutine of the process runs a function of the given name.
func waitForNoGoroutineIn(t *testing.T, function string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		running := false
		for stack := range captureGoroutineStacks() {
			running = running || strings.Contains(stack, function)
		}
		if !running {
			return
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("%s still runs", function)
		}
	}
}

// A device that changes its location, or disconnects, closes its old window and
// gives the window's memory back, also when flows on its local route read a last
// datagram meanwhile. The device closes the window's generator once the window's
// client has finished closing, which waits for the local route's flows and for
// each packet they queued. So does the device's own close.
//
// A desktop's settings: its local route's flows have a reader each. Their reads
// return here once the workers that deliver their packets have ended with the
// old window (connect TestLocalUserNatFinishesClosingAfterItsFlowsLastDatagrams).
func TestDeviceLocalClosesItsOldWindowAfterTheLocalRoutesLastDatagrams(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	for _, change := range []struct {
		name string
		run  func(device *DeviceLocal)
	}{
		{"another location", func(device *DeviceLocal) {
			device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}})
		}},
		{"a disconnect", func(device *DeviceLocal) { device.SetConnectLocation(nil) }},
	} {
		const flowCount = 32
		opened := make(chan *lastDatagramUpstream, flowCount)
		generators := make(chan *closeNotedGenerator, 4)
		fixture := testingPairedAuthSpace(t)
		fixture.seedDistinctLogin(t)
		settings := defaultDeviceLocalSettingsForPlatformPolicy("linux", false)
		settings.DisableLogging = true
		// a provider's own packets are not this test's
		settings.AllowProvider = false
		settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
			generator := &closeNotedGenerator{closed: make(chan struct{})}
			generators <- generator
			return generator
		}
		settings.LocalDialContextSettings = &connect.DialContextSettings{DialContext: func(context.Context, string, string) (net.Conn, error) {
			upstream := &lastDatagramUpstream{datagrams: make(chan []byte)}
			opened <- upstream
			return upstream, nil
		}}
		device, err := newDeviceLocalWithOverridesForPlatform(
			fixture.networkSpace, fixture.initialJwt, "last-datagrams", "test", "0",
			fixture.instanceId, settings, connect.NewId(), false,
		)
		if err != nil {
			t.Fatalf("build the device: %v", err)
		}
		received := make(chan struct{}, flowCount)
		unsub := device.AddReceivePacketCallback(func(connect.TransferPath, protocol.ProvideMode, *connect.IpPath, []byte) {
			received <- struct{}{}
		})
		device.SetUpgradeMuxSettings(nil)
		hosts := NewStringList()
		hosts.Add("0.0.0.0/0")
		overrides := NewBlockActionOverrideList()
		overrides.Add(NewRouteLocallyOverride(NewId(), hosts))
		device.SetBlockActionOverrides(overrides)
		device.SetConnectLocation(testingStoredLocation("first"))
		generator := <-generators
		oldWindow := weak.Make(device.activityMultiClient.Load())
		packetsBefore := poolOutstanding()

		tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
		upstreams := []*lastDatagramUpstream{}
		for flow := range flowCount {
			packet := craftIpv4Packet(connect.IpProtocolUdp, tunIp, 30000+flow, net.IPv4(203, 0, 113, 12).To4(), 443, false, []byte("open"))
			if !device.SendPacket(packet, int32(len(packet))) {
				t.Fatalf("%s: the device did not take flow %d's packet", change.name, flow)
			}
			select {
			case upstream := <-opened:
				upstreams = append(upstreams, upstream)
			case <-time.After(30 * time.Second):
				t.Fatalf("%s: flow %d did not open on the local route", change.name, flow)
			}
		}
		// each flow has a datagram delivered, so every worker runs, and waits
		// in its next read
		for flow, upstream := range upstreams {
			upstream.datagrams <- []byte("first")
			select {
			case <-received:
			case <-time.After(30 * time.Second):
				t.Fatalf("%s: flow %d's datagram did not arrive", change.name, flow)
			}
		}

		change.run(device)
		if device.activityMultiClient.Load() == oldWindow.Value() {
			t.Fatalf("%s: the device kept its window", change.name)
		}
		waitForNoGoroutineIn(t, "(*udpReceiveDispatchShard).run")
		for _, upstream := range upstreams {
			upstream.datagrams <- make([]byte, 2048)
		}

		select {
		case <-generator.closed:
		case <-time.After(10 * time.Second):
			t.Errorf("%s: the old window was not closed", change.name)
			continue
		}
		if packets := poolOutstanding() - packetsBefore; 0 < packets {
			t.Errorf("%s: %d packets were not released", change.name, packets)
		}
		upstreams = nil
		for deadline := time.Now().Add(10 * time.Second); oldWindow.Value() != nil; time.Sleep(10 * time.Millisecond) {
			runtime.GC()
			if deadline.Before(time.Now()) {
				t.Errorf("%s: the old window's memory is still held", change.name)
				break
			}
		}

		unsub()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("%s: the device did not finish closing: %v", change.name, err)
		}
		cancel()
	}
}
