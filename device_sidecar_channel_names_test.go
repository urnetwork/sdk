//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const testingNameZone, testingNameAliasZone = "a7q2m9x4k1.users.example", "team.users.example"

// What the Forwarder that the phone's device runs for networkId compiles names from.
func testingForwarderNames(t *testing.T, device *DeviceLocal, networkId connect.Id) *sidecar.BridgeNameZones {
	t.Helper()
	role, err := device.forwardingHost().role(networkId, false)
	if err != nil || role == nil || role.currentForwarder() == nil {
		t.Fatalf("no forwarder runs: %v", err)
	}
	return role.currentForwarder().NameZones()
}

// In the component as a phone builds it, over its end of the device RPC: nothing is taken before the network's own
// hand-off, and its Forwarder starts with no zone; a hand-over and a change reach the one running; published names the
// app has not read take none away; and a component restarted with no app has the last ones. What is kept is sealed.
func TestForwardNameZonesReachTheForwarderAndOutliveARestart(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	hand := func(names *DeviceRemoteForwardingNameZones) error {
		return (&DeviceLocalRpc{deviceLocal: device}).ForwardingNameZones(names, nil)
	}
	first := &DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: []string{testingNameZone}, PublishedNames: []string{"blog"}, PublishedNamesKnown: true}
	if err := hand(first); err == nil {
		t.Fatal("zones were taken for a network with no forwarding role")
	}
	if _, err := device.forwardingHost().keys(networkId); err != nil {
		t.Fatal(err)
	}
	if err := hand(first); err == nil {
		t.Fatal("zones were taken before the hand-off")
	}
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	if names := testingForwarderNames(t, device, networkId); names != nil {
		t.Fatalf("before the hand-over the Forwarder has %+v", names)
	}
	check := func(when string, zones []string, publishedNames []string) {
		t.Helper()
		names := testingForwarderNames(t, device, networkId)
		if names == nil || !slices.Equal(names.Zones, zones) || !slices.Equal(names.PublishedNames, publishedNames) {
			t.Fatalf("%s the Forwarder has %+v, want %v and %v", when, names, zones, publishedNames)
		}
	}
	if err := hand(first); err != nil {
		t.Fatal(err)
	}
	check("after the hand-over", []string{testingNameZone}, []string{"blog"})
	both := []string{testingNameZone, testingNameAliasZone}
	if err := hand(&DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: both}); err != nil {
		t.Fatal(err)
	}
	check("after an alias", both, []string{"blog"})

	for name, refused := range map[string]*DeviceRemoteForwardingNameZones{
		"nothing":         nil,
		"no zone":         {NetworkId: networkId},
		"no network":      {Zones: both},
		"another network": {NetworkId: connect.NewId(), Zones: both},
		"a top domain":    {NetworkId: networkId, Zones: []string{"example."}},
		"an empty label":  {NetworkId: networkId, Zones: []string{".users.example"}},
		"past the bound":  {NetworkId: networkId, Zones: both, PublishedNames: []string{strings.Repeat("a", deviceForwardNameZonesMaxByteCount)}, PublishedNamesKnown: true},
	} {
		if err := hand(refused); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	check("after what was refused", both, []string{"blog"})

	fileCount := 0
	if err := filepath.WalkDir(forward.stateDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(testingNameZone)) {
			t.Errorf("%s holds a zone in the clear", filepath.Base(path))
		}
		fileCount += 1
		return err
	}); err != nil || fileCount == 0 {
		t.Fatalf("the component's files: %d, %v", fileCount, err)
	}

	testingJoinDeviceRole(t, device)
	device = forward.device(t, nil)
	testingForwardStarted(t, device, networkId)
	check("after a restart", both, []string{"blog"})
	if err := hand(&DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: both, PublishedNamesKnown: true}); err != nil {
		t.Fatal(err)
	}
	check("once the zone publishes nothing", both, nil)
}

