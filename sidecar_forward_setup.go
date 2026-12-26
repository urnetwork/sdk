//go:build !ios_extension && !js

// Forwarding's setup from the sidecar role (§18.6's Setup, DESIGN-DETAILS 4.2.6's S steps; D-SDK-32, I-7, owner
// decision 197; SDK-M8-07): the sidecar role's one act for its VPN component. After EnrollWithDevice, and whenever the
// role finds a setup due while it knows that device, it asks the component for its keys' public halves, has its core
// run Sidecar.SetUpForwarding for them (the forwarding Delegation, its key at gkm, its wrap, F's mint), and hands the
// component the answer; on the remote backend the paired daemon runs the setup (bridge.forwarding.setup) and the app
// relays the hand-off. No key of the sidecar's crosses and none of the component's: the keys are public halves and the
// hand-off holds F's token, which goes to the component alone and reaches no log (I-7).
//
//	when      the core's ForwardingSetupDue: a new client generation, the 90-day rotation, no live Delegation; after
//	          another signer revoked the Delegation (foreign_revocation) only once the person confirms in the app, which
//	          the role offers by raising bridge_alarm forwarding_revoked, and ConfirmForwardingSetup runs it
//	witness   every WitnessInterval while the role knows the device, and at once at each head_alarm the core raises,
//	          a fork it found among them, its witnessed pin and fork go to the component as a hint (ForwardingWitness)
//	          when either moved; a due setup found then runs too
//	device    the app's Device given to EnrollWithDevice, which carries the VPN component (DeviceLocal in process on
//	          Android, DeviceRemote over the device RPC to the Apple extensions): a role that has none since its start,
//	          as after a restart before the app enrolls again, runs nothing, since no other bound call names the device
//	          (DESIGN-DETAILS 4.7: setup has no other app-facing API; question sdk-m8-04-setup-device-at-start)
//	names     the zones of the network's private names, which the component may not read at api, once the core knows
//	          them, at each change, and after each hand-off (Sidecar.FollowBridgeNameZones; §12.9;
//	          device_sidecar_channel_names.go): on the local backend, where the core and the device both answer it
//	community on a Community network, at each witness and before it, the core's pages from its store to the component
//	          (Sidecar.HandForwardingCommunity; device_sidecar_channel_community.go; STORAGE-814 T62, D-SDK-35), where
//	          the core and the device both answer it: what the component lacks of the log, its bases' rows and heads,
//	          gkm's statements and the supported paired snapshot, so a narrowing reaches the component at the role's next
//	          run. Pro and Team hand nothing; a run the component did not take whole leaves the rest to the next, the
//	          component keeping its last state; a fork found hands nothing
//
// The core's setup refuses where its host installed no setup sources (ErrForwardingSetupUnavailable), which an app
// host's core does not yet compose (its config follower, gkm and statement poster, as for evs): the run reports it and
// nothing is handed off. Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The bridge_alarm reason that offers ConfirmForwardingSetup: another signer revoked this sidecar's forwarding
// Delegation, and setting it up again waits for the person (DESIGN-DETAILS 4.2.6's when row). A format value.
const SidecarBridgeAlarmForwardingRevoked = "forwarding_revoked"

// What forwarding's setup asks of the sidecar role's core: *sidecar.Sidecar, or a test's.
type sidecarForwardingSetupCore interface {
	ForwardingSetupDue(networkId sidecar.Id) (sidecar.ForwardingSetupReason, error)
	ConfirmForwardingSetup(networkId sidecar.Id) error
	SetUpForwarding(ctx context.Context, networkId sidecar.Id, keys *bridge.ForwardingKeys) (*bridge.ForwardingHandOff, error)
	ForwardingWitness(networkId sidecar.Id) (*sidecar.ForwardingWitness, error)
}

var _ sidecarForwardingSetupCore = (*sidecar.Sidecar)(nil)

// What forwarding's Community hand-off asks of the core, where it answers it: *sidecar.Sidecar, or a test's.
type sidecarForwardingCommunityCore interface {
	HandForwardingCommunity(ctx context.Context, networkId sidecar.Id, settings *sidecar.ForwardingCommunityHandSettings, hand sidecar.ForwardingCommunityHand) (*sidecar.ForwardingCommunityHandResult, error)
}

