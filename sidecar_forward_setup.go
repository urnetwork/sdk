//go:build !ios_extension && !js

// Forwarding's setup from the sidecar role (§18.6's Setup, DESIGN-DETAILS 4.2.6's S steps; D-SDK-32, I-7, owner
// decision 197; SDK-M8-07): the sidecar role's one act for its VPN component. After EnrollWithDevice, and whenever the
// role finds a setup due while it knows that device, it asks the component for its keys' public halves, has its core
// run Sidecar.SetUpForwarding for them (the forwarding Delegation, its key at gkm, its wrap, F's mint), and hands the
// component the answer; on the remote backend the paired daemon runs the setup (bridge.forwarding.setup) and the app
// relays the hand-off. No key of the sidecar's crosses and none of the component's: the keys are public halves and the
// hand-off holds F's token, which goes to the component alone and reaches no log (I-7).
//
//	when      the core's ForwardingSetupDue: a new client generation, the 90-day rotation, no live Delegation; also a
//	          component that holds nothing of the network, an undelivered set or a lapsed client; after
//	          another signer revoked the Delegation (foreign_revocation) only once the person confirms in the app, which
//	          the role offers by raising bridge_alarm forwarding_revoked, at once and then at doubling waits from 10
//	          minutes to a day while it waits, and ConfirmForwardingSetup runs it
//	witness   every WitnessInterval while the role knows the device, and at once at each head_alarm the core raises,
//	          a fork it found among them, its witnessed pin and fork go to the component as a hint (ForwardingWitness)
//	          when either moved; a due setup found then runs too
//	names     at each witness, and at once when the core's label table moves them, the zones the component's names
//	          answer under (§12.9), when they are not the ones it took last with a hand-off or here: the network's
//	          label may land, and its alias change, after a setup. None are handed before the label is known. On the
//	          local backend the labels that the network's zone publishes go with them (Sidecar.FollowBridgeNameZones;
//	          device_sidecar_channel_names.go), which the component may not read at api; a daemon's witness names the
//	          zones alone
//	device    the app's Device given to EnrollWithDevice, which carries the VPN component (DeviceLocal in process on
//	          Android, DeviceRemote over the device RPC to the Apple extensions): a role that has none since its start,
//	          as after a restart before the app enrolls again, runs nothing, since no other bound call names the device
//	          (DESIGN-DETAILS 4.7: setup has no other app-facing API; question sdk-m8-04-setup-device-at-start)

//	again     a setup that failed, and Community pages the component did not take whole, go again after RetryInterval,
//	          doubling to WitnessInterval, and at once when the core tells that something moved (AddForwardingCallback:
//	          its setup was installed, or a Community network's log applied an entry), or when the devices the island
//	          is paired with change in number, since a peer that unpaired this device files nothing here. A component
//	          that has just taken its keys lacks the pages, so they too go after RetryInterval. A failure is logged,
//	          naming no key
//	community on a Community network, at each witness and before it, the core's pages from its store to the component
//	          (Sidecar.HandForwardingCommunity; device_sidecar_channel_community.go; STORAGE-814 T62, D-SDK-35), or
//	          the daemon's on the remote backend (sidecar_remote_forward_community.go), where the device answers it:
//	          what the component lacks of the log, its bases' rows and heads, gkm's statements and the paired devices'
//	          signed answers, so a narrowing reaches the component at the role's next run. Pro and Team hand nothing;
//	          a run the component did not take whole leaves the rest to the next, the component keeping its last state;
//	          a fork found hands nothing. The pin waits with a log that did not go, as at a component that has not yet
//	          heard api's marker, or that still follows the store this device left until its hand-off
//	          (owner decision 816): it would find the pin withheld from it, or off its log
//
// The core's setup refuses where its host installed no setup sources (ErrForwardingSetupUnavailable), which an app
// host's core does not yet compose (its config follower, gkm and statement poster, as for evs): the run reports it and
// nothing is handed off. Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// What the core tells of the moments a component may lack something it holds: *sidecar.Sidecar, or a test's.
type sidecarForwardingChangesCore interface {
	// Calls callback, which must not block, at each such moment, until the answer is called.
	AddForwardingCallback(callback func()) func()
}

