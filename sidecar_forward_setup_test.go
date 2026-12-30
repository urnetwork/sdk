//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A sidecar role's core a test scripts: what is due, and the setups it ran.
type testingSetupCore struct {
	stateLock sync.Mutex
	networkId sidecar.Id
	due       sidecar.ForwardingSetupReason
	confirmed int
	setUpKeys []*bridge.ForwardingKeys
	// what the next setups fail with, one each
	setUpErrs []error
	// how many of the next setups panic, before any of setUpErrs
	setUpPanicCount int
	// how many of the next witness reads panic
	witnessPanicCount int
	witnessPin        *bridge.AuthPin
	fork              bool
	refused           *bridge.AuthPin
	// the zones the network's names answer under, and who is told when they move
	nameZones          []string
	nameZonesCallbacks connect.CallbackList[func()]
	// who is told when the component may lack something
	changeCallbacks connect.CallbackList[func()]
}

func (self *testingSetupCore) AddForwardingCallback(callback func()) func() {
	callbackId := self.changeCallbacks.Add(callback)
	return func() { self.changeCallbacks.Remove(callbackId) }
}

func (self *testingSetupCore) PrivateNameZones() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.nameZones
}

func (self *testingSetupCore) AddNameZonesCallback(callback func()) func() {
	callbackId := self.nameZonesCallbacks.Add(callback)
	return func() { self.nameZonesCallbacks.Remove(callbackId) }
}

// Moves the zones and tells the callbacks, as the label table's change does.
func (self *testingSetupCore) setNameZones(zones ...string) {
	self.stateLock.Lock()
	self.nameZones = zones
	self.stateLock.Unlock()
	for _, callback := range self.nameZonesCallbacks.Get() {
		callback()
	}
}

func (self *testingSetupCore) NetworkId() *sidecar.Id {
	networkId := self.networkId
	return &networkId
}

func (self *testingSetupCore) ForwardingSetupDue(networkId sidecar.Id) (sidecar.ForwardingSetupReason, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.due, nil
}

func (self *testingSetupCore) ConfirmForwardingSetup(networkId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.confirmed += 1
	if self.due == sidecar.ForwardingSetupForeignRevocation {
		self.due = sidecar.ForwardingSetupNoneLive
	}
	return nil
}

func (self *testingSetupCore) SetUpForwarding(ctx context.Context, networkId sidecar.Id, keys *bridge.ForwardingKeys) (*bridge.ForwardingHandOff, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.due == sidecar.ForwardingSetupForeignRevocation {
		return nil, sidecar.ErrForwardingSetupNeedsConfirm
	}
	if 0 < self.setUpPanicCount {
		self.setUpPanicCount -= 1
		panic(errors.New("a synthetic panic"))
	}
	if 0 < len(self.setUpErrs) {
		err := self.setUpErrs[0]
		self.setUpErrs = self.setUpErrs[1:]
		return nil, err
	}
	self.setUpKeys = append(self.setUpKeys, keys)
	self.due = sidecar.ForwardingSetupNotDue
	return &bridge.ForwardingHandOff{KeySetId: keys.GetKeySetId(), ForwardClientJwt: "synthetic-forward-jwt",
		StrictExpMs: time.Now().Add(time.Hour).UnixMilli(), NameZones: self.nameZones}, nil
}

func (self *testingSetupCore) ForwardingWitness(networkId sidecar.Id) (*sidecar.ForwardingWitness, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < self.witnessPanicCount {
		self.witnessPanicCount -= 1
		panic(errors.New("a synthetic panic"))
	}
	return &sidecar.ForwardingWitness{Pin: self.witnessPin, Fork: self.fork, Refused: self.refused, SetupDue: self.due, NameZones: self.nameZones}, nil
}

// The VPN component's side of the channel, recording what reached it.
type testingForwardingChannel struct {
	stateLock   sync.Mutex
	keys        *bridge.ForwardingKeys
	handOffs    []*bridge.ForwardingHandOff
	witnesses   []*bridge.AuthPin
	forks       []bool
	refused     []*bridge.AuthPin
	unreachable bool
	// signaled at each witness, when set
	witnessed chan struct{}
}

// A VPN device that survives reopening the app; the status and key set belong to the component.
type testingAttachedForwardingDevice struct {
	Device
	*testingForwardingChannel
	status *BridgeStatus
	handed chan struct{}
}

func (self *testingAttachedForwardingDevice) GetBridgeStatus() *BridgeStatus {
	return self.status
}

func (self *testingAttachedForwardingDevice) forwardingHandOff(handOff *bridge.ForwardingHandOff) error {
	if err := self.testingForwardingChannel.forwardingHandOff(handOff); err != nil {
		return err
	}
	self.handed <- struct{}{}
	return nil
}