var _ sidecarForwardingCommunityCore = (*sidecar.Sidecar)(nil)

// What the private names' hand-over asks of the core, where it answers it: *sidecar.Sidecar, or a test's.
type sidecarForwardingNameZonesCore interface {
	FollowBridgeNameZones(ctx context.Context, settings *sidecar.BridgeNameZonesSettings, set func(names *sidecar.BridgeNameZones)) func()
}

var _ sidecarForwardingNameZonesCore = (*sidecar.Sidecar)(nil)

// What the setup run is held to.
type sidecarForwardingSetupSettings struct {
	// The bound of one setup, its Delegation's landing and F's mint included: 3 min.
	SetupTimeout time.Duration
	// How often the witness hint is read and sent while the role knows the device: 5 min.
	WitnessInterval time.Duration
	// The Community hand-off's run (sidecar.ForwardingCommunityHandSettings); nil takes its defaults.
	Community *sidecar.ForwardingCommunityHandSettings
}

// The defaults, a fresh value each call.
func defaultSidecarForwardingSetupSettings() *sidecarForwardingSetupSettings {
	return &sidecarForwardingSetupSettings{
		SetupTimeout:    3 * time.Minute,
		WitnessInterval: 5 * time.Minute,
	}
}

// A Sidecar's forwarding setup state: the device, the run in flight and the last witness sent.
type sidecarForwarding struct {
	settings *sidecarForwardingSetupSettings
	// a test's core in place of the local backend's, nil otherwise
	core sidecarForwardingSetupCore

	// one setup at a time
	runLock sync.Mutex

	stateLock sync.Mutex
	device    deviceForwardingChannel
	cancel    context.CancelFunc
	stopped   bool
	// the pin and fork last sent, so a witness goes only when either moved
	sentPinVersion uint64
	sentFork       bool
	// the refused base's position, 0 for none
	sentRefused uint64
	sentOnce    bool
	// a hand-off the component did not take, held in memory alone and handed again at each witness until it is: the
	// device RPC was down or the component's process restarting (§18.6's after row)
	pendingHandOff *bridge.ForwardingHandOff
	// wakes the witness loop at once: a head_alarm the core raised
	wake chan struct{}
	// the private names' zones as the core last told them, nil before, and the ones of them the component took since its
	// last hand-off, nil for none
	nameZones     *sidecar.BridgeNameZones
	sentNameZones *sidecar.BridgeNameZones

	// one hand-over of the private names' zones at a time, so none overtakes a newer one; taken before stateLock
	nameZonesLock sync.Mutex
}

// The witness loop's wake on the Sidecar's events: a head_alarm, which may be a fork the core found, sends the witness
// at once rather than at the next interval, so the component holds pending on it promptly. Never blocks.
type sidecarForwardingWitnessWake struct {
	wake chan struct{}
}