var _ sidecarForwardingChangesCore = (*sidecar.Sidecar)(nil)

// What the core tells of the zones a component's names answer under (§12.9): *sidecar.Sidecar, or a test's.
type sidecarForwardingNamesCore interface {
	// Calls callback, which must not block, when PrivateNameZones may read differently, until the answer is called.
	AddNameZonesCallback(callback func()) func()
	PrivateNameZones() []string
}

var _ sidecarForwardingNamesCore = (*sidecar.Sidecar)(nil)

// What the setup run is held to.
type sidecarForwardingSetupSettings struct {
	// The bound of one setup, its Delegation's landing and F's mint included: 3 min.
	SetupTimeout time.Duration
	// How often the witness hint is read and sent while the role knows the device: 5 min.
	WitnessInterval time.Duration
	// The first wait before what a run left undone goes again, doubled each time up to WitnessInterval: 2 s.
	RetryInterval time.Duration
	// The first wait before a revocation that still waits for the person's confirmation raises its bridge_alarm again,
	// doubled each time up to RevokedAlarmMaxInterval, as §17.8's forwarding roles repeat theirs: 10 min, up to a day.
	RevokedAlarmInterval    time.Duration
	RevokedAlarmMaxInterval time.Duration
	// The Community hand-off's run (sidecar.ForwardingCommunityHandSettings); nil takes its defaults.
	Community *sidecar.ForwardingCommunityHandSettings
}

// The defaults, a fresh value each call.
func defaultSidecarForwardingSetupSettings() *sidecarForwardingSetupSettings {
	return &sidecarForwardingSetupSettings{
		SetupTimeout:            3 * time.Minute,
		WitnessInterval:         5 * time.Minute,
		RetryInterval:           2 * time.Second,
		RevokedAlarmInterval:    10 * time.Minute,
		RevokedAlarmMaxInterval: 24 * time.Hour,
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
	// a setup the witness loop started is under way, and the last one it started failed
	settingUp   bool
	setupFailed bool
	// the last Community pages did not go whole, or the component took its keys since
	communityUndone bool
	// what was logged last of pages that did not go whole, so a cause is said once, "" after a whole run
	communityCause string
	// a wait for the daemon's changes is under way (sidecar_remote_forward_changes.go)
	communityFollowed bool
	// while another signer's revocation waits for the person: the network it is of, when its alarm goes again, and the
	// wait before that; zero for none raised
	revokedAlarmNetworkId sidecar.Id
	revokedAlarmAt        time.Time
	revokedAlarmWait      time.Duration
	// the clock the alarm's waits are read on; time.Now, or a test's
	now func() time.Time
	// wakes the witness loop at once: a head_alarm the core raised, or a move the core tells of
	wake chan struct{}
	// the private names' zones as the core or the daemon last told them, nil before, and the ones the component took
	// last, with a hand-off or alone, nil for none
	nameZones     *sidecar.BridgeNameZones
	sentNameZones *sidecar.BridgeNameZones

	// one hand-over of the private names' zones at a time, so none overtakes a newer one; taken before stateLock
	nameZonesLock sync.Mutex
	// tells the witness loop that a setup ended, so what is undone goes again after a wait
	ended chan struct{}
}

// Wakes the witness loop at once. Never blocks.
func (self *sidecarForwarding) wakeLoop() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Whether the last run left something the loop takes up again by itself. A setup under way tells of its own end.
func (self *sidecarForwarding) undone() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.device != nil && !self.settingUp && (self.setupFailed || self.communityUndone)
}