// A reopened app reattaches without enrollment. If the previous app exited after minting and before the
// component received its hand-off, the generated set is resumed even though rotation is not due.
func TestSetForwardingDeviceResumesAnUndeliveredSetAfterReopen(t *testing.T) {
	testingForwardingReattach(t, &BridgeNetworkStatus{KeySet: deviceForwardKeySetGenerated})
}

func TestSetForwardingDeviceRenewsALapsedClientAfterReopen(t *testing.T) {
	testingForwardingReattach(t, &BridgeNetworkStatus{KeySet: deviceForwardKeySetActive, Lapsed: true})
}

// The app was installed anew beside a daemon that stayed: the network's Delegation is live, so no setup is due, and the
// component of the new installation holds nothing of the network.
func TestSetForwardingDeviceSetsUpAComponentThatHoldsNothing(t *testing.T) {
	testingForwardingReattach(t, nil)
}

// A component is handed a set only where it lacks one, by what it says itself.
func TestForwardingDeviceNeedsHandOff(t *testing.T) {
	networkId := sidecar.NewId()
	row := func(id sidecar.Id, keySet string, lapsed bool) *BridgeNetworkStatus {
		return &BridgeNetworkStatus{NetworkId: newId([16]byte(id)), KeySet: keySet, Lapsed: lapsed}
	}
	for _, test := range []struct {
		name  string
		rows  []*BridgeNetworkStatus
		needs bool
	}{
		{"nothing of any network", nil, true},
		{"another network alone", []*BridgeNetworkStatus{row(sidecar.NewId(), deviceForwardKeySetActive, false)}, true},
		{"an undelivered set", []*BridgeNetworkStatus{row(networkId, deviceForwardKeySetGenerated, false)}, true},
		{"a lapsed client", []*BridgeNetworkStatus{row(networkId, deviceForwardKeySetActive, true)}, true},
		{"a delivered set", []*BridgeNetworkStatus{row(networkId, deviceForwardKeySetDelegated, false)}, false},
		{"a set in use", []*BridgeNetworkStatus{row(networkId, deviceForwardKeySetActive, false)}, false},
	} {
		status := &BridgeStatus{Networks: NewBridgeNetworkStatusList()}
		for _, networkStatus := range test.rows {
			status.Networks.Add(networkStatus)
		}
		device := &testingAttachedForwardingDevice{testingForwardingChannel: &testingForwardingChannel{}, status: status}
		if needs := forwardingDeviceNeedsHandOff(device, networkId); needs != test.needs {
			t.Errorf("%s: needs a hand-off %t, not %t", test.name, needs, test.needs)
		}
	}
	// a component that does not answer is not set up again for that
	silent := &testingAttachedForwardingDevice{testingForwardingChannel: &testingForwardingChannel{}}
	if forwardingDeviceNeedsHandOff(silent, networkId) {
		t.Error("a component without an answer is handed a new set")
	}
}

// networkStatus is what the component says of the network, nil for nothing.
func testingForwardingReattach(t *testing.T, networkStatus *BridgeNetworkStatus) {
	t.Helper()
	world := newTestSidecarWorld(t)
	first := world.open(t)
	world.close(t, first)
	reopened := world.open(t)
	t.Cleanup(func() { world.close(t, reopened) })
	core := &testingSetupCore{networkId: sidecar.NewId(), witnessPin: &bridge.AuthPin{Version: 4}}
	reopened.forwardingState().core = core
	status := &BridgeStatus{Networks: NewBridgeNetworkStatusList()}
	if networkStatus != nil {
		networkStatus.NetworkId = newId([16]byte(core.networkId))
		status.Networks.Add(networkStatus)
	}
	channel := &testingAttachedForwardingDevice{
		testingForwardingChannel: &testingForwardingChannel{
			keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}, witnessed: make(chan struct{}, 1),
		},
		status: status,
		handed: make(chan struct{}, 1),
	}
	reopened.SetForwardingDevice(channel)
	select {
	case <-channel.handed:
	case <-time.After(testSidecarTimeout):
		t.Fatal("reopening the app left the VPN component without its hand-off")
	}
	if len(core.setUpKeys) != 1 || !proto.Equal(core.setUpKeys[0], channel.keys) || core.confirmed != 0 {
		t.Fatal("reattachment changed the component's keys or confirmed a withdrawal")
	}
}