// On a phone whose component has the zones and no state yet, a private name is told to ask again through the mux the phone
// builds; so it is after a restart with no app, before anything was handed over again. Before the first hand-over nothing
// waits; a name outside the zones never does, nor one the network's zone is known to publish.
func TestForwardPrivateNameWaitsForTheStateOnTheDevice(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	const name = "laptop." + testingNameZone
	waits := func(device *DeviceLocal, name string) bool {
		t.Helper()
		device.stateLock.Lock()
		zone := device.bridgeZone
		device.stateLock.Unlock()
		waitingZone, ok := zone.(connect.WaitingLocalZone)
		if !ok {
			t.Fatal("the pending component holds no zone that can wait")
		}
		_, _, owned, waits := waitingZone.AnswerOrWait(name, 1)
		if owned {
			t.Fatal("a name is owned with no state")
		}
		return waits
	}
	if waits(device, name) {
		t.Error("a name waits before the zones were handed over")
	}
	const published = "blog." + testingNameZone
	names := &DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: []string{testingNameZone}}
	if err := device.forwardingNameZones(names); err != nil {
		t.Fatal(err)
	}
	if !waits(device, published) {
		t.Error("a name passes before it is known what the zone publishes")
	}
	names.PublishedNames, names.PublishedNamesKnown = []string{"blog"}, true
	if err := device.forwardingNameZones(names); err != nil {
		t.Fatal(err)
	}
	ask := func(device *DeviceLocal, id uint16) {
		t.Helper()
		device.SetUpgradeMuxSettings(testingDnsOwnerSettings())
		device.SetConnectLocation(testingStoredLocation("private-names"))
		capture := newTestingTunCapture(t, device)
		addresses := device.TunnelDnsAddressesIpv4()
		if addresses == nil || addresses.Len() == 0 {
			t.Fatal("CONTROL FAILED: the mux advertises no DNS address")
		}
		query := testingDeviceRoleDnsQuery(t, netip.MustParseAddr(addresses.Get(0)), id, name)
		if !device.SendPacket(query, int32(len(query))) {
			t.Fatal("the mux did not claim the query")
		}
		if reply := capture.dnsReply(t, id); reply.rcode != dnsmessage.RCodeServerFailure || len(reply.answers) != 0 {
			t.Errorf("the name was answered %v, %v", reply.rcode, reply.answers)
		}
		if waits(device, "laptop.elsewhere.example") {
			t.Error("a name outside the zones waits")
		}
		if waits(device, published) {
			t.Error("a published name waits")
		}
	}
	ask(device, 4301)
	testingJoinDeviceRole(t, device)
	ask(forward.device(t, nil), 4302)
}

// A role's bridge as the router's zone reads it.
type testingZoneBridge struct {
	deviceBridgeOwned
	zone connect.LocalZone
}

func (self *testingZoneBridge) LocalZone() connect.LocalZone {
	return self.zone
}

// A zone with one answer to every name.
type testingWaitingZone struct {
	addresses []netip.Addr
	waits     bool
}

func (self *testingWaitingZone) Answer(host string, qtype uint16) ([]netip.Addr, uint32, bool) {
	return self.addresses, 60, self.addresses != nil
}

func (self *testingWaitingZone) AnswerOrWait(host string, qtype uint16) ([]netip.Addr, uint32, bool, bool) {
	return self.addresses, 60, self.addresses != nil, self.waits
}

