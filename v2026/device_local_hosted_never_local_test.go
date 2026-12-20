// A hosted device never routes locally: its multi client has no local route
// (connect MultiClientSettings.NeverRouteLocally), set from HostedIncompatible
// by applyDeviceLocalWindowClientSettings. Through a real DeviceLocal and the
// multi client it builds, with the client role's default security policy, an
// empty generator (nothing egresses to a provider) and a local route that
// dials in the process and records each address:
//
//   - a hosted device keeps a destination the safety rules drop blocked under
//     an allow and a catch-all allow set through SetBlockActionOverrides, and
//     blocks SMTP's port 25 with a reset; nothing reaches its local route;
//   - a device on the user's own device still routes the allowed drop and
//     port 25 locally, as before.
package sdk

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// The tunnel-side source and the destinations. The documentation addresses
// are public to the security policy and are never sent to.
var (
	// tcp/22, a privileged port the port policy drops
	testing_hostedNeverLocalDroppedIp = net.ParseIP("203.0.113.22")
	testing_hostedNeverLocalSmtpIp    = net.ParseIP("198.51.100.25")
)

type testing_hostedNeverLocalDevice struct {
	device *DeviceLocal
	// the addresses the local route was asked to dial
	localDials chan string
	// copies of the packets delivered back to the tunnel
	received chan []byte
}

func testing_newHostedNeverLocalDevice(t *testing.T, hosted bool, configure ...func(*DeviceLocalSettings)) *testing_hostedNeverLocalDevice {
	t.Helper()
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.AllowProvider = false
	settings.HostedIncompatible = hosted
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &testingDnsOwnerGenerator{}
	}
	localDials := make(chan string, 16)
	settings.LocalDialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			select {
			case localDials <- address:
			default:
			}
			return nil, errors.New("the test dials nothing")
		},
	}
	for _, apply := range configure {
		apply(settings)
	}
	device, err := newDeviceLocalWithOverrides(
		fixture.networkSpace,
		fixture.initialJwt,
		"hosted-never-local",
		"test",
		"0",
		fixture.instanceId,
		settings,
		connect.NewId(),
	)
	if err != nil {
		t.Fatalf("build the device: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("join the device: %v", err)
		}
	})
	received := make(chan []byte, 16)
	unsub := device.AddReceivePacketCallback(func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		// borrowed for the call
		select {
		case received <- append([]byte(nil), packet...):
		default:
		}
	})
	t.Cleanup(unsub)
	// as the proxy service builds its hosted devices: no upgrade mux
	device.SetUpgradeMuxSettings(nil)
	device.SetConnectLocation(testingStoredLocation("hosted-never-local"))
	return &testing_hostedNeverLocalDevice{
		device:     device,
		localDials: localDials,
		received:   received,
	}
}

// Sends one TCP SYN through the device, from the platform tun's address, which
// the device's tunnel nat holds, and answers whether the route took it.
func (self *testing_hostedNeverLocalDevice) sendSyn(destinationIp net.IP, destinationPort int) bool {
	packet := craftIpv4Packet(connect.IpProtocolTcp, net.ParseIP(self.device.TunnelLocalAddress()), 43122, destinationIp, destinationPort, true, nil)
	return self.device.SendPacket(packet, int32(len(packet)))
}

func (self *testing_hostedNeverLocalDevice) allowAll(t *testing.T) {
	t.Helper()
	overrides := NewBlockActionOverrideList()
	overrides.Add(&BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testing_stringList(testing_hostedNeverLocalDroppedIp.String()),
		BlockOverride: &BlockOverride{Block: false},
	})
	overrides.Add(&BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testing_stringList("0.0.0.0/0", "::/0"),
		BlockOverride: &BlockOverride{Block: false},
	})
	self.device.SetBlockActionOverrides(overrides)
	if self.device.GetBlockActionOverrides().Len() != 2 {
		t.Fatal("the device did not keep the allows")
	}
}

func TestApplyDeviceLocalWindowClientSettingsHostedHasNoLocalRoute(t *testing.T) {
	for _, deviceLocalSettings := range []*DeviceLocalSettings{DefaultDeviceLocalSettings(), DefaultLowMemoryDeviceLocalSettings()} {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, deviceLocalSettings)
		if settings.NeverRouteLocally {
			t.Fatal("a device on the user's own device lost its local route")
		}
	}
	hosted := DefaultLowMemoryDeviceLocalSettings()
	hosted.HostedIncompatible = true
	settings := connect.DefaultMultiClientSettings()
	applyDeviceLocalWindowClientSettings(settings, hosted)
	if !settings.NeverRouteLocally {
		t.Fatal("a hosted device's multi client has a local route")
	}
}