// Without its device the Sidecar sends nothing, keeps no hand-off, and gives the same device everything again.
func TestSetForwardingDeviceNilLetsGo(t *testing.T) {
	forwarding := &sidecarForwarding{}
	channel := &testingForwardingChannel{unreachable: true}
	forwarding.device = channel
	forwarding.sentOnce, forwarding.sentNameZones = true, &sidecar.BridgeNameZones{}
	handOff := &bridge.ForwardingHandOff{StrictExpMs: time.Now().Add(time.Hour).UnixMilli()}
	if err := forwarding.deliver(channel, handOff); err == nil || forwarding.pendingHandOff == nil {
		t.Fatalf("an unreachable component: %v", err)
	}
	owner := &Sidecar{forwarding: forwarding}
	owner.SetForwardingDevice(nil)
	if forwarding.device != nil || forwarding.pendingHandOff != nil || forwarding.sentOnce || forwarding.sentNameZones != nil {
		t.Fatalf("something of the component stays: %+v", forwarding)
	}
	// a delivery under way as it went keeps nothing
	if forwarding.deliver(channel, handOff); forwarding.pendingHandOff != nil {
		t.Fatal("a hand-off waits for no component")
	}
}

func (self *testingForwardingChannel) forwardingKeys(networkId connect.Id) (*bridge.ForwardingKeys, error) {
	return self.keys, nil
}

func (self *testingForwardingChannel) forwardingHandOff(handOff *bridge.ForwardingHandOff) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.unreachable {
		return errDeviceForwardingUnreachable
	}
	self.handOffs = append(self.handOffs, handOff)
	return nil
}

func (self *testingForwardingChannel) forwardingWitness(networkId connect.Id, pin *bridge.AuthPin, fork bool, refused *bridge.AuthPin) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.witnesses = append(self.witnesses, pin)
	self.forks = append(self.forks, fork)
	self.refused = append(self.refused, refused)
	if self.witnessed != nil {
		select {
		case self.witnessed <- struct{}{}:
		default:
		}
	}
	return nil
}

func (self *testingForwardingChannel) handOffCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.handOffs)
}

// A local Sidecar whose forwarding setup runs on core, with the device channel known.
func testingSetupSidecar(t *testing.T, core *testingSetupCore, channel *testingForwardingChannel) *Sidecar {
	t.Helper()
	world := newTestSidecarWorld(t)
	local := world.open(t)
	t.Cleanup(func() { world.close(t, local) })
	forwarding := local.forwardingState()
	forwarding.core = core
	forwarding.stateLock.Lock()
	forwarding.device = channel
	forwarding.stateLock.Unlock()
	return local
}

// A VPN component that takes name zones once it holds a hand-off, as the forwarding host does.
type testingZonesDevice struct {
	*testingForwardingChannel
	zones chan []string
}

func (self *testingZonesDevice) forwardingNameZones(names *DeviceRemoteForwardingNameZones) error {
	if self.handOffCount() == 0 {
		return errDeviceBridgeLegacy
	}
	self.zones <- names.Zones
	return nil
}

// The component hears of the zones its names answer under as soon as they move, and of the ones it holds never again:
// none are handed before the label is known, a hand-off carries its own, and a label that landed while the setup ran
// follows the hand-off at once.
func TestNameZonesFollowTheHandOff(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), witnessPin: &bridge.AuthPin{Version: 4}}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}, witnessed: make(chan struct{}, 1)}
	device := &testingZonesDevice{testingForwardingChannel: channel, zones: make(chan []string, 8)}
	local := testingSetupSidecar(t, core, channel)
	forwarding := local.forwardingState()
	forwarding.stateLock.Lock()
	forwarding.device = device
	forwarding.stateLock.Unlock()
	handed := func(want ...string) {
		t.Helper()
		select {
		case zones := <-device.zones:
			if !slices.Equal(zones, want) {
				t.Fatalf("the component was handed %v, want %v", zones, want)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatalf("the component was not handed %v", want)
		}
	}
	none := func(when string) {
		t.Helper()
		select {
		case zones := <-device.zones:
			t.Fatalf("%s the component was handed %v", when, zones)
		default:
		}
	}
	labelZone, aliasZone := "a7q2m9x4k1.zone.example", "team-alpha.zone.example"

	core.due = sidecar.ForwardingSetupNoneLive
	if err := local.runForwardingSetup(false); err != nil {
		t.Fatal(err)
	}
	local.sendForwardingWitness(t.Context())
	none("before the label is known")
	core.setNameZones(labelZone)
	local.sendForwardingWitness(t.Context())
	handed(labelZone)
	local.sendForwardingWitness(t.Context())
	none("at a second witness")

	core.due = sidecar.ForwardingSetupNinetyDays
	core.setNameZones(labelZone, aliasZone)
	if err := local.runForwardingSetup(false); err != nil {
		t.Fatal(err)
	}
	local.sendForwardingWitness(t.Context())
	none("after a hand-off that carried them")

	// the loop's callback is in place before its first witness, which a pin that moved sends
	select {
	case <-channel.witnessed:
	default:
	}
	core.witnessPin = &bridge.AuthPin{Version: 5}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		local.runForwardingWitness(ctx)
	}()
	select {
	case <-channel.witnessed:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the loop sent no witness")
	}
	core.setNameZones(labelZone)
	handed(labelZone)
	cancel()
	<-ended
	if len(core.nameZonesCallbacks.Get()) != 0 {
		t.Error("the ended loop left its callback")
	}
}