// Over several networks a name waits where it does for any of them, and one that a network owns is answered whatever
// another's waits for, in either order.
func TestDeviceBridgeRouterZoneWaitsForAnyRole(t *testing.T) {
	address := netip.MustParseAddr("100.80.1.4")
	none := &testingZoneBridge{}
	passing := &testingZoneBridge{zone: &testingWaitingZone{}}
	waiting := &testingZoneBridge{zone: &testingWaitingZone{waits: true}}
	owning := &testingZoneBridge{zone: &testingWaitingZone{addresses: []netip.Addr{address}}}
	for name, test := range map[string]struct {
		bridges      []*testingZoneBridge
		owned, waits bool
	}{
		"nothing":            {bridges: []*testingZoneBridge{none, passing}},
		"one waits":          {bridges: []*testingZoneBridge{waiting, passing, none}, waits: true},
		"owned after a wait": {bridges: []*testingZoneBridge{waiting, owning}, owned: true},
		"owned first":        {bridges: []*testingZoneBridge{owning, waiting}, owned: true},
	} {
		roles := []deviceBridgeRouterRole{}
		for _, bridge := range test.bridges {
			roles = append(roles, deviceBridgeRouterRole{networkId: connect.NewId(), bridge: bridge})
		}
		zone := &deviceBridgeZone{bridge: newDeviceBridgeRouter(roles)}
		addresses, _, owned, waits := zone.AnswerOrWait("laptop."+testingNameZone, 1)
		if owned != test.owned || waits != test.waits || owned && !slices.Equal(addresses, []netip.Addr{address}) {
			t.Errorf("%s: answered %v, owned %v, waits %v", name, addresses, owned, waits)
		}
	}
}

// An extension's side of the call, recording it.
type testingForwardingNameZonesRpc struct {
	taken chan *DeviceRemoteForwardingNameZones
}

func (self *testingForwardingNameZonesRpc) ForwardingNameZones(names *DeviceRemoteForwardingNameZones, _ RpcVoid) error {
	self.taken <- names
	return nil
}

// Over the device RPC the zones and names arrive whole, and that none are published apart from not having read them; an
// extension built before the call answers it unknown, the session up.
func TestDeviceForwardingNameZonesOverTheRpc(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	extension := &testingForwardingNameZonesRpc{taken: make(chan *DeviceRemoteForwardingNameZones, 2)}
	testExtenderProvideDeviceProcess(t, deviceRemote, extension)
	networkId := connect.NewId()
	zones := []string{testingNameZone, testingNameAliasZone}
	for _, names := range []*sidecar.BridgeNameZones{{Zones: zones}, {Zones: zones, PublishedNames: []string{}}, {Zones: zones, PublishedNames: []string{"blog"}}} {
		if err := deviceRemote.forwardingNameZones(deviceRemoteForwardingNameZonesOf(networkId, names)); err != nil {
			t.Fatal(err)
		}
		taken := <-extension.taken
		if taken.NetworkId != networkId || !slices.Equal(taken.Zones, zones) || !slices.Equal(taken.PublishedNames, names.PublishedNames) ||
			taken.PublishedNamesKnown != (names.PublishedNames != nil) {
			t.Errorf("%+v arrived as %+v", names, taken)
		}
	}

	older := newTestDeviceRemoteWithNoService(t)
	testExtenderProvideDeviceProcess(t, older, &testingOptionalMethodRpc{})
	if err := older.forwardingNameZones(&DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: zones}); !errors.Is(err, errDeviceForwardingUnreachable) {
		t.Fatalf("an older extension's answer: %v", err)
	}
	if !older.GetRemoteConnected() {
		t.Fatal("the unknown method tore the RPC session down")
	}
}

// A hand-over stays within the component's bound, whatever the network publishes.
func TestForwardingNameZonesAreHandedWithinTheBound(t *testing.T) {
	names := &sidecar.BridgeNameZones{Zones: []string{testingNameZone}}
	for range deviceForwardNameZonesMaxByteCount / 32 {
		names.PublishedNames = append(names.PublishedNames, strings.Repeat("a", 60))
	}
	carried := deviceRemoteForwardingNameZonesOf(connect.NewId(), names)
	if err := carried.check(); err != nil || len(carried.PublishedNames) == 0 || len(names.PublishedNames) <= len(carried.PublishedNames) {
		t.Fatalf("%d of %d names handed: %v", len(carried.PublishedNames), len(names.PublishedNames), err)
	}
}