func (self *sidecarForwardingWitnessWake) SidecarEventReceived(event *SidecarEvent) {
	if event == nil || event.Kind != string(sidecar.SidecarEventHeadAlarm) {
		return
	}
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Hands handOff to device and keeps it for the next witness while the component is unreachable or its directory
// is busy. A permanent refusal drops it.
func (self *sidecarForwarding) deliver(device deviceForwardingChannel, handOff *bridge.ForwardingHandOff) error {
	err := device.forwardingHandOff(handOff)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.stopped || self.device != device {
		return err
	}
	switch {
	case err == nil:
		self.pendingHandOff = nil
		// a component set up again may have lost what it kept
		self.sentNameZones = nil
	case errors.Is(err, errDeviceForwardingUnreachable), errors.Is(err, errDeviceForwardingDirectoryBusy):
		self.pendingHandOff = handOff
	default:
		self.pendingHandOff = nil
	}
	return err
}

// Hands a kept hand-off again, answering whether the component took it.
func (self *sidecarForwarding) deliverPending(device deviceForwardingChannel) bool {
	self.stateLock.Lock()
	handOff := self.pendingHandOff
	if handOff != nil && handOff.GetStrictExpMs() <= time.Now().UnixMilli() {
		self.pendingHandOff = nil
		handOff = nil
	}
	self.stateLock.Unlock()
	if handOff == nil {
		return false
	}
	return self.deliver(device, handOff) == nil
}

// The Sidecar's forwarding state, made at the first use.
func (self *Sidecar) forwardingState() *sidecarForwarding {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.forwarding == nil {
		self.forwarding = &sidecarForwarding{settings: defaultSidecarForwardingSetupSettings(), wake: make(chan struct{}, 1)}
	}
	return self.forwarding
}

// Attaches the app's VPN component at startup or after enrollment. A new attachment receives the current witness
// even when its pin has not changed. The verified network state decides whether setup or rotation is due.
func (self *Sidecar) SetForwardingDevice(device Device) {
	channel, ok := device.(deviceForwardingChannel)
	if !ok || channel == nil {
		return
	}
	forwarding := self.forwardingState()
	self.stateLock.Lock()
	closed := self.closed
	self.stateLock.Unlock()
	if closed {
		return
	}
	// the same VPN component hosts the app's listeners: its maps, forwards and listed set (sidecar_listeners.go)
	self.Listeners().bindDevice(device)
	forwarding.stateLock.Lock()
	defer forwarding.stateLock.Unlock()
	if forwarding.stopped || self.ctx.Err() != nil {
		return
	}
	if channel != forwarding.device {
		forwarding.pendingHandOff = nil
		forwarding.sentOnce = false
		forwarding.sentNameZones = nil
		forwarding.device = channel
	}
	if forwarding.cancel == nil {
		ctx, cancel := context.WithCancel(self.ctx)
		forwarding.cancel = cancel
		go self.runForwardingWitness(ctx)
		return
	}
	select {
	case forwarding.wake <- struct{}{}:
	default:
	}
}

// The network the setup is for, and the core: the local backend's, or the test's; on the remote backend the paired
// network and no core, since the daemon runs the setup.
func (self *Sidecar) forwardingNetwork() (sidecar.Id, sidecarForwardingSetupCore, error) {
	local, remote := self.backends()
	core := self.forwardingState().core
	if core == nil && local != nil {
		core = local
	}
	if core == nil {
		backend, ok := remote.(*sidecarRemoteBackend)
		if !ok {
			return sidecar.Id{}, nil, sidecar.ErrSidecarClosed
		}
		networkId, err := sidecar.ParseId(backend.network())
		if err != nil {
			return sidecar.Id{}, nil, errors.New("the daemon has paired no network yet")
		}
		return networkId, nil, nil
	}
	named, ok := core.(interface{ NetworkId() *sidecar.Id })
	if !ok || named.NetworkId() == nil {
		return sidecar.Id{}, nil, errors.New("the sidecar has enrolled in no network yet")
	}
	return *named.NetworkId(), core, nil
}

// One setup run (the file's when row): the component's keys, the core's or the daemon's setup, and the hand-off to
// the component. confirmed carries the person's confirmation after another signer's revocation. Answers why nothing
// was handed off, nil where nothing was due or the hand-off was taken.
func (self *Sidecar) runForwardingSetup(confirmed bool) error {
	forwarding := self.forwardingState()
	forwarding.runLock.Lock()
	defer forwarding.runLock.Unlock()
	forwarding.stateLock.Lock()
	device := forwarding.device
	forwarding.stateLock.Unlock()
	if device == nil {
		return errors.New("no device of the app's VPN component is known")
	}
	ctx, cancel := context.WithTimeout(self.ctx, forwarding.settings.SetupTimeout)
	defer cancel()
	networkId, core, err := self.forwardingNetwork()
	if err != nil {
		return err
	}
	if core == nil {
		return self.runRemoteForwardingSetup(ctx, device, networkId, confirmed)
	}
	reason, err := core.ForwardingSetupDue(networkId)
	if err != nil {
		return err
	}
	switch {
	case reason == sidecar.ForwardingSetupForeignRevocation && !confirmed:
		self.raiseForwardingRevoked(networkId)
		return sidecar.ErrForwardingSetupNeedsConfirm
	case reason == sidecar.ForwardingSetupNotDue && !confirmed && !forwardingDeviceNeedsHandOff(device, networkId):
		return nil
	}
	keys, err := device.forwardingKeys(connect.Id(networkId))
	if err != nil {
		return fmt.Errorf("the VPN component's keys: %w", err)
	}
	handOff, err := core.SetUpForwarding(ctx, networkId, keys)
	if err != nil {
		if errors.Is(err, sidecar.ErrForwardingSetupNeedsConfirm) {
			self.raiseForwardingRevoked(networkId)
		}
		return err
	}
	if err := forwarding.deliver(device, handOff); err != nil {
		return err
	}
	self.sendForwardingNameZones()
	return nil
}

// The remote backend's run: the daemon says what is due in its witness, runs the setup, and the app relays the
// hand-off to its VPN component.
func (self *Sidecar) runRemoteForwardingSetup(ctx context.Context, device deviceForwardingChannel, networkId sidecar.Id, confirmed bool) error {
	witness, err := self.relayForwardingWitness(ctx)
	if err != nil {
		return err
	}
	if witness.Fork || witness.Pin == nil {
		return sidecar.ErrForwardingSetupRefused
	}
	switch {
	case witness.SetupDue == string(sidecar.ForwardingSetupForeignRevocation) && !confirmed:
		self.raiseForwardingRevoked(networkId)
		return sidecar.ErrForwardingSetupNeedsConfirm
	case witness.SetupDue == "" && !confirmed && !forwardingDeviceNeedsHandOff(device, networkId):
		return nil
	}
	keys, err := device.forwardingKeys(connect.Id(networkId))
	if err != nil {
		return fmt.Errorf("the VPN component's keys: %w", err)
	}
	handOff, err := self.relayForwardingSetup(ctx, keys, confirmed)
	if err != nil {
		return err
	}
	return self.forwardingState().deliver(device, handOff)
}

// The component's sealed state survives the app. A generated set still needs its hand-off after an app crash,
// and a client that lapsed while the app was closed needs a fresh one. Neither state confirms a revocation.
func forwardingDeviceNeedsHandOff(device deviceForwardingChannel, networkId sidecar.Id) bool {
	var status *BridgeStatus
	switch reporter := device.(type) {
	case *DeviceRemote:
		status = reporter.bridgeStatusForHandOff()
	case interface{ GetBridgeStatus() *BridgeStatus }:
		status = reporter.GetBridgeStatus()
	default:
		return false
	}
	if status == nil || status.Networks == nil {
		return false
	}
	for i := 0; i < status.Networks.Len(); i++ {
		row := status.Networks.Get(i)
		if row != nil && row.NetworkId != nil && row.NetworkId.id == [16]byte(networkId) {
			return row.Lapsed || row.KeySet == deviceForwardKeySetGenerated
		}
	}
	return false
}

// Offers ConfirmForwardingSetup: bridge_alarm forwarding_revoked for networkId.
func (self *Sidecar) raiseForwardingRevoked(networkId sidecar.Id) {
	self.events.offer(sidecar.SidecarEvent{
		Kind:        sidecar.SidecarEventBridgeAlarm,
		BridgeAlarm: sidecar.SidecarBridgeAlarm(SidecarBridgeAlarmForwardingRevoked),
	})
}

// Sends the witness hint while the role knows the device: every WitnessInterval and at each head_alarm, and a due
// setup found then runs.
func (self *Sidecar) runForwardingWitness(ctx context.Context) {
	forwarding := self.forwardingState()
	if self.events != nil {
		remove := self.events.addListener(&sidecarForwardingWitnessWake{wake: forwarding.wake})
		defer remove()
	}
	var unfollow func()
	defer func() {
		if unfollow != nil {
			unfollow()
		}
	}()
	for {
		self.sendForwardingWitness(ctx)
		if unfollow == nil {
			unfollow = self.followForwardingNameZones(ctx)
		}
		self.sendForwardingNameZones()
		select {
		case <-ctx.Done():
			return
		case <-forwarding.wake:
		case <-time.After(forwarding.settings.WitnessInterval):
		}
	}
}

// One witness: the core's or the daemon's pin and fork to the component when either moved, and a setup when one is
// due. Answers whether a hint went.
func (self *Sidecar) sendForwardingWitness(ctx context.Context) bool {
	forwarding := self.forwardingState()
	forwarding.stateLock.Lock()
	device := forwarding.device
	forwarding.stateLock.Unlock()
	if device == nil {
		return false
	}
	networkId, core, err := self.forwardingNetwork()
	if err != nil {
		return false
	}
	var pin, refused *bridge.AuthPin
	var fork bool
	var due string
	if core != nil {
		witness, err := core.ForwardingWitness(networkId)
		if err != nil {
			return false
		}
		pin, fork, refused, due = witness.Pin, witness.Fork, witness.Refused, string(witness.SetupDue)
	} else {
		witness, err := self.relayForwardingWitness(ctx)
		if err != nil {
			return false
		}
		pin, fork, refused, due = witness.Pin, witness.Fork, witness.Refused, witness.SetupDue
	}
	if !fork && pin != nil {
		if due == "" {
			if !forwarding.deliverPending(device) && forwardingDeviceNeedsHandOff(device, networkId) {
				go self.runForwardingSetup(false)
			}
		} else {
			// An obsolete token must not survive a signed withdrawal, rotation or change of client generation.
			forwarding.stateLock.Lock()
			forwarding.pendingHandOff = nil
			forwarding.stateLock.Unlock()
			go self.runForwardingSetup(false)
		}
	}
	if core != nil && !fork && pin != nil {
		// a Community network's pages first, so the component holds what the pin names
		self.handForwardingCommunity(ctx, core, device, networkId)
	}
	moved := func() bool {
		forwarding.stateLock.Lock()
		defer forwarding.stateLock.Unlock()
		if forwarding.sentOnce && forwarding.sentPinVersion == pin.GetVersion() && forwarding.sentFork == fork &&
			forwarding.sentRefused == refused.GetVersion() {
			return false
		}
		return true
	}()
	if !moved || pin == nil {
		return false
	}
	if err := device.forwardingWitness(connect.Id(networkId), pin, fork, refused); err != nil {
		return false
	}
	forwarding.stateLock.Lock()
	if forwarding.device == device {
		forwarding.sentOnce, forwarding.sentPinVersion, forwarding.sentFork, forwarding.sentRefused = true, pin.GetVersion(), fork, refused.GetVersion()
	}
	forwarding.stateLock.Unlock()
	return true
}

// Follows the private names' zones in the core and hands each change to the component, once the core knows its network:
// what ends that, nil while there is nothing to follow.
func (self *Sidecar) followForwardingNameZones(ctx context.Context) func() {
	_, core, err := self.forwardingNetwork()
	if err != nil {
		return nil
	}
	named, ok := core.(sidecarForwardingNameZonesCore)
	if !ok {
		return nil
	}
	forwarding := self.forwardingState()
	return named.FollowBridgeNameZones(ctx, nil, func(names *sidecar.BridgeNameZones) {
		forwarding.stateLock.Lock()
		forwarding.nameZones = names
		forwarding.stateLock.Unlock()
		self.sendForwardingNameZones()
	})
}

// Hands the component the private names' zones it has not taken yet. One that can't take them now, unreachable or not
// set up, is asked again after its hand-off and at each witness.
func (self *Sidecar) sendForwardingNameZones() {
	forwarding := self.forwardingState()
	forwarding.nameZonesLock.Lock()
	defer forwarding.nameZonesLock.Unlock()
	forwarding.stateLock.Lock()
	names, sent, stopped := forwarding.nameZones, forwarding.sentNameZones, forwarding.stopped
	device := forwarding.device
	forwarding.stateLock.Unlock()
	channel, ok := device.(deviceForwardingNameZonesChannel)
	if !ok || stopped || names == nil || names == sent {
		return
	}
	networkId, _, err := self.forwardingNetwork()
	if err != nil {
		return
	}
	if err := channel.forwardingNameZones(deviceRemoteForwardingNameZonesOf(connect.Id(networkId), names)); err != nil {
		return
	}
	forwarding.stateLock.Lock()
	defer forwarding.stateLock.Unlock()
	if forwarding.device == device {
		forwarding.sentNameZones = names
	}
}

// names as the device channel carries them. A network that publishes more labels than the bound holds is handed the first
// of them: a client name equal to one left out then answers its device, on this phone alone.
func deviceRemoteForwardingNameZonesOf(networkId connect.Id, names *sidecar.BridgeNameZones) *DeviceRemoteForwardingNameZones {
	carried := &DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: names.Zones, PublishedNamesKnown: names.PublishedNames != nil}
	byteCount := 0
	for _, zone := range names.Zones {
		byteCount += len(zone)
	}
	for _, name := range names.PublishedNames {
		if byteCount += len(name); deviceForwardNameZonesMaxByteCount < byteCount {
			break
		}
		carried.PublishedNames = append(carried.PublishedNames, name)
	}
	return carried
}