// After an enrollment the setup runs: the component's keys go to the core's setup, and its hand-off to the component.
func TestSetupRunsAfterEnrollment(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNewClientGeneration}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	local := testingSetupSidecar(t, core, channel)
	if err := local.runForwardingSetup(false); err != nil {
		t.Fatal(err)
	}
	if len(core.setUpKeys) != 1 || !proto.Equal(core.setUpKeys[0], channel.keys) {
		t.Error("the core's setup did not take the component's keys")
	}
	if channel.handOffCount() != 1 || !bytes.Equal(channel.handOffs[0].GetKeySetId(), channel.keys.GetKeySetId()) {
		t.Error("the hand-off did not reach the component")
	}
	// nothing due: no second setup
	if err := local.runForwardingSetup(false); err != nil || len(core.setUpKeys) != 1 {
		t.Errorf("a setup ran with nothing due: %v", err)
	}
}

// A setup that fails goes again by itself after a short wait, not at the next witness, until the component has its keys.
func TestSetupGoesAgainAfterAFailure(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNoneLive, witnessPin: &bridge.AuthPin{Version: 3},
		setUpErrs: []error{sidecar.ErrForwardingSetupIncomplete, sidecar.ErrForwardingSetupUnavailable}}
	device := &testingAttachedForwardingDevice{
		testingForwardingChannel: &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}},
		handed:                   make(chan struct{}, 1),
	}
	local := testingCommunitySidecar(t, core, device)
	settings := local.forwardingState().settings
	settings.WitnessInterval, settings.RetryInterval = time.Hour, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.runForwardingWitness(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-device.handed:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the component never got its keys after two failed setups")
	}
	core.stateLock.Lock()
	defer core.stateLock.Unlock()
	if len(core.setUpErrs) != 0 || len(core.setUpKeys) != 1 {
		t.Errorf("%d failures were left and %d setups ran", len(core.setUpErrs), len(core.setUpKeys))
	}
}

// A setup that went well does not have the loop run at once: the component's status may still be the one from before its
// keys, which would start a second setup, and that one a third. What it lacks, the pages of a Community network, goes
// after the wait of what is undone.
func TestSetupThatWentWellWakesNothingAtOnce(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNewClientGeneration}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	local := testingSetupSidecar(t, core, channel)
	forwarding := local.forwardingState()
	local.startForwardingSetup()
	select {
	case <-forwarding.ended:
	case <-forwarding.wake:
		t.Fatal("the end of a setup that went well had the loop run at once")
	case <-time.After(testSidecarTimeout):
		t.Fatal("the setup did not end")
	}
	if channel.handOffCount() != 1 {
		t.Fatalf("%d hand-offs reached the component", channel.handOffCount())
	}
	if !forwarding.undone() {
		t.Error("nothing is left to the loop's next run, though the component has just taken its keys")
	}
}

// A VPN device that hosts no component for the app's network, which answers for no keys.
type testingComponentlessDevice struct {
	*testingForwardingChannel
}

func (self *testingComponentlessDevice) forwardingKeys(networkId connect.Id) (*bridge.ForwardingKeys, error) {
	return nil, errDeviceBridgeOff
}

// A device that hosts no component is asked for its keys at each witness alone: a repeat after the short wait of a
// failure would ask it the same for as long as the app runs.
func TestSetupOfADeviceWithNoComponentWaitsForTheNextWitness(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNoneLive}
	local := testingSetupSidecar(t, core, &testingForwardingChannel{})
	forwarding := local.forwardingState()
	forwarding.stateLock.Lock()
	forwarding.device = &testingComponentlessDevice{testingForwardingChannel: &testingForwardingChannel{}}
	forwarding.stateLock.Unlock()
	local.startForwardingSetup()
	select {
	case <-forwarding.ended:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the setup did not end")
	}
	if len(core.setUpKeys) != 0 || forwarding.undone() {
		t.Errorf("%d setups ran, and one goes again soon: %t", len(core.setUpKeys), forwarding.undone())
	}
}