// A core that tells the private names' zones a test gives it.
type testingNameZonesCore struct {
	*testingSetupCore
	names chan *sidecar.BridgeNameZones
}

func (self *testingNameZonesCore) FollowBridgeNameZones(ctx context.Context, settings *sidecar.BridgeNameZonesSettings, set func(names *sidecar.BridgeNameZones)) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case names := <-self.names:
				set(names)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// A VPN component that takes zones only once it holds a hand-off, as a phone's does.
type testingNameZonesDevice struct {
	*testingAttachedForwardingDevice
	taken   chan *DeviceRemoteForwardingNameZones
	refused chan struct{}
}

func (self *testingNameZonesDevice) forwardingNameZones(names *DeviceRemoteForwardingNameZones) error {
	if self.handOffCount() == 0 {
		self.refused <- struct{}{}
		return errDeviceBridgeLegacy
	}
	self.taken <- names
	return nil
}

func newTestingNameZonesDevice() *testingNameZonesDevice {
	return &testingNameZonesDevice{
		testingAttachedForwardingDevice: &testingAttachedForwardingDevice{
			testingForwardingChannel: &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}},
			handed:                   make(chan struct{}, 8),
		},
		taken:   make(chan *DeviceRemoteForwardingNameZones, 8),
		refused: make(chan struct{}, 8),
	}
}

// The app gives its Sidecar the device and nothing more, as SidecarAppHost does: the zones the core tells reach the VPN
// component after the hand-off it first lacks, each change of them does, and another device is handed them anew.
func TestTheAppsSidecarHandsTheNameZonesToItsVpnComponent(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	t.Cleanup(func() { world.close(t, local) })
	core := &testingNameZonesCore{
		testingSetupCore: &testingSetupCore{networkId: sidecar.NewId(), witnessPin: &bridge.AuthPin{Version: 4}},
		names:            make(chan *sidecar.BridgeNameZones),
	}
	forwarding := local.forwardingState()
	forwarding.core = core
	forwarding.settings.WitnessInterval = time.Hour
	device := newTestingNameZonesDevice()
	role := &sidecarAppLocal{owner: local}
	role.setForwardingDevice(device)

	guard := time.After(testSidecarTimeout)
	tell := func(names *sidecar.BridgeNameZones) {
		t.Helper()
		select {
		case core.names <- names:
		case <-guard:
			t.Fatal("the core's zones are not followed")
		}
	}
	take := func(device *testingNameZonesDevice, when string, zones ...string) {
		t.Helper()
		select {
		case names := <-device.taken:
			if names.NetworkId != connect.Id(core.networkId) || !slices.Equal(names.Zones, zones) {
				t.Fatalf("%s: the component was handed %+v", when, names)
			}
		case <-guard:
			t.Fatalf("%s: the component was handed nothing", when)
		}
	}
	tell(&sidecar.BridgeNameZones{Zones: []string{testingNameZone}})
	select {
	case <-device.refused:
	case <-guard:
		t.Fatal("the zones never reached the component")
	}
	core.stateLock.Lock()
	core.due = sidecar.ForwardingSetupNewClientGeneration
	core.stateLock.Unlock()
	if err := local.runForwardingSetup(false); err != nil {
		t.Fatal(err)
	}
	take(device, "after the hand-off", testingNameZone)
	tell(&sidecar.BridgeNameZones{Zones: []string{testingNameZone, testingNameAliasZone}})
	take(device, "after an alias", testingNameZone, testingNameAliasZone)

	next := newTestingNameZonesDevice()
	next.handOffs = device.handOffs
	role.setForwardingDevice(next)
	take(next, "on another device", testingNameZone, testingNameAliasZone)
	if len(device.taken) != 0 {
		t.Fatal("the device let go was handed zones again")
	}
}