// The witness loop's wake on the Sidecar's events: a head_alarm, which may be a fork the core found, sends the witness
// at once rather than at the next interval, so the component holds pending on it promptly; and a pairing made or ended
// hands the component the paired set, which closes the way to a device that unpaired this one. Never blocks.
type sidecarForwardingWitnessWake struct {
	wake chan struct{}

	stateLock sync.Mutex
	// the devices the island was paired with at the last storage event, and whether a pairing waited then
	pairedCount    int32
	pairingPending bool
}

func (self *sidecarForwardingWitnessWake) SidecarEventReceived(event *SidecarEvent) {
	if event == nil || event.Kind != string(sidecar.SidecarEventHeadAlarm) && !self.pairedMoved(event) {
		return
	}
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Whether event says that the island is paired with other devices than at the last one: their number is another, or a
// pairing that waited then waits no more, which may have put a new device in the place of one that left.
func (self *sidecarForwardingWitnessWake) pairedMoved(event *SidecarEvent) bool {
	if event.Kind != string(sidecar.SidecarEventStorage) || event.Storage == nil {
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	moved := self.pairedCount != event.Storage.PairedCount || self.pairingPending && !event.Storage.PairingPending
	self.pairedCount, self.pairingPending = event.Storage.PairedCount, event.Storage.PairingPending
	return moved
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
		// a component set up again may have lost what it kept, so it holds what this hand-off names and nothing else
		self.sentNameZones = nil
		if zones := handOff.GetNameZones(); 0 < len(zones) {
			self.sentNameZones = &sidecar.BridgeNameZones{Zones: zones}
		}
	case errors.Is(err, errDeviceForwardingUnreachable), errors.Is(err, errDeviceForwardingDirectoryBusy):
		self.pendingHandOff = handOff
	default:
		self.pendingHandOff = nil
	}
	return err
}

// Takes the zones a witness or the label table names, none for a label not known yet. The published labels are those the
// core's follow told, which a daemon's witness does not carry: the component then keeps the ones it holds.
func (self *sidecarForwarding) noteNameZones(zones []string) {
	if len(zones) == 0 {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	names := &sidecar.BridgeNameZones{Zones: slices.Clone(zones)}
	if held := self.nameZones; held != nil && 0 < len(held.Zones) {
		if slices.Equal(held.Zones, zones) {
			return
		}
		if held.Zones[0] == zones[0] {
			// the same network, whose label never changes; its alias moved
			names.PublishedNames = held.PublishedNames
		}
	}
	self.nameZones = names
}

// Whether a component that took sent last holds names: the zones, and the published labels where they are known.
func forwardingNameZonesHeld(sent *sidecar.BridgeNameZones, names *sidecar.BridgeNameZones) bool {
	return sent != nil && slices.Equal(sent.Zones, names.Zones) &&
		(names.PublishedNames == nil || sent.PublishedNames != nil && slices.Equal(sent.PublishedNames, names.PublishedNames))
}

// Forgets the component and all that waits for it. The same device attached again gets everything anew.
func (self *sidecarForwarding) letGo() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.device = nil
	self.pendingHandOff = nil
	self.sentOnce = false
	self.sentNameZones = nil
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
		self.forwarding = &sidecarForwarding{
			settings: defaultSidecarForwardingSetupSettings(), now: time.Now,
			wake: make(chan struct{}, 1), ended: make(chan struct{}, 1),
		}
	}
	return self.forwarding
}

// Attaches the app's VPN component at startup or after enrollment. A new attachment receives the current witness
// even when its pin has not changed. The verified network state decides whether setup or rotation is due. Nil lets go of
// the component as its device goes: nothing more is sent to it, and a hand-off that waited for it is forgotten.
func (self *Sidecar) SetForwardingDevice(device Device) {
	if device == nil {
		self.forwardingState().letGo()
		return
	}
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
		forwarding.setupFailed, forwarding.communityUndone = false, false
		forwarding.device = channel
	}
	if forwarding.cancel == nil {
		ctx, cancel := context.WithCancel(self.ctx)
		forwarding.cancel = cancel
		go self.runForwardingWitness(ctx)
		return
	}
	forwarding.wakeLoop()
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