// A setup that panics is one that failed: the app goes on, and the setup goes again until the component has its keys.
func TestSetupGoesAgainAfterAPanic(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNoneLive, witnessPin: &bridge.AuthPin{Version: 3},
		setUpPanicCount: 2}
	device := &testingAttachedForwardingDevice{
		testingForwardingChannel: &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}},
		handed:                   make(chan struct{}, 1),
	}
	local := testingCommunitySidecar(t, core, device)
	settings := local.forwardingState().settings
	settings.WitnessInterval, settings.RetryInterval = time.Hour, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.runForwardingWitness(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-device.handed:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the component never got its keys after two setups that panicked")
	}
	core.stateLock.Lock()
	defer core.stateLock.Unlock()
	if core.setUpPanicCount != 0 || len(core.setUpKeys) != 1 {
		t.Errorf("%d panics were left and %d setups ran", core.setUpPanicCount, len(core.setUpKeys))
	}
}

// A witness that panics is one that did not go: the app goes on, and the component has it after a short wait, not at the
// next interval.
func TestWitnessGoesAgainAfterAPanic(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNotDue, witnessPin: &bridge.AuthPin{Version: 3},
		witnessPanicCount: 2}
	channel := &testingForwardingChannel{witnessed: make(chan struct{}, 1)}
	local := testingCommunitySidecar(t, core, channel)
	settings := local.forwardingState().settings
	settings.WitnessInterval, settings.RetryInterval = time.Hour, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.runForwardingWitness(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-channel.witnessed:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the component never got the witness after two that panicked")
	}
}

// After another signer's revocation the setup waits for the person: bridge_alarm forwarding_revoked is raised and no
// setup runs, until ConfirmForwardingSetup records the confirmation and runs it.
func TestForeignRevocationWaitsForConfirm(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupForeignRevocation}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	local := testingSetupSidecar(t, core, channel)
	// Only the test feeds these events. The app's own core, which is not enrolled, says so in an event of generation 0
	// whenever its opening comes to it, and an alarm behind that one is of generation 0 too.
	local.events = newSidecarEventDispatch(local.ctx, defaultSidecarEventSettings())
	received := make(chan *SidecarEvent, 16)
	local.AddEventListener(&testSidecarListener{events: received})
	// an enrolled app has heard of its generation already, which the sdk's own alarm must not fall behind
	local.events.offerCore(sidecar.SidecarEvent{Kind: "enrolled", Generation: 7})
	if err := local.runForwardingSetup(false); !errors.Is(err, sidecar.ErrForwardingSetupNeedsConfirm) {
		t.Errorf("a foreign revocation's setup answered %v", err)
	}
	if len(core.setUpKeys) != 0 || channel.handOffCount() != 0 {
		t.Fatal("a setup ran before the person confirmed")
	}
	for alarmed := false; !alarmed; {
		select {
		case event := <-received:
			if event.Kind != "bridge_alarm" {
				continue
			}
			if event.BridgeAlarm != SidecarBridgeAlarmForwardingRevoked || event.Generation != 7 {
				t.Errorf("the alarm is %q of generation %d, not %q of 7", event.BridgeAlarm, event.Generation, SidecarBridgeAlarmForwardingRevoked)
			}
			alarmed = true
		case <-time.After(testSidecarTimeout):
			t.Fatal("no forwarding_revoked alarm")
		}
	}
	confirm := newTestEvsCallback[*SidecarResult]()
	local.ConfirmForwardingSetup(newId([16]byte(core.networkId)), confirm)
	if result, err := confirm.await(t); err != nil || !result.Ok {
		t.Fatalf("the confirmation answered %+v, %v", result, err)
	}
	if core.confirmed != 1 || len(core.setUpKeys) != 1 || channel.handOffCount() != 1 {
		t.Errorf("after the confirmation: %d confirmations, %d setups, %d hand-offs", core.confirmed, len(core.setUpKeys), channel.handOffCount())
	}
	other := newTestEvsCallback[*SidecarResult]()
	local.ConfirmForwardingSetup(NewId(), other)
	if result, _ := other.await(t); result.Ok {
		t.Error("a confirmation for another network was taken")
	}
}