func TestHostedDeviceKeepsAllowedSafetyDropBlocked(t *testing.T) {
	hosted := testing_newHostedNeverLocalDevice(t, true)
	hosted.allowAll(t)

	if hosted.sendSyn(testing_hostedNeverLocalDroppedIp, 22) {
		t.Fatal("the hosted device took the dropped destination")
	}
	stats := hosted.device.GetPacketStats()
	if stats.BlockEgressPacketCount != 1 || stats.LocalEgressPacketCount != 0 || stats.RemoteEgressPacketCount != 0 {
		t.Fatalf("block %d local %d remote %d, want the allowed drop blocked", stats.BlockEgressPacketCount, stats.LocalEgressPacketCount, stats.RemoteEgressPacketCount)
	}

	// port 25 is blocked too, and refused with a reset
	if hosted.sendSyn(testing_hostedNeverLocalSmtpIp, 25) {
		t.Fatal("the hosted device took smtp")
	}
	stats = hosted.device.GetPacketStats()
	if stats.BlockEgressPacketCount != 2 || stats.LocalEgressPacketCount != 0 {
		t.Fatalf("smtp: block %d local %d, want blocked", stats.BlockEgressPacketCount, stats.LocalEgressPacketCount)
	}
	select {
	case packet := <-hosted.received:
		ipPath, err := connect.ParseIpPath(packet)
		if err != nil || ipPath.Protocol != connect.IpProtocolTcp || !ipPath.Rst ||
			!ipPath.SourceIp.Equal(testing_hostedNeverLocalSmtpIp) || ipPath.SourcePort != 25 {
			t.Fatalf("delivered %+v (%v), want a reset from the smtp destination", ipPath, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reset was delivered for smtp")
	}

	select {
	case dialed := <-hosted.localDials:
		t.Fatalf("the hosted device's local route dialed %s", dialed)
	default:
	}
}

func TestDeviceKeepsAllowedSafetyDropAndSmtpLocal(t *testing.T) {
	app := testing_newHostedNeverLocalDevice(t, false)
	app.allowAll(t)

	if !app.sendSyn(testing_hostedNeverLocalDroppedIp, 22) {
		t.Fatal("the allowed drop was not routed locally")
	}
	if !app.sendSyn(testing_hostedNeverLocalSmtpIp, 25) {
		t.Fatal("smtp was not routed locally")
	}
	stats := app.device.GetPacketStats()
	if stats.LocalEgressPacketCount != 2 || stats.BlockEgressPacketCount != 0 {
		t.Fatalf("local %d block %d, want both routed locally", stats.LocalEgressPacketCount, stats.BlockEgressPacketCount)
	}
	want := map[string]bool{
		net.JoinHostPort(testing_hostedNeverLocalDroppedIp.String(), "22"): true,
		net.JoinHostPort(testing_hostedNeverLocalSmtpIp.String(), "25"):    true,
	}
	deadline := time.After(5 * time.Second)
	for 0 < len(want) {
		select {
		case dialed := <-app.localDials:
			delete(want, dialed)
		case <-deadline:
			t.Fatalf("the local route did not dial %v", want)
		}
	}
}

// A hosted device's host learns of a refused port 25 packet through
// HostedSmtpAttempt, once per multi client, with nothing of the packet; the
// packets stay blocked. The window client settings carry the hook for a hosted
// device only.
func TestHostedDeviceSmtpAttemptCallsTheHost(t *testing.T) {
	attemptCount := atomic.Int64{}
	hosted := testing_newHostedNeverLocalDevice(t, true, func(settings *DeviceLocalSettings) {
		settings.HostedSmtpAttempt = func() {
			attemptCount.Add(1)
		}
	})
	for i, destinationIp := range []net.IP{testing_hostedNeverLocalSmtpIp, net.ParseIP("10.0.0.25"), net.ParseIP("127.0.0.1")} {
		if hosted.sendSyn(destinationIp, 25) {
			t.Fatalf("the hosted device took smtp to %s", destinationIp)
		}
		if count := attemptCount.Load(); count != 1 {
			t.Fatalf("smtp %d: the host was called %d times, want once", i, count)
		}
	}
	if stats := hosted.device.GetPacketStats(); stats.LocalEgressPacketCount != 0 || stats.BlockEgressPacketCount != 3 {
		t.Fatalf("local %d block %d, want the three blocked", stats.LocalEgressPacketCount, stats.BlockEgressPacketCount)
	}

	app := DefaultDeviceLocalSettings()
	app.HostedSmtpAttempt = func() {}
	settings := connect.DefaultMultiClientSettings()
	applyDeviceLocalWindowClientSettings(settings, app)
	if settings.NeverLocalSmtpAttempt != nil {
		t.Fatal("an app device's multi client carries the hosted smtp hook")
	}
}

// A device that is not hosted routes port 25 locally and never calls the hook.
func TestDeviceSmtpCallsNoHostedAttempt(t *testing.T) {
	attemptCount := atomic.Int64{}
	app := testing_newHostedNeverLocalDevice(t, false, func(settings *DeviceLocalSettings) {
		settings.HostedSmtpAttempt = func() {
			attemptCount.Add(1)
		}
	})
	if !app.sendSyn(testing_hostedNeverLocalSmtpIp, 25) {
		t.Fatal("smtp was not routed locally")
	}
	if count := attemptCount.Load(); count != 0 {
		t.Fatalf("a device that is not hosted called the hook %d times", count)
	}
}