// One run of the Community hand-off (the file's community row): the core's pages to device's component for networkId,
// where the core and the device both answer it. Answers the run's result, nil where none ran or it failed before
// the component answered.
func (self *Sidecar) handForwardingCommunity(ctx context.Context, core sidecarForwardingSetupCore, device deviceForwardingChannel, networkId sidecar.Id) *sidecar.ForwardingCommunityHandResult {
	communityCore, ok := core.(sidecarForwardingCommunityCore)
	if !ok {
		return nil
	}
	channel, ok := device.(deviceForwardingCommunityChannel)
	if !ok {
		return nil
	}
	result, _ := communityCore.HandForwardingCommunity(ctx, networkId, self.forwardingState().settings.Community, func(ctx context.Context, page *sidecar.ForwarderCommunityPage) (*sidecar.ForwarderCommunityStanding, error) {
		carried, err := channel.forwardingCommunity(deviceRemoteForwardingCommunityOf(connect.Id(networkId), page))
		if err != nil {
			return nil, err
		}
		return deviceForwardCommunityStandingOf(carried)
	})
	// a part not handed waits for the next run (result.Incomplete), the component keeping its last state meanwhile
	return result
}

// The person's confirmation in the app, after bridge_alarm forwarding_revoked, that forwarding may be set up again in
// networkId after another signer revoked it (DESIGN-DETAILS 4.2.6): the core or the daemon records it, and the setup
// runs. A person's act in the app's UI, never MCP's. The result is Ok once the component took the hand-off.
func (self *Sidecar) ConfirmForwardingSetup(networkId *Id, callback SidecarResultCallback) {
	trace(func() {
		go func() {
			result, err := traceWithReturnError(func() (*SidecarResult, error) {
				return sidecarResultOf("", self.confirmForwardingSetup(networkId)), nil
			})
			if callback != nil {
				callback.Result(result, err)
			}
		}()
	})
}

// ConfirmForwardingSetup's work.
func (self *Sidecar) confirmForwardingSetup(networkId *Id) error {
	if networkId == nil {
		return errors.New("a confirmation names its network")
	}
	followed, core, err := self.forwardingNetwork()
	if err != nil {
		return err
	}
	if followed != sidecar.Id(networkId.id) {
		return errors.New("this sidecar's network is another")
	}
	if core != nil {
		if err := core.ConfirmForwardingSetup(followed); err != nil {
			return err
		}
	}
	return self.runForwardingSetup(true)
}

// Ends the witness loop: the Sidecar closed.
func (self *Sidecar) stopForwarding() {
	self.stateLock.Lock()
	forwarding := self.forwarding
	self.stateLock.Unlock()
	if forwarding == nil {
		return
	}
	forwarding.stateLock.Lock()
	defer forwarding.stateLock.Unlock()
	forwarding.stopped = true
	if forwarding.cancel != nil {
		forwarding.cancel()
	}
}