// The alarm of a revocation that waits goes at once and then at doubling waits up to a day, though every witness finds
// the revocation again; one that ended and came back alarms at once.
func TestForwardingRevokedAlarmRepeatsAtDoublingWaits(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupForeignRevocation, witnessPin: &bridge.AuthPin{Version: 3}}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	local := testingSetupSidecar(t, core, channel)
	forwarding := local.forwardingState()
	start := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	now := start
	forwarding.now = func() time.Time { return now }
	raisedAt := []time.Duration{}
	for now.Before(start.Add(72 * time.Hour)) {
		if forwarding.revokedAlarmDue(core.networkId) {
			raisedAt = append(raisedAt, now.Sub(start))
		}
		now = now.Add(forwarding.settings.WitnessInterval)
	}
	want := []time.Duration{0}
	for at, wait := time.Duration(0), 10*time.Minute; ; wait = min(2*wait, 24*time.Hour) {
		if at += wait; 72*time.Hour <= at {
			break
		}
		want = append(want, at)
	}
	if !slices.Equal(raisedAt, want) {
		t.Errorf("raised at %v, want %v", raisedAt, want)
	}

	core.stateLock.Lock()
	core.due = sidecar.ForwardingSetupNotDue
	core.stateLock.Unlock()
	local.sendForwardingWitness(t.Context())
	if !forwarding.revokedAlarmDue(core.networkId) {
		t.Error("a later revocation waited out the earlier one's alarm")
	}
}

// Every run finds the revocation that waits again, and raises the alarm only when it is due.
func TestForwardingRevokedAlarmIsNotRaisedAtEveryRun(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupForeignRevocation}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	local := testingSetupSidecar(t, core, channel)
	forwarding := local.forwardingState()
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	forwarding.now = func() time.Time { return now }
	received := make(chan *SidecarEvent, 16)
	local.AddEventListener(&testSidecarListener{events: received})
	alarmsOf := func(runs int) int {
		t.Helper()
		for range runs {
			if err := local.runForwardingSetup(false); !errors.Is(err, sidecar.ErrForwardingSetupNeedsConfirm) {
				t.Fatalf("a foreign revocation's setup answered %v", err)
			}
		}
		// events are delivered in order, so the marker comes after every alarm of these runs
		local.events.offerOwn(sidecar.SidecarEvent{Kind: "marker"})
		timeout := time.After(testSidecarTimeout)
		count := 0
		for {
			select {
			case event := <-received:
				switch {
				case event.Kind == "marker":
					return count
				case event.BridgeAlarm == SidecarBridgeAlarmForwardingRevoked:
					count++
				}
			case <-timeout:
				t.Fatal("the marker did not arrive")
			}
		}
	}
	if count := alarmsOf(3); count != 1 {
		t.Errorf("3 runs at one time raised %d alarms", count)
	}
	now = now.Add(forwarding.settings.RevokedAlarmInterval)
	if count := alarmsOf(3); count != 1 {
		t.Errorf("3 runs after the first wait raised %d alarms", count)
	}
}

// The alarm's waits are of one network's one revocation: an app that follows another network tells of the one there at
// once, and so it does of a revocation that comes after the person's answer, though no witness came between the two.
func TestForwardingRevokedAlarmWaitsForNoOtherRevocation(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupForeignRevocation}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}}
	local := testingSetupSidecar(t, core, channel)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	local.forwardingState().now = func() time.Time { return now }
	received := make(chan *SidecarEvent, 16)
	local.AddEventListener(&testSidecarListener{events: received})
	alarms := func(what string) {
		t.Helper()
		if err := local.runForwardingSetup(false); !errors.Is(err, sidecar.ErrForwardingSetupNeedsConfirm) {
			t.Fatalf("%s: the setup answered %v", what, err)
		}
		timeout := time.After(testSidecarTimeout)
		for {
			select {
			case event := <-received:
				if event.BridgeAlarm == SidecarBridgeAlarmForwardingRevoked {
					return
				}
			case <-timeout:
				t.Fatalf("%s raised no alarm", what)
			}
		}
	}
	alarms("the first revocation")
	core.networkId = sidecar.NewId()
	alarms("a revocation in the network the app moved to")

	confirm := newTestEvsCallback[*SidecarResult]()
	local.ConfirmForwardingSetup(newId([16]byte(core.networkId)), confirm)
	if result, err := confirm.await(t); err != nil || !result.Ok {
		t.Fatalf("the confirmation answered %+v, %v", result, err)
	}
	core.stateLock.Lock()
	core.due = sidecar.ForwardingSetupForeignRevocation
	core.stateLock.Unlock()
	alarms("a revocation after the person's answer")
}