// The core that tells when the component may lack something: the local backend's or a test's, nil for one that does not.
func (self *Sidecar) forwardingChangesCore() sidecarForwardingChangesCore {
	if core := self.forwardingState().core; core != nil {
		changes, _ := core.(sidecarForwardingChangesCore)
		return changes
	}
	if local, _ := self.backends(); local != nil {
		return local
	}
	return nil
}

// The core that tells of name zones: the local backend's or a test's, nil for one that tells none, as on the remote
// backend, whose daemon's witness carries them.
func (self *Sidecar) forwardingNamesCore() sidecarForwardingNamesCore {
	if core := self.forwardingState().core; core != nil {
		names, _ := core.(sidecarForwardingNamesCore)
		return names
	}
	if local, _ := self.backends(); local != nil {
		return local
	}
	return nil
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
	if !confirmed {
		// The witness loop's own setup, which nobody waits for: unsaid, a daemon would take it for a person's request, and
		// redial a store's holder that is away every few seconds for as long as the setup goes again.
		ctx = sidecar.WithoutHolderWait(ctx)
	}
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
	// a label that landed while the setup ran woke the loop before the component could take it
	if names := self.forwardingNamesCore(); names != nil {
		forwarding.noteNameZones(names.PrivateNameZones())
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
	if confirmed {
		// the daemon records the person's answer with the setup it runs, so a revocation it finds from here on is another
		// one, whether or not the component takes this hand-off now
		self.forwardingState().clearRevokedAlarm()
	}
	return self.forwardingState().deliver(device, handOff)
}

// The component's sealed state survives the app. A generated set still needs its hand-off after an app crash,
// and a client that lapsed while the app was closed needs a fresh one. So does a component that holds nothing of the
// network while a Delegation is live: its app was installed anew beside a daemon that stayed, or the app runs another
// component than the one set up; its new set supersedes the lost one. None of these confirms a revocation.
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
	return true
}

// Whether the alarm of a revocation in networkId that waits for the person goes now: at the first run that finds it, then
// after each wait of RevokedAlarmInterval doubling up to RevokedAlarmMaxInterval, since every witness finds it again. The
// waits are one network's: an app that follows another one now has told its person nothing of the revocation there.
func (self *sidecarForwarding) revokedAlarmDue(networkId sidecar.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	now := self.now()
	if self.revokedAlarmNetworkId != networkId {
		self.revokedAlarmNetworkId, self.revokedAlarmWait = networkId, 0
	}
	if self.revokedAlarmWait != 0 && now.Before(self.revokedAlarmAt) {
		return false
	}
	self.revokedAlarmWait = min(max(2*self.revokedAlarmWait, self.settings.RevokedAlarmInterval), self.settings.RevokedAlarmMaxInterval)
	self.revokedAlarmAt = now.Add(self.revokedAlarmWait)
	return true
}

// Notes that no revocation waits for the person, or that they answered the one that did, so the next one's alarm goes at
// once.
func (self *sidecarForwarding) clearRevokedAlarm() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.revokedAlarmNetworkId, self.revokedAlarmAt, self.revokedAlarmWait = sidecar.Id{}, time.Time{}, 0
}

// Offers ConfirmForwardingSetup for networkId: bridge_alarm forwarding_revoked, when it is due (revokedAlarmDue).
func (self *Sidecar) raiseForwardingRevoked(networkId sidecar.Id) {
	if !self.forwardingState().revokedAlarmDue(networkId) {
		return
	}
	self.events.offerOwn(sidecar.SidecarEvent{
		Kind:        sidecar.SidecarEventBridgeAlarm,
		BridgeAlarm: sidecar.SidecarBridgeAlarm(SidecarBridgeAlarmForwardingRevoked),
	})
}