// A hand-off the component cannot take while its process is down is kept, in memory alone, and handed at the next
// witness.
func TestHandOffQueuedWhileDisconnected(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.NewId(), due: sidecar.ForwardingSetupNewClientGeneration, witnessPin: &bridge.AuthPin{Version: 3}}
	channel := &testingForwardingChannel{keys: &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}, unreachable: true}
	local := testingSetupSidecar(t, core, channel)
	if err := local.runForwardingSetup(false); !errors.Is(err, errDeviceForwardingUnreachable) {
		t.Errorf("an unreachable component answered %v", err)
	}
	if local.forwardingState().pendingHandOff == nil {
		t.Fatal("the undelivered hand-off was not kept")
	}
	channel.stateLock.Lock()
	channel.unreachable = false
	channel.stateLock.Unlock()
	if !local.sendForwardingWitness(context.Background()) {
		t.Error("the witness did not go")
	}
	if channel.handOffCount() != 1 || local.forwardingState().pendingHandOff != nil {
		t.Error("the kept hand-off was not handed at the next witness")
	}
	if len(core.setUpKeys) != 1 {
		t.Errorf("%d setups for one hand-off", len(core.setUpKeys))
	}
	// the witness goes only when the pin or the fork moved
	if local.sendForwardingWitness(context.Background()) {
		t.Error("a witness went with nothing moved")
	}
	core.stateLock.Lock()
	core.fork = true
	core.stateLock.Unlock()
	if !local.sendForwardingWitness(context.Background()) || !channel.forks[len(channel.forks)-1] {
		t.Error("a fork did not go to the component")
	}
	// so does the base the fork refused, once
	core.stateLock.Lock()
	core.refused = &bridge.AuthPin{Version: 7, Chain: bytes.Repeat([]byte{7}, 32)}
	core.stateLock.Unlock()
	if !local.sendForwardingWitness(context.Background()) || channel.refused[len(channel.refused)-1].GetVersion() != 7 {
		t.Error("the refused base did not go to the component")
	}
	if local.sendForwardingWitness(context.Background()) {
		t.Error("the refused base went again")
	}
}

// What the channel carries out of the component holds no private key: the RPC's keys answer is public halves alone.
func TestForwardingChannelCarriesNoPrivateKey(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	rpc := &DeviceLocalRpc{deviceLocal: device}
	var reply *DeviceRemoteForwardingKeys
	if err := rpc.ForwardingKeys(&DeviceRemoteForwardingKeysArgs{NetworkId: networkId}, &reply); err != nil {
		t.Fatal(err)
	}
	for _, name := range forward.store.names() {
		value := forward.store.value(t, name)
		if 16 < len(value) && bytes.Contains(reply.Keys, value) {
			t.Errorf("the keys answer carries %s", name)
		}
	}
	keys := &bridge.ForwardingKeys{}
	if err := proto.Unmarshal(reply.Keys, keys); err != nil || len(keys.GetForwardPublicKey()) != bridge.SigningPublicKeySize {
		t.Errorf("the keys answer decodes as %v, %v", keys, err)
	}
}

// An unsigned or forged hand-off over the RPC is refused by the component and lowers nothing, and a witness for a
// network with no forwarder changes nothing (DP1).
func TestUnsignedResponseOverRpcIgnored(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	rpc := &DeviceLocalRpc{deviceLocal: device}
	var reply *DeviceRemoteForwardingKeys
	if err := rpc.ForwardingKeys(&DeviceRemoteForwardingKeysArgs{NetworkId: networkId}, &reply); err != nil {
		t.Fatal(err)
	}
	keys := &bridge.ForwardingKeys{}
	proto.Unmarshal(reply.Keys, keys)
	unsigned := forward.identity.handOff(t, keys, forward.pending(), nil)
	unsigned.SignedDelegation = nil
	unsignedBytes, _ := proto.Marshal(unsigned)
	if err := rpc.ForwardingHandOff(&DeviceRemoteForwardingHandOff{HandOff: unsignedBytes}, nil); err == nil {
		t.Error("an unsigned hand-off was taken")
	}
	if err := rpc.ForwardingHandOff(&DeviceRemoteForwardingHandOff{HandOff: []byte{0xff, 0xff}}, nil); err == nil {
		t.Error("bytes that do not decode were taken")
	}
	pinBytes, _ := proto.Marshal(&bridge.AuthPin{Version: 9})
	if err := rpc.ForwardingWitness(&DeviceRemoteForwardingWitness{NetworkId: networkId, Pin: pinBytes}, nil); err == nil {
		t.Error("a witness for a network with no forwarder was taken")
	}
	if state := device.bridgeOwner.roleDecision(networkId).State; state != 1 {
		t.Errorf("the posture moved to %v", state)
	}
	status := device.GetBridgeStatus()
	if status.State != "legacy" || status.AclEnforcingMint() {
		t.Errorf("status %+v", status)
	}
}

// The status mirror carries each forwarding role's fields, and the device client is minted acl_enforcing only once its
// role left legacy.
func TestBridgeStatusCarriesTheForwardingFields(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	changed := make(chan *BridgeStatus, 16)
	sub := device.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	status := device.GetBridgeStatus()
	if status.Networks.Len() != 1 {
		t.Fatalf("%d forwarding roles in the status", status.Networks.Len())
	}
	network := status.Networks.Get(0)
	if network.NetworkId.id != [16]byte(networkId) || !network.Hosting || network.Posture != "pending" || network.KeySet != deviceForwardKeySetDelegated || network.ForwardClientExpiresMillis == 0 {
		t.Errorf("the role's fields %+v", network)
	}
	if !status.AclEnforcingMint() {
		t.Error("a role past legacy does not mint acl_enforcing")
	}
	select {
	case moved := <-changed:
		if moved.State == "" {
			t.Error("a status with no state")
		}
	case <-time.After(testSidecarTimeout):
		t.Error("no status change was heard")
	}
	rpc := &DeviceLocalRpc{deviceLocal: device}
	var mirrored *DeviceRemoteBridgeStatus
	if err := rpc.GetBridgeStatus(0, &mirrored); err != nil || len(mirrored.Networks) != 1 || mirrored.toBridgeStatus().Networks.Len() != 1 {
		t.Errorf("the RPC's status %+v, %v", mirrored, err)
	}
	encoded, _ := json.Marshal(mirrored)
	if bytes.Contains(encoded, []byte("synthetic")) {
		t.Error("the status carries a token")
	}
	if DeviceRpcVersion != 3 {
		t.Errorf("DeviceRpcVersion is %d: forwarding's calls are additive", DeviceRpcVersion)
	}
}

// A fork the core found reaches the component at the head_alarm the core raises for it, not at the next interval, so
// the component holds pending on it promptly.
func TestForkWitnessedAtTheHeadAlarm(t *testing.T) {
	core := &testingSetupCore{networkId: sidecar.Id(connect.NewId()), witnessPin: &bridge.AuthPin{Version: 5}}
	channel := &testingForwardingChannel{witnessed: make(chan struct{}, 1)}
	local := testingSetupSidecar(t, core, channel)
	forwarding := local.forwardingState()
	forwarding.settings.WitnessInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go local.runForwardingWitness(ctx)
	waitWitness := func(when string) {
		t.Helper()
		select {
		case <-channel.witnessed:
		case <-time.After(testSidecarTimeout):
			t.Fatalf("no witness reached the component %s", when)
		}
	}
	waitWitness("at the loop's start")
	core.stateLock.Lock()
	core.fork = true
	core.stateLock.Unlock()
	local.events.offerFresh(sidecar.SidecarEvent{Kind: sidecar.SidecarEventHeadAlarm, HeadAlarm: sidecar.SidecarHeadAlarmFork})
	waitWitness("at the head_alarm")
	channel.stateLock.Lock()
	defer channel.stateLock.Unlock()
	if len(channel.forks) != 2 || channel.forks[0] || !channel.forks[1] || channel.witnesses[1].GetVersion() != 5 {
		t.Errorf("the component was told forks %v", channel.forks)
	}
}

// A setup worker must ask the component itself: it holds nothing of the network
// and needs its keys, though the UI last saw an active one. An earlier
// connection cannot seed the current display.
func TestDeviceRemoteBridgeStatusSeparatesDisplayFromSetup(t *testing.T) {
	_, remote, gate := newGatedDeviceRemote(t)
	reports := func() *DeviceRemoteRpc {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.reports
	}()
	if reports == nil {
		t.Fatal("the synced device has no dispatcher")
	}
	networkId := connect.NewId()
	remote.bridgeStatusChanged(reports, &DeviceRemoteBridgeStatus{
		State: "pending",
		Networks: []*DeviceRemoteBridgeNetworkStatus{
			{NetworkId: networkId, KeySet: deviceForwardKeySetActive},
		},
	})
	remote.bridgeStatusChanged(&DeviceRemoteRpc{}, &DeviceRemoteBridgeStatus{State: "obsolete"})
	cached := func() *BridgeStatus {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.bridgeStatusWithLock()
	}()
	if cached.State != "pending" || cached.Networks.Len() != 1 || cached.Networks.Get(0).KeySet != deviceForwardKeySetActive {
		t.Fatal("the current connection lost its own report")
	}
	written := gate.requestWritten(deviceRemoteBridgeStatusMethod)
	// the component itself holds nothing of the network, whatever the display still shows
	if !forwardingDeviceNeedsHandOff(remote, sidecar.Id(networkId)) {
		t.Fatal("a stale display kept a component without a set from its hand-off")
	}
	select {
	case <-written:
	default:
		t.Fatal("setup made its decision without asking the component")
	}
}