// Starts a due setup beside the witness loop, one at a time, and tells the loop how it ended.
func (self *Sidecar) startForwardingSetup() {
	forwarding := self.forwardingState()
	forwarding.stateLock.Lock()
	defer forwarding.stateLock.Unlock()
	if forwarding.settingUp {
		return
	}
	forwarding.settingUp = true
	go func() {
		// a panic is a setup that failed: the app goes on, and the setup goes again
		err := traceWithError(func() error { return self.runForwardingSetup(false) })
		// another signer's revocation waits for the person, and a device that hosts no component for another one, not for a repeat
		failed := err != nil && !errors.Is(err, sidecar.ErrForwardingSetupNeedsConfirm) && !errors.Is(err, errDeviceBridgeOff)
		forwarding.stateLock.Lock()
		forwarding.settingUp, forwarding.setupFailed = false, failed
		if err == nil {
			forwarding.communityUndone = true
		}
		forwarding.stateLock.Unlock()
		// a component that does not answer, or whose directory another one still closes, is asked again without a word
		waits := errors.Is(err, errDeviceForwardingUnreachable) || errors.Is(err, errDeviceForwardingDirectoryBusy)
		if failed && !waits && self.ctx.Err() == nil {
			connect.DefaultLogger().Warningf("[bridge]the VPN component is not set up yet: %v", err)
		}
		select {
		case forwarding.ended <- struct{}{}:
		default:
		}
	}()
}

// Sends the witness hint while the role knows the device: every WitnessInterval, at each head_alarm and when the core
// tells that something moved, and a due setup found then runs. What a run leaves undone goes again sooner.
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
	if core := self.forwardingNamesCore(); core != nil {
		remove := core.AddNameZonesCallback(forwarding.wakeLoop)
		defer remove()
	}
	if core := self.forwardingChangesCore(); core != nil {
		remove := core.AddForwardingCallback(forwarding.wakeLoop)
		defer remove()
	}
	retry := time.Duration(0)
	for {
		// a panic is a witness that did not go: the app goes on, and the witness goes again after a wait
		err := trace(func() { self.sendForwardingWitness(ctx) })
		if err != nil && ctx.Err() == nil {
			connect.DefaultLogger().Warningf("[bridge]the VPN component was not sent the network's state: %v", err)
		}
		if unfollow == nil {
			unfollow = self.followForwardingNameZones(ctx)
		}
		for waiting := true; waiting; {
			wait := forwarding.settings.WitnessInterval
			if err != nil || forwarding.undone() {
				retry = min(max(2*retry, forwarding.settings.RetryInterval), wait)
				wait = retry
			}
			select {
			case <-ctx.Done():
				return
			case <-forwarding.ended:
				// waits again, now for what the setup left undone
				continue
			case <-forwarding.wake:
				retry = 0
			case <-time.After(wait):
			}
			waiting = false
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
	// the zones that the witness named, or the core's follow, whatever else of this witness goes
	defer self.sendForwardingNameZones()
	var pin, refused *bridge.AuthPin
	var fork bool
	var due string
	var nameZones []string
	if core != nil {
		witness, err := core.ForwardingWitness(networkId)
		if err != nil {
			return false
		}
		pin, fork, refused, due, nameZones = witness.Pin, witness.Fork, witness.Refused, string(witness.SetupDue), witness.NameZones
	} else {
		witness, err := self.relayForwardingWitness(ctx)
		if err != nil {
			return false
		}
		pin, fork, refused, due, nameZones = witness.Pin, witness.Fork, witness.Refused, witness.SetupDue, witness.NameZones
	}
	forwarding.noteNameZones(nameZones)
	if due != string(sidecar.ForwardingSetupForeignRevocation) {
		forwarding.clearRevokedAlarm()
	}
	if !fork && pin != nil {
		if due == "" {
			if !forwarding.deliverPending(device) && forwardingDeviceNeedsHandOff(device, networkId) {
				self.startForwardingSetup()
			} else {
				forwarding.stateLock.Lock()
				forwarding.setupFailed = false
				forwarding.stateLock.Unlock()
			}
		} else {
			// An obsolete token must not survive a signed withdrawal, rotation or change of client generation.
			forwarding.stateLock.Lock()
			forwarding.pendingHandOff = nil
			forwarding.stateLock.Unlock()
			self.startForwardingSetup()
		}
	}
	if !fork && pin != nil {
		// a Community network's pages first, so the component holds what the pin names
		if !self.handForwardingCommunity(ctx, core, device, networkId) {
			return false
		}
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

// Takes the zones that ur's daemon told with a witness, which sendForwardingNameZones hands on where they differ. A daemon
// that knows none now changes nothing, and one that couldn't read what the zone publishes leaves what was read before.
func (self *sidecarForwarding) heldNameZones(names *sidecar.BridgeNameZones) {
	if names == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	held := self.nameZones
	if held != nil && names.PublishedNames == nil {
		names = &sidecar.BridgeNameZones{Zones: names.Zones, PublishedNames: held.PublishedNames}
	}
	if held == nil || !slices.Equal(held.Zones, names.Zones) || !slices.Equal(held.PublishedNames, names.PublishedNames) ||
		(held.PublishedNames == nil) != (names.PublishedNames == nil) {
		self.nameZones = names
	}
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
	if !ok || stopped || names == nil || forwardingNameZonesHeld(sent, names) {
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
// where the core and the device both answer it. Answers whether the witness may follow it: no page was due, or the log's
// went, whatever other part did not.
func (self *Sidecar) handForwardingCommunity(ctx context.Context, core sidecarForwardingSetupCore, device deviceForwardingChannel, networkId sidecar.Id) bool {
	forwarding := self.forwardingState()
	keep := func(err error) {
		forwarding.stateLock.Lock()
		defer forwarding.stateLock.Unlock()
		if forwarding.device == device {
			// a device that hosts no component takes no page however often it is asked
			forwarding.communityUndone = err != nil && !errors.Is(err, errDeviceBridgeOff)
		}
		cause := ""
		if err != nil {
			cause = err.Error()
		}
		if cause != "" && cause != forwarding.communityCause && ctx.Err() == nil {
			connect.DefaultLogger().Warningf("[bridge]the VPN component lacks a part of the network's pages: %v", err)
		}
		forwarding.communityCause = cause
	}
	communityCore, coreHands := core.(sidecarForwardingCommunityCore)
	if core == nil {
		// the daemon's Sidecar reads the pages from its store, and the app carries them
		if backend, err := self.remoteForwarding(); err == nil {
			communityCore, coreHands = &sidecarRemoteForwardingCommunity{backend: backend}, true
		}
	}
	channel, deviceTakes := device.(deviceForwardingCommunityChannel)
	if !coreHands || !deviceTakes {
		keep(nil)
		return true
	}
	result, err := communityCore.HandForwardingCommunity(ctx, networkId, forwarding.settings.Community, func(ctx context.Context, page *sidecar.ForwarderCommunityPage) (*sidecar.ForwarderCommunityStanding, error) {
		carried, err := channel.forwardingCommunity(deviceRemoteForwardingCommunityOf(connect.Id(networkId), page))
		if err != nil {
			return nil, err
		}
		return deviceForwardCommunityStandingOf(carried)
	})
	// a part not handed waits for the next run (result.Incomplete), the component keeping its last state meanwhile
	keep(err)
	if core == nil && result != nil && result.Standing != nil && result.Standing.Community {
		self.followForwardingCommunity(ctx)
	}
	// a hand that broke off, its daemon's session gone, tells of no part, though pages went before
	return err == nil || errors.Is(err, sidecar.ErrForwardingCommunityIncomplete) && result.LogHanded()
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
		// a revocation that the setup finds from here on is another one, which no witness may have come between to tell
		self.forwardingState().clearRevokedAlarm()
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
