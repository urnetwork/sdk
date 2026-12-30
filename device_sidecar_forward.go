//go:build !js

// The VPN component's forwarding host in DeviceLocal (DESIGN-DETAILS 4.2.6, the component's side; §18.6's Setup,
// Following and posture; D-SDK-13, D-SDK-20, D-SDK-32, DP1, owner decision 197; SDK-M8-16): one forwarding role per
// network a hand-off names, each with its own key sets (device_sidecar_forward_keys.go), sealed store
// (device_sidecar_forward_store.go), posture, Forwarder and forwarding client F, so forwarding never waits on the app.
//
//	keys       C0: keys(networkId) generates a key set into next, the root key with it where none is, and answers the
//	           public halves alone, with this device as host client in its device client's network; a repeat while
//	           next is unpromoted answers the same set. Keys are made only here, at a setup
//	hand-off   C7: handOff checks that the Signed Delegation names exactly next's public keys, the Pending's sidecar
//	           and, in the device client's network, this device, signed by that sidecar; keeps F's token in the key
//	           store, the hand-off without it in the sealed store and the Delegation's id beside next; anchors the
//	           posture while it is legacy; and runs the network's Forwarder on F
//	           A hand-off anchored in another log than the one kept moves the role to that store's own posture, records
//	           and floor, pending first, where the log kept is one the network's own devices hold, as a device leaves its
//	           island's for a store of theirs or, after an upgrade, for the hosted log another store became (owner
//	           decision 816), or where the component never held a state of it. Once it held one of a log api serves,
//	           which is a hosted network's for good, another is refused (checkLeave)
//	promotion  C8: once the component's own posture holds a state at or past delegation_at that shows that Delegation
//	           live, next becomes current and the old set goes; until then current signs, and a kill between the
//	           hand-off and the promotion keeps it signing
//	following  the Forwarder follows the log on F, applies what the posture can check at once and compiles the rest,
//	           handing states to the network's posture (the sink), all with no sidecar role running; it reads each
//	           base's config head through F's head reader at the state at that base (device_sidecar_forward_heads.go,
//	           on every VPN component's leg); team hints come by §6.8's long-poll on F, which reaches every
//	           network (D's pushes on 21842 wait on PROTO's move of the push types, plan-PROTO-device-role-push-types)
//	refresh    F refreshes itself by its own proofs at 40 to 50% of its lifetime, keeping the new token before it is
//	           presented
//	lapse      F past its exp lapses with no grace (§18.6's after row), found at start, at a failed refresh, or at a
//	           failed follow while no refresh is in flight: the posture takes the fork hold, which a witness's fork
//	           shares, before the role shows the lapse or the Forwarder raises forward_client_lapsed, so no status
//	           reports a lapse while the posture still serves its state (markLapsed), and holds it pending until a new
//	           hand-off
//	names      nameZones hands the zones the private names answer under (§12.9), which F may not read at api
//	           (device_sidecar_forward_names.go)
//	witness    witness(networkId, pin, fork) hands the app's witnessed pin to the Forwarder, which follows to it and
//	           raises head_alarm on a pin off its chain; a fork holds the posture pending until a later witness clears it
//	alarms     the Forwarder's bridge_alarm stands in the role's status and its head_alarm, the newest, with its two
//	           pins, and each one raised tells the status listeners, so the mirror carries both to the app (§18.6)
//	wipe       the sidecar's own sign-out, which leaves the posture legacy, erases the network's keys, store and floor
//
// The router (device_sidecar.go) takes each network's block, the first-joined's where two collide, and hosting runs
// only in the device client's network, the one role whose hook the exit NAT takes. Forwarding runs whenever the VPN
// component runs (§17.16; device_sidecar_parts.go). Forwarding waits in pending while a previous device
// holds its directory (AN-35). The settings follow the host class: an Apple extension's compile within 10 MiB
// under a 30 MiB heap ceiling, Android's within 16 MiB, a desktop service's within 64 MiB (DefaultForwarderSettings).
//
// On Android the VPN service shares the app's process until app work gives it one of its own (§18.15, §18.16): this
// file's key store, names and directory are apart from the sidecar role's meanwhile, and the process boundary is the
// app's to build. Untagged: the tunnel links it, naming the root only through the Forwarder and its client. Logs name
// network ids and positions, never a key, token or address (I-7, I-13). Safe for concurrent use.

package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// What a VPN component's forwarding roles are tuned by, beside each Forwarder's own settings.
type deviceForwardingSettings struct {
	// StateDirCloseWait bounds each background wait for the previous owner to stop.
	StateDirCloseWait time.Duration
	// Where in F's lifetime, iat to exp, it refreshes: a point drawn between these fractions by a hash of the token,
	// so every process takes the same point for one token (§18.6's after row): 40% and 50%.
	RefreshWindowStart float64
	RefreshWindowEnd   float64
	// The wait after a failed refresh, doubling to the max: 10 s and 10 min.
	RefreshRetryMinTimeout time.Duration
	RefreshRetryMaxTimeout time.Duration
	// The bound of one refresh, a request's as PollTimeout is, in real time: 30 s, as long as one of the Forwarder's
	// fetches. One past it fails, so a refresh api never answers neither stalls F's refreshes nor holds off a lapse,
	// which a refresh in flight decides (clientLapsed). Non-positive bounds none.
	RefreshTimeout time.Duration
	// The bound of one long-poll on F, which api holds up to 25 s: 40 s.
	PollTimeout time.Duration
	// The wait after a failed poll, doubling to the max: 1 s and 60 s.
	PollRetryMinTimeout time.Duration
	PollRetryMaxTimeout time.Duration
	// How often a role looks whether its handed-off key set may be promoted (C8): 1 min.
	PromotionCheckInterval time.Duration
	// Each Forwarder's settings; nil takes DefaultForwarderSettings of the device's host class.
	Forwarder *sidecar.ForwarderSettings
	// Each role's Community feed (device_sidecar_forward_community.go); nil takes
	// sidecar.DefaultForwarderCommunitySettings.
	Community *sidecar.ForwarderCommunitySettings
}

// The defaults, a fresh value each call.
func defaultDeviceForwardingSettings() *deviceForwardingSettings {
	return &deviceForwardingSettings{
		StateDirCloseWait:      3 * time.Second,
		RefreshWindowStart:     0.4,
		RefreshWindowEnd:       0.5,
		RefreshRetryMinTimeout: 10 * time.Second,
		RefreshRetryMaxTimeout: 10 * time.Minute,
		RefreshTimeout:         30 * time.Second,
		PollTimeout:            40 * time.Second,
		PollRetryMinTimeout:    time.Second,
		PollRetryMaxTimeout:    60 * time.Second,
		PromotionCheckInterval: time.Minute,
	}
}

// The forwarding host class of this build: an Apple network extension on iOS, or on macOS under the ios_extension leg;
// Android's VPN service; a desktop service everywhere else.
func deviceForwarderHostClass() sidecar.ForwarderHostClass {
	switch {
	case runtime.GOOS == "ios", runtime.GOOS == "darwin" && deviceForwardAppleExtension:
		return sidecar.ForwarderHostApple
	case runtime.GOOS == "android":
		return sidecar.ForwarderHostAndroid
	}
	return sidecar.ForwarderHostDesktop
}

// The key set states a status names (4.2.6). Format values: the status mirror carries them.
const (
	deviceForwardKeySetNone      = "none"
	deviceForwardKeySetGenerated = "generated"
	deviceForwardKeySetDelegated = "delegated"
	deviceForwardKeySetActive    = "active"
)

// What a role's Forwarder and F are built over, which the device supplies once it is built: the network space's urls,
// the client strategy's transport, the device client's id and ClientKey public key, the wake of the device's status
// listeners, which never blocks, and the clock every loop of the role and its Forwarder reads, nil for real time.
type deviceForwardingDeps struct {
	ctx           context.Context
	apiUrl        string
	platformUrl   string
	transport     http.RoundTripper
	hostClient    func() (clientId []byte, publicKey []byte)
	statusChanged func()
	clock         sidecar.Clock
	tunnelAddress netip.Addr
	// a test's generator of a link's window clients in place of connect's, nil for connect's (device_sidecar_host.go)
	linkGenerator func(ctx context.Context, source *deviceForwardLinkSource, credentials connect.NetworkClientCredentials, target connect.Id) connect.MultiClientGenerator
	// a test's hooks, nil for none: after a lapse is kept and before the posture is put on its hold (markLapsed), and
	// after the fork hold is read and before the posture's write of it (applyFork)
	testingBeforeLapseHold func()
	testingBeforeForkWrite func()
	// shown what a role's Forwarder is about to be built with, nil for none
	testingForwarderArgs func(args *sidecar.ForwarderArgs)
	// told each peer whose binding a role's Forwarder is to read again (readBindingAgain), nil for none; never blocks
	testingReadBindingAgain func(networkId connect.Id, sidecarId connect.Id)
}

// deps' clock, or real time.
func (self *deviceForwardingDeps) clockOrReal() sidecar.Clock {
	if self == nil || self.clock == nil {
		return sidecar.RealClock{}
	}
	return self.clock
}

// A device's forwarding roles (the file's comment). Nil on a device given no forwarding key store or directory, which
// refuses every setup.
type deviceLocalForwardingHost struct {
	owner           *deviceLocalBridgeOwner
	secrets         *deviceForwardSecrets
	request         deviceForwardDirectoryRequest
	deviceNetworkId connect.Id
	bridgeSettings  *sidecardevice.BridgeSettings
	settings        *deviceForwardingSettings
	log             connect.Logger

	stateLock         sync.Mutex
	directory         *deviceForwardDirectory
	networks          *deviceForwardNetworks
	roles             map[connect.Id]*deviceLocalForwarding
	deps              *deviceForwardingDeps
	waiting           bool
	cancelReleaseWake func()
	ready             bool
	closed            bool
	// Startup and channel operations admitted before close can access the leased storage.
	work sync.WaitGroup
	// Link shutdown includes generated clients that carry the role's credentials.
	links sync.WaitGroup
	// the pool the links' direct connections share (device_sidecar_link_memory.go)
	linkWebRtc deviceBridgeLinkWebRtc
	// under stateLock: the links open for every network together, where the process bounds them (admitLink)
	linkCount int
	// the wipes running, which close joins
	wipes sync.WaitGroup
}

// The host of a device built on settings for networkId, or nil where the app gave no forwarding key store or no
// absolute ForwardStateDir: such a device keeps the M4 seam's store and sets nothing up.
func newDeviceLocalForwardingHost(settings *DeviceLocalSettings, networkId connect.Id, bridgeSettings *sidecardevice.BridgeSettings, log connect.Logger) (*deviceLocalForwardingHost, error) {
	if settings.forwardKeyStore == nil || settings.ForwardStateDir == "" || !filepath.IsAbs(settings.ForwardStateDir) {
		return nil, nil
	}
	request, err := newDeviceForwardDirectoryRequest(settings.ForwardStateDir)
	if err != nil {
		return nil, err
	}
	forwardingSettings := defaultDeviceForwardingSettings()
	if settings.forwardingSettings != nil {
		configured := *settings.forwardingSettings
		if configured.StateDirCloseWait <= 0 {
			configured.StateDirCloseWait = forwardingSettings.StateDirCloseWait
		}
		forwardingSettings = &configured
	}
	return &deviceLocalForwardingHost{
		secrets:         &deviceForwardSecrets{store: settings.forwardKeyStore},
		request:         request,
		deviceNetworkId: networkId,
		bridgeSettings:  bridgeSettings,
		settings:        forwardingSettings,
		log:             log,
		roles:           map[connect.Id]*deviceLocalForwarding{},
	}, nil
}

func (self *deviceLocalForwardingHost) setDirectoryWithLock(directory *deviceForwardDirectory) {
	self.directory = directory
	self.networks = &deviceForwardNetworks{rootedFiles: newRootedSdkForwardFileStore(directory.root, directory.ops, ".")}
}

func (self *deviceLocalForwardingHost) publishTunnelExclusions(prefixes []netip.Prefix) {
	self.stateLock.Lock()
	directory := self.directory
	self.stateLock.Unlock()
	if directory != nil {
		directory.avoid.Store(&prefixes)
	}
}

func (self *deviceLocalForwardingHost) releaseDirectory() {
	self.links.Wait()
	self.stateLock.Lock()
	directory := self.directory
	self.directory = nil
	self.stateLock.Unlock()
	if directory != nil {
		directory.finish()
	}
}

// The role of networkId, made with its keys and files where create, else nil for one with none.
func (self *deviceLocalForwardingHost) role(networkId connect.Id, create bool) (*deviceLocalForwarding, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, errDeviceBridgeClosed
	}
	if self.directory == nil {
		return nil, errDeviceForwardingDirectoryBusy
	}
	if role := self.roles[networkId]; role != nil || !create {
		return role, nil
	}
	directory := self.directory
	files := newRootedSdkForwardFileStore(directory.root, directory.ops, strings.ReplaceAll(networkId.String(), "-", ""))
	linkCtx, cancelLinks := context.WithCancel(self.owner.ctx)
	role := &deviceLocalForwarding{
		host:        self,
		networkId:   networkId,
		hosting:     networkId == self.deviceNetworkId,
		keys:        newDeviceForwardKeys(self.secrets, networkId),
		files:       files,
		settings:    self.settings,
		log:         self.log,
		linkCtx:     linkCtx,
		cancelLinks: cancelLinks,
	}
	role.sink = &deviceForwardSink{role: role}
	self.roles[networkId] = role
	return role, nil
}

// The posture store and bridge settings of networkId's role, its floor among them, restored at the device's start
// before the first packet: the sealed posture/ view where the root key reads Present, else a store failing every call,
// which a posture restores as pending, never legacy, so a key store that cannot answer never reopens a LAN (§5.9).
func (self *deviceLocalForwardingHost) postureStore(role *deviceLocalForwarding) (sidecardevice.PostureStore, *sidecardevice.BridgeSettings) {
	bridgeSettings := *self.bridgeSettings
	postureSettings := sidecardevice.DefaultPostureSettings()
	if self.bridgeSettings.PostureSettings != nil {
		copied := *self.bridgeSettings.PostureSettings
		postureSettings = &copied
	}
	postureSettings.Floor = role.keys.floor(deviceForwardFloorItem)
	bridgeSettings.PostureSettings = postureSettings
	// the role's links sign by its Forwarder and read their targets' bindings through F (device_sidecar_host.go)
	bridgeSettings.LinkSign = role.signWindowDelegation
	bridgeSettings.LinkTargetKey = role.targetBinding
	bridgeSettings.WaitingNameZones = role.waitingNameZones
	if err := role.openStore(false); err != nil {
		self.log.Infof("[forward]%s the forwarding store stays closed: %v\n", role.networkId, err)
		return &failedPostureStore{err: err}, &bridgeSettings
	}
	role.stateLock.Lock()
	defer role.stateLock.Unlock()
	postureSettings.Floor = role.keys.floor(role.floorItem)
	return &deviceForwardPrefixStore{store: role.sealed, prefix: role.forwarderStore.prefix + deviceForwardPosturePrefix}, &bridgeSettings
}

// Start with the restored posture when the directory is free. A contended device returns with a pending bridge, or
// as it was before where no forwarding was ever set up (device_sidecar_forward_plain.go), and starts waiting when its
// forwarding dependencies are ready. So does one whose directory does not open: no device is refused for it.
func (self *deviceLocalForwardingHost) restore(owner *deviceLocalBridgeOwner) error {
	self.owner = owner
	directory, incumbent, err := self.request.try(owner.ctx)
	if err != nil {
		if owner.ctx.Err() != nil {
			return err
		}
		self.log.Infof("[forward]the forwarding directory could not be opened\n")
		return self.restoreWithoutDirectory(owner)
	}
	if directory == nil {
		if prefixes := incumbent.avoid.Load(); prefixes != nil {
			owner.pendingTunnelExclusions = slices.Clone(*prefixes)
		}
		return self.restoreWithoutDirectory(owner)
	}
	self.stateLock.Lock()
	self.setDirectoryWithLock(directory)
	self.stateLock.Unlock()
	return self.restoreRoles(owner, false)
}

// The device client's network takes the primary while its original posture holds no bridge. Other listed
// networks restore as roles of their own.
func (self *deviceLocalForwardingHost) restoreRoles(owner *deviceLocalBridgeOwner, replacing bool) error {
	if err := owner.restore(); err != nil {
		return err
	}
	networks := self.networks
	owner.joinOrder = func() []connect.Id {
		networkIds, _ := networks.list()
		return networkIds
	}
	networkIds, err := networks.list()
	if err != nil {
		if replacing {
			return err
		}
		self.log.Infof("[forward]the forwarding networks do not list: %v\n", err)
		return nil
	}
	for _, networkId := range networkIds {
		role, err := self.role(networkId, true)
		if err != nil {
			return err
		}
		store, bridgeSettings := self.postureStore(role)
		if role.hosting {
			// the primary takes the sealed store only while it holds no bridge, which it then restores from it
			if owner.usePrimaryStore(store, bridgeSettings) {
				if err := owner.restore(); err != nil {
					return err
				}
			}
			continue
		}
		if err := owner.addRole(networkId, store, bridgeSettings); err != nil {
			return err
		}
	}
	return nil
}

// Starts the restored roles once the device is built, or queues a bounded wait for the directory.
func (self *deviceLocalForwardingHost) start(deps *deviceForwardingDeps) {
	self.stateLock.Lock()
	self.deps = deps
	if self.directory == nil {
		self.waitForDirectoryWithLock()
		self.stateLock.Unlock()
		return
	}
	self.stateLock.Unlock()
	self.startRoles(deps)
}

func (self *deviceLocalForwardingHost) waitForDirectoryWithLock() {
	if self.closed || self.directory != nil || self.waiting || self.deps == nil || self.deps.ctx.Err() != nil {
		return
	}
	if self.cancelReleaseWake != nil {
		self.cancelReleaseWake()
		self.cancelReleaseWake = nil
	}
	self.waiting = true
	self.work.Add(1)
	deps := self.deps
	go connect.HandleError(func() {
		defer self.work.Done()
		var incumbent *deviceForwardDirectory
		defer func() { self.finishDirectoryWait(incumbent) }()
		incumbent = self.openDirectory(deps)
	})
}

func (self *deviceLocalForwardingHost) finishDirectoryWait(incumbent *deviceForwardDirectory) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.waiting = false
	if incumbent == nil || self.closed || self.deps.ctx.Err() != nil {
		return
	}
	self.cancelReleaseWake = incumbent.watchRelease(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.waitForDirectoryWithLock()
	})
	if self.cancelReleaseWake == nil {
		self.waitForDirectoryWithLock()
	}
}

// A timed-out wait names the incumbent so release can wake this device without a live wait worker.
func (self *deviceLocalForwardingHost) openDirectory(deps *deviceForwardingDeps) *deviceForwardDirectory {
	directory, incumbent, err := self.request.wait(deps.ctx, self.settings.StateDirCloseWait)
	if err != nil {
		if errors.Is(err, errDeviceForwardDirectoryUnavailable) {
			self.log.Infof("[forward]the forwarding directory could not be opened\n")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return incumbent
		}
		return nil
	}
	self.stateLock.Lock()
	if self.closed || deps.ctx.Err() != nil {
		self.stateLock.Unlock()
		directory.finish()
		return nil
	}
	self.setDirectoryWithLock(directory)
	self.stateLock.Unlock()

	restored := self.owner.forwardingRestoreOwner()
	adopted := false
	defer func() {
		if !adopted {
			restored.close()
			self.stateLock.Lock()
			for _, role := range self.roles {
				role.cancelLinks()
			}
			clear(self.roles)
			self.stateLock.Unlock()
			self.owner.endPlainWait()
			self.releaseDirectory()
			if deps.statusChanged != nil && deps.ctx.Err() == nil {
				deps.statusChanged()
			}
		}
	}()
	if err := self.restoreRoles(restored, true); err != nil {
		self.log.Infof("[forward]the forwarding postures could not be restored\n")
		return nil
	}
	if err := self.owner.adoptForwardingRestore(restored, deps.tunnelAddress); err != nil {
		if errors.Is(err, errDeviceForwardingTunnelConflict) {
			self.log.Infof("[forward]the current tunnel address overlaps restored forwarding\n")
		}
		return nil
	}
	adopted = true
	self.startRoles(deps)
	if deps.statusChanged != nil && deps.ctx.Err() == nil {
		deps.statusChanged()
	}
	return nil
}

func (self *deviceLocalForwardingHost) startRoles(deps *deviceForwardingDeps) {
	roles := func() []*deviceLocalForwarding {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		roles := []*deviceLocalForwarding{}
		for _, role := range self.roles {
			roles = append(roles, role)
		}
		return roles
	}()
	for _, role := range roles {
		if deps.ctx.Err() != nil {
			return
		}
		if err := role.restartKept(deps); err != nil {
			self.log.Infof("[forward]%s no forwarder runs yet: %v\n", role.networkId, err)
		}
	}
	self.stateLock.Lock()
	self.ready = !self.closed && deps.ctx.Err() == nil
	self.stateLock.Unlock()
}

// A setup or witness is charged to this owner before it may touch any of the forwarding storage.
// After a timed-out wait a subsequent call starts a fresh bounded attempt.
func (self *deviceLocalForwardingHost) beginWork() error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.owner.ctx.Err() != nil {
		return errDeviceBridgeClosed
	}
	if !self.ready {
		self.waitForDirectoryWithLock()
		return errDeviceForwardingDirectoryBusy
	}
	self.work.Add(1)
	return nil
}

// The device client's id and ClientKey public key for networkId's keys and hand-off: set only in its own network.
func (self *deviceLocalForwardingHost) hostClientOf(networkId connect.Id) ([]byte, []byte) {
	if networkId != self.deviceNetworkId {
		return nil, nil
	}
	self.stateLock.Lock()
	deps := self.deps
	self.stateLock.Unlock()
	if deps == nil || deps.hostClient == nil {
		return nil, nil
	}
	return deps.hostClient()
}

// C0 (the file's comment).
func (self *deviceLocalForwardingHost) keys(networkId connect.Id) (*bridge.ForwardingKeys, error) {
	if err := self.beginWork(); err != nil {
		return nil, err
	}
	defer self.work.Done()
	role, err := self.role(networkId, true)
	if err != nil {
		return nil, err
	}
	set, err := role.keys.generate()
	if err != nil {
		return nil, err
	}
	hostClientId, hostClientPublicKey := self.hostClientOf(networkId)
	return set.publicKeys(hostClientId, hostClientPublicKey)
}

// C7 (the file's comment).
func (self *deviceLocalForwardingHost) handOff(handOff *bridge.ForwardingHandOff) error {
	if err := self.beginWork(); err != nil {
		return err
	}
	defer self.work.Done()
	if handOff == nil || handOff.GetPending() == nil {
		return fmt.Errorf("%w: no hand-off", errDeviceForwardHandOffRefused)
	}
	networkId, err := connect.IdFromBytes(handOff.GetPending().GetNetworkId())
	if err != nil {
		return fmt.Errorf("%w: no network", errDeviceForwardHandOffRefused)
	}
	role, err := self.role(networkId, false)
	if err != nil {
		return err
	}
	if role == nil {
		return fmt.Errorf("%w: no key set was generated for the network", errDeviceForwardHandOffRefused)
	}
	next, status := role.keys.loadSet(deviceForwardSlotNext)
	if status != deviceForwardSecretPresent {
		if status == deviceForwardSecretAbsent {
			return fmt.Errorf("%w: no key set waits for a hand-off", errDeviceForwardHandOffRefused)
		}
		return deviceForwardStatusErr(status)
	}
	hostClientId, hostClientPublicKey := self.hostClientOf(networkId)
	delegationId, err := checkDeviceForwardHandOff(handOff, next, hostClientId, hostClientPublicKey)
	if err != nil {
		return err
	}
	if err := sidecar.CheckForwarderNameZones(handOff.GetNameZones(), role.settings.Forwarder); err != nil {
		return fmt.Errorf("%w: %w", errDeviceForwardHandOffRefused, err)
	}
	if err := role.openStore(true); err != nil {
		return err
	}
	store, bridgeSettings := self.postureStore(role)
	if role.hosting {
		self.owner.usePrimaryStore(store, bridgeSettings)
	} else if err := self.owner.addRole(networkId, store, bridgeSettings); err != nil {
		return err
	}
	role.setupLock.Lock()
	defer role.setupLock.Unlock()
	stores, err := role.storesFor(handOff.GetPending())
	if err != nil {
		return err
	}
	if err := role.keys.setToken(handOff.GetForwardClientJwt()); err != nil {
		return err
	}
	if stores != nil {
		err = role.moveStore(stores, handOff)
	} else if err = role.anchorPosture(handOff.GetPending()); err == nil {
		err = role.writeSetup(handOff)
	}
	if err != nil {
		return err
	}
	if 0 < len(handOff.GetNameZones()) {
		// a sidecar role whose label table is not open yet, or an older one, names no zone: a network's label never
		// changes (§12.5), so the ones kept go on answering
		if err := role.takeNameZones(&DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: handOff.GetNameZones()}); err != nil {
			return err
		}
	}
	if err := role.keys.recordDelegation(handOff.GetKeySetId(), delegationId); err != nil {
		return err
	}
	if err := self.networks.add(networkId); err != nil {
		return err
	}
	self.stateLock.Lock()
	deps := self.deps
	self.stateLock.Unlock()
	return role.restart(deps)
}

// The app's witnessed pin and fork for networkId (§18.6's witness row), and the base it refused, nil for none.
func (self *deviceLocalForwardingHost) witness(networkId connect.Id, pin *bridge.AuthPin, fork bool, refused *bridge.AuthPin) error {
	if err := self.beginWork(); err != nil {
		return err
	}
	defer self.work.Done()
	role, err := self.role(networkId, false)
	if err != nil {
		return err
	}
	if role == nil {
		return errDeviceBridgeLegacy
	}
	return role.witness(pin, fork, refused)
}

// Every role's status, in the order the networks joined.
func (self *deviceLocalForwardingHost) status() []deviceForwardingStatus {
	self.stateLock.Lock()
	if !self.ready || self.closed {
		self.stateLock.Unlock()
		return nil
	}
	self.work.Add(1)
	defer self.work.Done()
	networks := self.networks
	roles := []*deviceLocalForwarding{}
	for _, role := range self.roles {
		roles = append(roles, role)
	}
	self.stateLock.Unlock()
	networkIds, _ := networks.list()
	slices.SortStableFunc(roles, func(a *deviceLocalForwarding, b *deviceLocalForwarding) int {
		return deviceForwardJoinIndex(networkIds, a.networkId) - deviceForwardJoinIndex(networkIds, b.networkId)
	})
	statuses := []deviceForwardingStatus{}
	for _, role := range roles {
		statuses = append(statuses, role.status())
	}
	return statuses
}

// Where networkId joined in networkIds, past every listed one when unlisted.
func deviceForwardJoinIndex(networkIds []connect.Id, networkId connect.Id) int {
	if index := slices.Index(networkIds, networkId); 0 <= index {
		return index
	}
	return len(networkIds)
}

// Stops every Forwarder; the postures keep what they hold. Waits for each Forwarder's goroutine and each wipe running.
func (self *deviceLocalForwardingHost) close() {
	self.stateLock.Lock()
	self.closed = true
	if self.cancelReleaseWake != nil {
		self.cancelReleaseWake()
		self.cancelReleaseWake = nil
	}
	self.stateLock.Unlock()
	self.work.Wait()
	roles := func() []*deviceLocalForwarding {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		roles := []*deviceLocalForwarding{}
		for _, role := range self.roles {
			roles = append(roles, role)
		}
		return roles
	}()
	for _, role := range roles {
		role.cancelLinks()
		role.stop()
	}
	self.wipes.Wait()
}

// The sidecar's own sign-out left networkId's posture legacy (4.2.6's wiped): its Forwarder stops and its keys, store,
// floor and listing go. On a goroutine of its own, since the Forwarder that applied the sign-out calls in from its own;
// close joins it.
func (self *deviceLocalForwardingHost) wipe(role *deviceLocalForwarding) {
	role.cancelLinks()
	self.wipes.Add(1)
	go func() {
		defer self.wipes.Done()
		// no zones written behind the wipe
		role.setupLock.Lock()
		defer role.setupLock.Unlock()
		role.stop()
		if err := role.keys.wipe(role.floorItems()); err != nil {
			self.log.Infof("[forward]%s the wipe left keys: %v\n", role.networkId, err)
		}
		if err := role.files.removeAll(); err != nil {
			self.log.Infof("[forward]%s the wipe left files: %v\n", role.networkId, err)
		}
		if err := self.networks.remove(role.networkId); err != nil {
			self.log.Infof("[forward]%s the wipe left the listing: %v\n", role.networkId, err)
		}
		if !role.hosting && self.owner != nil {
			self.owner.removeRole(role.networkId)
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.roles[role.networkId] == role {
			delete(self.roles, role.networkId)
		}
	}()
}

// One network's forwarding role (the file's comment).
type deviceLocalForwarding struct {
	host        *deviceLocalForwardingHost
	networkId   connect.Id
	hosting     bool
	keys        *deviceForwardKeys
	files       *sdkForwardFileStore
	sink        *deviceForwardSink
	settings    *deviceForwardingSettings
	log         connect.Logger
	linkCtx     context.Context
	cancelLinks context.CancelFunc

	// the zones held, read from the store as it opens and then as each hand-over brings them, nil for none
	// (device_sidecar_forward_names.go)
	heldNameZones atomic.Pointer[sidecar.BridgeNameZones]

	// one change of the kept hand-off at a time, held until the Forwarder runs on it: a hand-off, the start's and the
	// zones' changes; taken before stateLock and never by the Forwarder's goroutine
	setupLock sync.Mutex

	stateLock sync.Mutex
	// the sealed store and the Forwarder's view of it, nil until the root key reads Present; the view's prefix and
	// floorItem are those of the network's store the kept hand-off is anchored in (deviceForwardStoreNames)
	sealed         sidecardevice.PostureStore
	forwarderStore *deviceForwarderStore
	floorItem      string
	forwarder      *sidecar.Forwarder
	// the feed the Forwarder's readers stand on, a Community network's role's pages (device_sidecar_forward_community.go)
	community *sidecar.ForwarderCommunity
	client    *sidecar.ForwardingClient
	// the config head reader the Forwarder reads bases' heads through, the same on every leg, nil until start builds it
	heads sidecar.ConfigHeadReader
	// the hand-off the Forwarder runs on, without its token
	setup *bridge.ForwardingHandOff
	// ends the refresh, poll and promotion loops of the Forwarder running
	cancel context.CancelFunc
	loops  sync.WaitGroup
	// the posture's fork hold: F lapsed, or the app's sidecar role reported a fork
	lapsed      bool
	witnessFork bool
	// the lapse the role shows, set only once the posture holds it (markLapsed)
	lapseShown bool
	// a refresh of F is in flight, whose outcome decides a lapse meanwhile, not a follow's failure (clientLapsed)
	refreshing bool
	// F's token's exp, zero for none
	expiresAt time.Time
	// the newest head_alarm the Forwarder raised, nil before one
	headAlarm *deviceForwardHeadAlarm
	// what the loops of the Forwarder running read time from, real time before one runs, and the wake of the
	// device's status listeners, nil before one runs
	clock         sidecar.Clock
	statusChanged func()
	// has the refresh loop read the clock again at once (checkClock, device_sidecar_clock_check.go), holding one check
	clockChecked chan struct{}
	// a test's hooks (deviceForwardingDeps), nil for none
	testingBeforeLapseHold func()
	testingBeforeForkWrite func()
}

// Opens the sealed store over the root key: made where create and none is, else Present's only.
func (self *deviceLocalForwarding) openStore(create bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.sealed != nil {
		return nil
	}
	rootKey, err := self.keys.rootKey(create)
	if err != nil {
		return err
	}
	sealed, err := sidecardevice.NewSealedPostureStore(self.files, rootKey)
	if err != nil {
		return err
	}
	forwarderStore, err := newDeviceForwarderStore(self.files, sealed, rootKey)
	if err != nil {
		return err
	}
	stores, err := readDeviceForwardStoreNames(sealed)
	if err != nil {
		return err
	}
	prefix, floorItem := "", deviceForwardFloorItem
	if 0 < len(stores) {
		setup, err := readDeviceForwardSetup(sealed)
		if err != nil {
			return err
		}
		var ok bool
		if prefix, floorItem, ok = stores.of(setup.GetPending().GetGenesisSha256()); !ok {
			// closed, so the posture restores as pending: no store's records stand for another's
			return errors.New("the kept hand-off names a store the component never followed")
		}
	}
	self.sealed = sealed
	self.forwarderStore = forwarderStore.under(prefix)
	self.floorItem = floorItem
	self.heldNameZones.Store(self.keptNameZones(sealed))
	return nil
}

// The stores the role follows once it takes a hand-off with pending, the one it moves to among them; nil for one that
// stays in the store the role follows, and refused where the role may not leave that one (checkLeave). Under setupLock.
func (self *deviceLocalForwarding) storesFor(pending *bridge.Pending) (deviceForwardStoreNames, error) {
	self.stateLock.Lock()
	sealed := self.sealed
	self.stateLock.Unlock()
	stores, err := readDeviceForwardStoreNames(sealed)
	if err != nil {
		return nil, err
	}
	kept, err := readDeviceForwardSetup(sealed)
	if err != nil {
		if 0 < len(stores) {
			return nil, err
		}
		// one store alone, whose setup record the hand-off writes anew
		return nil, nil
	}
	keptSha256 := kept.GetPending().GetGenesisSha256()
	if kept == nil || bytes.Equal(keptSha256, pending.GetGenesisSha256()) {
		return nil, nil
	}
	if err := self.checkLeave(); err != nil {
		return nil, err
	}
	if len(stores) == 0 {
		if stores, err = stores.with(keptSha256); err != nil {
			return nil, err
		}
	}
	return stores.with(pending.GetGenesisSha256())
}

// Whether the role may leave the store it follows for another. It may leave one the network's own devices hold, which
// api's answers to this role's own client say, never the hand-off, and any store whose log it never held a state of,
// since nothing of that log is in force. A hosted network's one log keeps its anchor for good, so another there is a
// fork, refused once the component held a state of it, whatever holds the posture pending since: a lapsed client, a
// witness's fork or a store that did not verify. The floor says so where the posture shows no pin.
func (self *deviceLocalForwarding) checkLeave() error {
	self.stateLock.Lock()
	forwarderStore, floorItem := self.forwarderStore, self.floorItem
	self.stateLock.Unlock()
	local, err := sidecar.ForwarderStoreHeldLocally(forwarderStore)
	if err != nil || local {
		return err
	}
	n, _, err := self.keys.floor(floorItem).Load()
	if err != nil {
		return err
	}
	if n != 0 || self.host.owner.roleDecision(self.networkId).State.Enforcing() {
		return fmt.Errorf("%w: another anchor than the network's log has", errDeviceForwardHandOffRefused)
	}
	return nil
}

// Puts a posture past legacy on the Pending of a hand-off that stays in the store the role follows, before the hand-off
// is kept: one that restored with no anchor, its manifest lost, takes the anchor, without which it refuses every state,
// and one of an earlier enrollment the new id and key. Nothing changes in one that has them. A legacy posture is left to
// the Forwarder's start, which anchors it once the hand-off is kept, so a kill between leaves none pending with no
// Forwarder. A store that does not take the write refuses no hand-off, since the token must be kept. Under setupLock.
func (self *deviceLocalForwarding) anchorPosture(pending *bridge.Pending) error {
	if self.host.owner.roleDecision(self.networkId).State == sidecardevice.PostureLegacy {
		return nil
	}
	err := self.sink.SetPending(pending)
	if errors.Is(err, sidecardevice.ErrPostureRefused) {
		return fmt.Errorf("%w: %w", errDeviceForwardHandOffRefused, err)
	}
	if err != nil {
		self.log.Infof("[forward]%s the posture did not take the hand-off's anchor: %v\n", self.networkId, err)
	}
	return nil
}

// Moves the role to the store handOff is anchored in, one of stores: the running Forwarder stops, the posture of that
// store takes the Pending, and only then does the kept hand-off name it, so a kill anywhere leaves the store left in
// force or the new one pending, never a posture that opens. The new posture replaces the old on the send route with
// nothing between them, and the records of the store left stay for a return to it, under its own floor. The old
// Forwarder runs again where the move failed. Under setupLock.
func (self *deviceLocalForwarding) moveStore(stores deviceForwardStoreNames, handOff *bridge.ForwardingHandOff) (err error) {
	prefix, floorItem, ok := stores.of(handOff.GetPending().GetGenesisSha256())
	if !ok {
		return errors.New("the hand-off's store has no name")
	}
	self.stop()
	// the Forwarder may have put a first state in force since storesFor looked
	leaveErr := self.checkLeave()
	self.stateLock.Lock()
	sealed, left, leftFloorItem := self.sealed, self.forwarderStore, self.floorItem
	self.forwarderStore, self.floorItem = left.under(prefix), floorItem
	self.stateLock.Unlock()
	defer func() {
		if err == nil {
			return
		}
		self.stateLock.Lock()
		self.forwarderStore, self.floorItem = left, leftFloorItem
		self.stateLock.Unlock()
		self.host.stateLock.Lock()
		deps := self.host.deps
		self.host.stateLock.Unlock()
		if restartErr := self.restart(deps); restartErr != nil {
			self.log.Infof("[forward]%s no forwarder runs after a move that failed: %v\n", self.networkId, restartErr)
		}
	}()
	if leaveErr != nil {
		return leaveErr
	}
	data := slices.Concat(stores...)
	if err := sealed.Write(deviceForwardStoresName, func(writer io.Writer) error {
		_, err := writer.Write(data)
		return err
	}); err != nil {
		return err
	}
	store, bridgeSettings := self.host.postureStore(self)
	return self.host.owner.moveRole(self.networkId, store, bridgeSettings, func(bridge deviceBridgeOwned) error {
		if err := self.sink.setPendingOn(bridge, handOff.GetPending()); err != nil {
			return err
		}
		return self.writeSetup(handOff)
	})
}

// Every floor item the role's stores have in the key store; the first store's alone where the stores do not read.
func (self *deviceLocalForwarding) floorItems() []string {
	self.stateLock.Lock()
	sealed := self.sealed
	self.stateLock.Unlock()
	if sealed == nil {
		return deviceForwardStoreNames{}.floorItems()
	}
	stores, err := readDeviceForwardStoreNames(sealed)
	if err != nil {
		self.log.Infof("[forward]%s the stores do not list: %v\n", self.networkId, err)
	}
	return stores.floorItems()
}

// Keeps the hand-off without its token in the sealed store (4.2.2's setup record).
func (self *deviceLocalForwarding) writeSetup(handOff *bridge.ForwardingHandOff) error {
	stripped := proto.Clone(handOff).(*bridge.ForwardingHandOff)
	stripped.ForwardClientJwt = ""
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(stripped)
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	sealed := self.sealed
	self.stateLock.Unlock()
	if sealed == nil {
		return errors.New("the forwarding store is closed")
	}
	return sealed.Write(deviceForwardSetupName, func(writer io.Writer) error {
		_, err := writer.Write(data)
		return err
	})
}

// The hand-off the sealed store keeps, nil for none.
func (self *deviceLocalForwarding) readSetup() (*bridge.ForwardingHandOff, error) {
	self.stateLock.Lock()
	sealed := self.sealed
	self.stateLock.Unlock()
	if sealed == nil {
		return nil, errors.New("the forwarding store is closed")
	}
	return readDeviceForwardSetup(sealed)
}

// The hand-off sealed keeps, nil for none.
func readDeviceForwardSetup(sealed sidecardevice.PostureStore) (*bridge.ForwardingHandOff, error) {
	data, err := readDeviceForwardRecord(sealed, deviceForwardSetupName)
	if data == nil || err != nil {
		return nil, err
	}
	setup := &bridge.ForwardingHandOff{}
	if err := proto.Unmarshal(data, setup); err != nil {
		return nil, err
	}
	return setup, nil
}

// The stores sealed names, none while the role never left its first.
func readDeviceForwardStoreNames(sealed sidecardevice.PostureStore) (deviceForwardStoreNames, error) {
	data, err := readDeviceForwardRecord(sealed, deviceForwardStoresName)
	if data == nil || err != nil {
		return nil, err
	}
	return parseDeviceForwardStoreNames(data)
}

// One record of the network's own whole, nil for one never written.
func readDeviceForwardRecord(sealed sidecardevice.PostureStore, name string) ([]byte, error) {
	reader, err := sealed.Open(name)
	if errors.Is(err, sidecardevice.ErrPostureStoreAbsent) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data := bytes.NewBuffer([]byte{})
	if _, err := data.ReadFrom(reader); err != nil {
		return nil, err
	}
	// not nil for a record that is empty
	return slices.Concat([]byte{}, data.Bytes()), nil
}

// restart on the hand-off kept, for the device's start.
func (self *deviceLocalForwarding) restartKept(deps *deviceForwardingDeps) error {
	self.setupLock.Lock()
	defer self.setupLock.Unlock()
	return self.restart(deps)
}

// Stops the running Forwarder and its loops, then runs a new one on the kept hand-off and token over deps: what a
// hand-off and the device's start call, under setupLock. Nothing runs without a hand-off, a token and a client key set.
func (self *deviceLocalForwarding) restart(deps *deviceForwardingDeps) error {
	self.stop()
	if err := self.openStore(false); err != nil {
		return err
	}
	setup, err := self.readSetup()
	if err != nil {
		return err
	}
	if setup == nil {
		return errors.New("no hand-off is kept")
	}
	byJwt, err := self.keys.token()
	if err != nil {
		return err
	}
	if byJwt == "" {
		return errors.New("no forwarding client token is kept")
	}
	clientSet, err := self.keys.clientSet()
	if err != nil {
		return err
	}
	if clientSet == nil {
		return errors.New("no key set holds the forwarding client's key")
	}
	apiSettings, err := deviceForwardApiSettings(deps.apiUrl, deps.platformUrl)
	if err != nil {
		return err
	}
	client, err := sidecar.NewForwardingClient(&sidecar.ForwardingClientArgs{
		Settings:      apiSettings,
		Transport:     deps.transport,
		ByJwt:         byJwt,
		ClientKeySeed: clientSet.clientSeed,
		Clock:         deps.clock,
	})
	if err != nil {
		return err
	}
	sidecarId, err := sidecar.IdFromBytes(setup.GetPending().GetSidecarId())
	if err != nil {
		return err
	}
	configRepoId, err := sidecar.IdFromBytes(setup.GetConfigRepoId())
	if err != nil {
		return err
	}
	configGroupId, err := sidecar.IdFromBytes(setup.GetConfigGroupId())
	if err != nil {
		return err
	}
	clock := deps.clockOrReal()
	expiresAt := deviceForwardTokenExpiry(byJwt)
	lapsed := !expiresAt.IsZero() && !clock.Now().Before(expiresAt)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.setup = setup
		self.client = client
		self.expiresAt = expiresAt
		self.lapsed = lapsed
		// a new run shows a lapse only once its own posture holds it; a hold an earlier lapse left stays until a witness
		// clears it, being the one a witness's fork shares
		self.lapseShown = false
		self.refreshing = false
		self.clock = clock
		self.statusChanged = deps.statusChanged
		self.clockChecked = make(chan struct{}, 1)
		self.testingBeforeLapseHold = deps.testingBeforeLapseHold
		self.testingBeforeForkWrite = deps.testingBeforeForkWrite
	}()
	if lapsed {
		// a token past its exp at start: pending until a new hand-off (forward_client_lapsed)
		self.log.Infof("[forward]%s the forwarding client lapsed\n", self.networkId)
		self.markLapsed()
	}
	forwarderSettings := self.settings.Forwarder
	if forwarderSettings == nil {
		forwarderSettings = sidecar.DefaultForwarderSettings(deviceForwarderHostClass())
	}
	// the head reader opens the head with the generations the Forwarder keeps, so it reaches the Forwarder once built
	running := &atomic.Pointer[sidecar.Forwarder]{}
	heads, err := deviceForwardConfigHeads(self, client, sidecarId, configRepoId, forwarderSettings, running)
	if err != nil {
		return err
	}
	// api's, gkm's and evs's readers where api serves the log, and on a Community network the pages its sidecar role
	// hands (device_sidecar_forward_community.go)
	readers, err := deviceForwardCommunityReaders(self, setup, client, heads, sidecarId, configRepoId, forwarderSettings, running, deps.clock)
	if err != nil {
		return err
	}
	// setupLock is held until the Forwarder is the role's, so no hand-over of zones falls between their read and it
	args := &sidecar.ForwarderArgs{
		NetworkId:     sidecar.Id(self.networkId),
		SidecarId:     sidecarId,
		Pending:       setup.GetPending(),
		ConfigRepoId:  configRepoId,
		ConfigGroupId: configGroupId,
		Projection:    readers.projection,
		Heads:         readers.heads,
		Gkm:           readers.gkm,
		Community:     readers.community,
		Binding:       client.Binding,
		ClientLapsed:  self.clientLapsed,
		Compiled:      func(status sidecar.ForwarderStatus) { self.promoteBy(status) },
		Store:         self.forwarderStore,
		Keys:          self.keys,
		Sink:          self.sink,
		NameZones:     self.heldNameZones.Load(),
		Emit: func(event sidecar.SidecarEvent) {
			self.forwarderEvent(event, deps.statusChanged)
		},
		Clock:    deps.clock,
		Settings: forwarderSettings,
	}
	if deps.testingForwarderArgs != nil {
		deps.testingForwarderArgs(args)
	}
	forwarder, err := sidecar.NewForwarder(deps.ctx, args)
	if err != nil {
		return err
	}
	running.Store(forwarder)
	ctx, cancel := context.WithCancel(deps.ctx)
	self.stateLock.Lock()
	self.forwarder = forwarder
	self.community = readers.community
	self.heads = readers.heads
	self.cancel = cancel
	self.stateLock.Unlock()
	self.loops.Add(3)
	go self.runRefresh(ctx)
	go self.runPoll(ctx)
	go self.runPromotion(ctx)
	// a desktop's cap on the role's wall-clock waits, the bridges' own interval; none on a phone, which adds no periodic
	// wakeup and is checked at each wake (device_sidecar_clock_check.go)
	if interval := self.host.bridgeSettings.ClockCheckInterval; 0 < interval {
		self.loops.Add(1)
		go self.runClockCap(ctx, interval)
	}
	return nil
}

// Stops the Forwarder and its loops, waiting for each. The posture keeps what it holds.
func (self *deviceLocalForwarding) stop() {
	forwarder, cancel := func() (*sidecar.Forwarder, context.CancelFunc) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		forwarder, cancel := self.forwarder, self.cancel
		self.forwarder, self.community, self.cancel = nil, nil, nil
		return forwarder, cancel
	}()
	if cancel != nil {
		cancel()
	}
	self.loops.Wait()
	if forwarder != nil {
		forwarder.Close()
	}
}

// Has networkId's Forwarder read the binding of the peer sidecarId again, once the network's bridge refused what a client
// the peer has replaced would explain (sidecar.Forwarder.ReadBindingAgain); nothing while none runs. Called inside a
// contract's first flow and on the links' own goroutine, so it never blocks: the two locks it takes, one after the other,
// are held across no call into a bridge.
func (self *deviceLocalForwardingHost) readBindingAgain(networkId connect.Id, sidecarId connect.Id) {
	role, deps := func() (*deviceLocalForwarding, *deviceForwardingDeps) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.roles[networkId], self.deps
	}()
	if role == nil {
		return
	}
	forwarder := role.currentForwarder()
	if forwarder == nil {
		return
	}
	forwarder.ReadBindingAgain(sidecar.Id(sidecarId))
	if deps != nil && deps.testingReadBindingAgain != nil {
		deps.testingReadBindingAgain(networkId, sidecarId)
	}
}

// The Forwarder running, nil for none.
func (self *deviceLocalForwarding) currentForwarder() *sidecar.Forwarder {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.forwarder
}

// Whether F lapsed: its token past its exp, by the clock alone. The role's links and its signer read it, so they
// refuse from the exp on, before any posture's hold (device_sidecar_host.go). Changes nothing, so it is safe under the
// bridge's calls.
func (self *deviceLocalForwarding) lapsedNow() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lapsed || (!self.expiresAt.IsZero() && !self.clockWithLock().Now().Before(self.expiresAt))
}

// The Forwarder's ClientLapsed, on its goroutine at a failed follow: whether F lapsed, past its exp with no refresh in
// flight, the posture taking the lapse's hold first (markLapsed), so the forward_client_lapsed a true answer raises
// never reports a lapse the posture does not hold. A refresh in flight decides by its outcome, so one api took after
// the exp this device's clock reads does not lapse the role.
func (self *deviceLocalForwarding) clientLapsed() bool {
	lapsed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.lapsed {
			return true
		}
		if self.refreshing {
			return false
		}
		return !self.expiresAt.IsZero() && !self.clockWithLock().Now().Before(self.expiresAt)
	}()
	return lapsed && self.markLapsed()
}

// The role's clock, real time before a Forwarder runs.
func (self *deviceLocalForwarding) clockWithLock() sidecar.Clock {
	if self.clock == nil {
		return sidecar.RealClock{}
	}
	return self.clock
}

// The role's clock, read under its lock.
func (self *deviceLocalForwarding) currentClock() sidecar.Clock {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.clockWithLock()
}

// The app's witnessed pin and fork, to the Forwarder, and then the base it refused, whose state goes while the fork
// holds it.
func (self *deviceLocalForwarding) witness(pin *bridge.AuthPin, fork bool, refused *bridge.AuthPin) error {
	forwarder := self.currentForwarder()
	if forwarder == nil {
		return errors.New("no forwarder runs for the network")
	}
	if err := forwarder.Witness(pin, fork); err != nil || refused == nil {
		return err
	}
	return forwarder.WitnessRefused(refused)
}

// F's refresh by its own proofs at its window's point, the new token kept before it is presented (the file's comment).
// The point is the wall clock's, so a check of the clock (device_sidecar_clock_check.go) arms the wait for it anew from
// now, refreshing at once past it; a retry's wait is relative, and a check leaves it as it is. A refresh that fails
// past F's exp lapses the role (markLapsed); while one is in flight a failed follow leaves the lapse to its outcome.
func (self *deviceLocalForwarding) runRefresh(ctx context.Context) {
	defer self.loops.Done()
	setRefreshing := func(refreshing bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.refreshing = refreshing
	}
	retryCount := 0
	for {
		self.stateLock.Lock()
		client, clock, clockChecked := self.client, self.clockWithLock(), self.clockChecked
		self.stateLock.Unlock()
		byJwt, err := self.keys.token()
		wait := self.settings.RefreshRetryMaxTimeout
		if err == nil && byJwt != "" {
			if at, ok := deviceForwardRefreshAt(byJwt, self.settings); ok {
				wait = at.Sub(clock.Now())
			}
		}
		if 0 < retryCount {
			wait = deviceForwardBackoff(self.settings.RefreshRetryMinTimeout, self.settings.RefreshRetryMaxTimeout, retryCount)
			// a retry's wait is relative: no check cuts it short, a nil channel never being ready
			clockChecked = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-clockChecked:
			// the next turn arms the wait for the point anew from the clock's now
			continue
		case <-clock.After(max(wait, 0)):
		}
		if client == nil {
			retryCount += 1
			continue
		}
		setRefreshing(true)
		refreshCtx, cancelRefresh := ctx, context.CancelFunc(func() {})
		if 0 < self.settings.RefreshTimeout {
			refreshCtx, cancelRefresh = context.WithTimeout(ctx, self.settings.RefreshTimeout)
		}
		newJwt, err := client.Refresh(refreshCtx)
		cancelRefresh()
		if err != nil {
			setRefreshing(false)
			if ctx.Err() != nil {
				return
			}
			retryCount += 1
			self.log.Infof("[forward]%s the forwarding client's refresh failed: %v\n", self.networkId, err)
			if self.lapsedNow() {
				self.markLapsed()
			}
			continue
		}
		if err := self.keys.setToken(newJwt); err != nil {
			setRefreshing(false)
			// not kept, so not presented (D-CORE-8's order)
			retryCount += 1
			continue
		}
		client.SetByJwt(newJwt)
		retryCount = 0
		// the new exp with the refresh's end, so a follow failing meanwhile meets the old exp only while the refresh
		// is in flight
		self.stateLock.Lock()
		self.expiresAt = deviceForwardTokenExpiry(newJwt)
		self.refreshing = false
		self.stateLock.Unlock()
	}
}

// F lapsed (4.2.6's lapsed). The lapse is kept first, so every write of the fork hold from then on holds it
// (applyFork); then the posture is put on the hold, and only once its decision holds the lapse does the role show it
// and tell the status listeners, so no status, and no forward_client_lapsed raised on it (clientLapsed), reports a lapse
// while the posture still serves the state it held. A posture with no anchor, legacy, holds it already, since SetPending
// takes the hold with the anchor. One whose store refused the hold shows nothing yet, and the next failed refresh or
// follow puts the hold on again. Answers whether the posture holds the lapse.
func (self *deviceLocalForwarding) markLapsed() bool {
	beforeHold, statusChanged := func() (func(), func()) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.lapsed = true
		return self.testingBeforeLapseHold, self.statusChanged
	}()
	if beforeHold != nil {
		beforeHold()
	}
	held := func() bool {
		if self.host == nil || self.host.owner == nil {
			return true
		}
		decision := self.host.owner.roleDecision(self.networkId)
		return decision.State == sidecardevice.PostureLegacy || decision.Fork
	}
	if !held() {
		err := self.sink.applyFork()
		if !held() {
			self.log.Infof("[forward]%s the posture did not take the lapse's hold: %v\n", self.networkId, err)
			return false
		}
	}
	shown := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		shown := self.lapseShown
		self.lapseShown = true
		return shown
	}()
	if !shown && statusChanged != nil {
		statusChanged()
	}
	return true
}

// §6.8's long-poll on F: each team hint's position, and a resync or a gap as a hint naming none, to the Forwarder.
func (self *deviceLocalForwarding) runPoll(ctx context.Context) {
	defer self.loops.Done()
	var cursor []byte
	var lastSeq uint64
	retryCount := 0
	for ctx.Err() == nil {
		self.stateLock.Lock()
		client, forwarder := self.client, self.forwarder
		self.stateLock.Unlock()
		if client == nil || forwarder == nil {
			return
		}
		pollCtx, cancel := context.WithTimeout(ctx, self.settings.PollTimeout)
		response, err := client.SyncPoll(pollCtx, cursor)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			retryCount += 1
			select {
			case <-ctx.Done():
				return
			case <-self.currentClock().After(deviceForwardBackoff(self.settings.PollRetryMinTimeout, self.settings.PollRetryMaxTimeout, retryCount)):
			}
			continue
		}
		retryCount = 0
		if 0 < len(response.GetCursor()) {
			cursor = response.GetCursor()
		}
		if reset := response.GetReset_(); reset != nil {
			forwarder.ReceiveHint(0)
			for _, version := range reset.GetVersions() {
				if version.GetTopic() == sidecar.PushTopicTeam {
					forwarder.ReceiveHint(version.GetVersion())
				}
			}
		}
		for _, hint := range response.GetHints() {
			if lastSeq != 0 && hint.GetSeq() != lastSeq+1 {
				// hints were lost: follow whatever they named
				forwarder.ReceiveHint(0)
			}
			lastSeq = hint.GetSeq()
			if hint.GetTopic() == sidecar.PushTopicTeam {
				forwarder.ReceiveHint(hint.GetVersion())
			}
		}
	}
}

// Looks for C8 as the role starts and each PromotionCheckInterval, for a posture that moved with no compile. A compile's
// own promotion comes with the compile (ForwarderArgs.Compiled).
func (self *deviceLocalForwarding) runPromotion(ctx context.Context) {
	defer self.loops.Done()
	for {
		self.checkPromotion()
		select {
		case <-ctx.Done():
			return
		case <-self.currentClock().After(self.settings.PromotionCheckInterval):
		}
	}
}

// checkPromotion on what the Forwarder shows now.
func (self *deviceLocalForwarding) checkPromotion() bool {
	forwarder := self.currentForwarder()
	return forwarder != nil && self.promoteBy(forwarder.Status())
}

// C8: next becomes current once the posture's state in force is the Forwarder's compile at or past delegation_at and
// shows the hand-off's Delegation live for this sidecar. Answers whether it promoted.
func (self *deviceLocalForwarding) promoteBy(status sidecar.ForwarderStatus) bool {
	self.stateLock.Lock()
	setup := self.setup
	self.stateLock.Unlock()
	if setup == nil {
		return false
	}
	delegationId, err := sidecar.DelegationId(setup.GetSignedDelegation())
	if err != nil {
		return false
	}
	decision := status.Decision
	switch {
	case !bytes.Equal(status.ForwardDelegationId, delegationId[:]),
		status.CompiledPin.GetVersion() < setup.GetDelegationAt().GetVersion(),
		decision.State != sidecar.BridgeSinkEnforcing,
		decision.StatePin.GetVersion() != status.CompiledPin.GetVersion():
		return false
	}
	promoted, err := self.keys.promote(delegationId[:])
	if err != nil {
		self.log.Infof("[forward]%s the key set's promotion failed: %v\n", self.networkId, err)
		return false
	}
	if promoted {
		self.log.Infof("[forward]%s the handed-off key set is current\n", self.networkId)
	}
	return promoted
}

// What the role shows. The Forwarder's alarms are read before the lapse shown, and the lapse before the posture, so a
// status carrying forward_client_lapsed shows the lapse, and one showing the lapse finds the posture holding it
// (markLapsed).
func (self *deviceLocalForwarding) status() deviceForwardingStatus {
	forwarder := self.currentForwarder()
	var forwarderStatus sidecar.ForwarderStatus
	if forwarder != nil {
		forwarderStatus = forwarder.Status()
	}
	self.stateLock.Lock()
	lapsed, expiresAt, headAlarm := self.lapseShown, self.expiresAt, self.headAlarm
	self.stateLock.Unlock()
	status := deviceForwardingStatus{
		NetworkId:              self.networkId,
		Hosting:                self.hosting,
		Lapsed:                 lapsed,
		ForwardClientExpiresAt: expiresAt,
		KeySet:                 deviceForwardKeySetNone,
	}
	if headAlarm != nil {
		status.HeadAlarm = *headAlarm
	}
	if self.host != nil && self.host.owner != nil {
		status.Posture = self.host.owner.roleDecision(self.networkId).State
	}
	if next, nextStatus := self.keys.loadSet(deviceForwardSlotNext); nextStatus == deviceForwardSecretPresent {
		status.KeySet = deviceForwardKeySetGenerated
		if next.delegationId != nil {
			status.KeySet = deviceForwardKeySetDelegated
		}
	}
	if current, currentStatus := self.keys.loadSet(deviceForwardSlotCurrent); currentStatus == deviceForwardSecretPresent && current.delegationId != nil && status.KeySet == deviceForwardKeySetNone {
		status.KeySet = deviceForwardKeySetActive
	}
	if forwarder != nil {
		status.TipN = forwarderStatus.Tip.GetVersion()
		status.CompiledN = forwarderStatus.CompiledPin.GetVersion()
		status.CompileCount = forwarderStatus.CompileCount
		status.CompileErrorCount = forwarderStatus.CompileErrorCount
		status.CompileRefusedCount = forwarderStatus.CompileRefusedCount
		for _, alarm := range forwarderStatus.Alarms {
			status.Alarms = append(status.Alarms, string(alarm.Reason))
		}
	}
	return status
}

// The Forwarder's events (sidecar.ForwarderArgs.Emit), on its goroutine, never blocking: a head_alarm is kept as the
// newest, and each alarm tells the status listeners through statusChanged, nil for none.
func (self *deviceLocalForwarding) forwarderEvent(event sidecar.SidecarEvent, statusChanged func()) {
	switch event.Kind {
	case sidecar.SidecarEventHeadAlarm:
		headAlarm := &deviceForwardHeadAlarm{Kind: string(event.HeadAlarm), At: self.currentClock().Now()}
		for i, into := range []*uint64{&headAlarm.N, &headAlarm.OtherN} {
			pin := &bridge.AuthPin{}
			if proto.Unmarshal(event.Evidence[i], pin) == nil {
				*into = pin.GetVersion()
			}
		}
		self.stateLock.Lock()
		self.headAlarm = headAlarm
		self.stateLock.Unlock()
	case sidecar.SidecarEventBridgeAlarm:
	default:
		return
	}
	if statusChanged != nil {
		statusChanged()
	}
}

// The network's posture as the Forwarder's sink (sidecar.ForwarderSink), through the owner's role for the network:
// the device client's network's is the primary, every other network's its own.
type deviceForwardSink struct {
	role   *deviceLocalForwarding
	raises deviceForwardRaises
}

// The overdue raise a sink last reported, by the waiting entry it named and its age: a later read of the posture finds
// the same raise among its alarms until another call replaces them, and the Forwarder raises bridge_alarm once a
// raise (QD-696's once a point). Safe for concurrent use.
type deviceForwardRaises struct {
	stateLock sync.Mutex
	raised    bool
	n         uint64
	age       time.Duration
}

// Leaves sink's Overdue marked raised only for a raise in decision not reported before.
func (self *deviceForwardRaises) once(decision sidecardevice.PostureDecision, sink *sidecar.BridgeSinkDecision) {
	if sink.Overdue == nil || !sink.Overdue.Raised {
		return
	}
	raise, _ := deviceForwardOverdueRaise(decision)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.raised && raise.N == self.n && raise.Age == self.age {
		sink.Overdue.Raised = false
		return
	}
	self.raised, self.n, self.age = true, raise.N, raise.Age
}

var _ sidecar.ForwarderSink = (*deviceForwardSink)(nil)

// Only the primary VPN host can witness a private app connection.
// A generic forwarding role, a wrapper or an older reader cannot opt in.
func (self *deviceForwardSink) SupportsDedicatedHarness() bool {
	if self == nil || self.role == nil || !self.role.hosting || self.role.host == nil || self.role.host.owner == nil || self.role.host.owner.networkId != self.role.networkId {
		return false
	}
	allowed := false
	err := self.onRole(false, func(role deviceBridgeOwned) error {
		current, ok := role.(*sidecardevice.Bridge)
		allowed = ok && current.SupportsDedicatedHarness()
		return nil
	})
	return err == nil && allowed
}

// The owner's role call for the network.
func (self *deviceForwardSink) onRole(build bool, call func(bridge deviceBridgeOwned) error) error {
	owner := self.role.host.owner
	if owner == nil {
		return errDeviceBridgeClosed
	}
	return owner.onRole(self.role.networkId, build, call)
}

// legacy -> pending, building the role's bridge, which takes the fork hold where one stands (a lapsed F) in the same
// call, so no decision shows the anchor without the hold.
func (self *deviceForwardSink) SetPending(pending *bridge.Pending) error {
	return self.onRole(true, func(bridge deviceBridgeOwned) error {
		return self.setPendingOn(bridge, pending)
	})
}

// SetPending on the role's bridge, or on the one it moves to (moveStore).
func (self *deviceForwardSink) setPendingOn(bridge deviceBridgeOwned, pending *bridge.Pending) error {
	if err := bridge.SetPending(pending); err != nil {
		return err
	}
	if !self.role.forkHold() {
		return nil
	}
	return bridge.SetFork(true)
}

// A compiled state with its log run. The Forwarder's status shows the compile only after this, so a promotion is looked
// for once it does (ForwarderArgs.Compiled), never here.
func (self *deviceForwardSink) SetState(state *bridge.BridgeState, log *sidecar.BridgeStateLog) error {
	return self.onRole(false, func(bridge deviceBridgeOwned) error {
		return bridge.SetState(state, devicePostureLogOf(log))
	})
}

// The entries after the posture's pin; the sidecar's own sign-out among them, which moves a posture past legacy back to
// legacy, wipes the role. A posture legacy before the call wipes nothing, so a role whose anchor did not take keeps its
// keys.
func (self *deviceForwardSink) ApplyDeltas(log *sidecar.BridgeStateLog) error {
	owner := self.role.host.owner
	before := owner.roleDecision(self.role.networkId).State
	err := self.onRole(false, func(bridge deviceBridgeOwned) error {
		return bridge.ApplyDeltas(devicePostureLogOf(log))
	})
	if before != sidecardevice.PostureLegacy && owner.roleDecision(self.role.networkId).State == sidecardevice.PostureLegacy {
		self.role.host.wipe(self.role)
	}
	return err
}

// The app's sidecar role found a fork, or cleared it: held with a lapse.
func (self *deviceForwardSink) SetFork(fork bool) error {
	self.role.stateLock.Lock()
	self.role.witnessFork = fork
	self.role.stateLock.Unlock()
	return self.applyFork()
}

// The app's sidecar role refused the base at from.
func (self *deviceForwardSink) DropState(from uint64) error {
	return self.onRole(false, func(bridge deviceBridgeOwned) error {
		return bridge.DropState(from)
	})
}

// Puts the fork hold on the posture: a witness's fork or a lapsed F. The hold is read inside the owner's call, under the
// lock that orders every write to the posture, so of two calls at once, a witness clearing its fork while F lapses,
// the later write carries both changes, and a hold read before a change is never written after it.
func (self *deviceForwardSink) applyFork() error {
	return self.onRole(false, func(bridge deviceBridgeOwned) error {
		hold := self.role.forkHold()
		self.role.stateLock.Lock()
		beforeWrite := self.role.testingBeforeForkWrite
		self.role.stateLock.Unlock()
		if beforeWrite != nil {
			beforeWrite()
		}
		return bridge.SetFork(hold)
	})
}

// The fork hold: the app's sidecar role reported a fork, or F lapsed.
func (self *deviceLocalForwarding) forkHold() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.witnessFork || self.lapsed
}

// The posture's decision at the clock's now, as the Forwarder reads it at each alarm time (DESIGN-DETAILS 4.2.5): the
// role's adopted decision carries the Overdue of its last adoption, so a read of it raised no narrowing_overdue. An
// overdue raise is reported raised once.
func (self *deviceForwardSink) Decision() sidecar.BridgeSinkDecision {
	owner := self.role.host.owner
	if owner == nil {
		return sidecar.BridgeSinkDecision{State: sidecar.BridgeSinkLegacy}
	}
	timeout := sidecardevice.DefaultPostureSettings().NarrowingOverdueTimeout
	if settings := self.role.host.bridgeSettings; settings != nil && settings.PostureSettings != nil {
		timeout = settings.PostureSettings.NarrowingOverdueTimeout
	}
	decision := owner.roleDecisionNow(self.role.networkId)
	sink := deviceForwardSinkDecisionOf(decision, timeout)
	self.raises.once(decision, &sink)
	return sink
}

// The posture's overdue raise among its alarms: the waiting entry it named and its age at the raise.
func deviceForwardOverdueRaise(decision sidecardevice.PostureDecision) (sidecardevice.PostureAlarm, bool) {
	for _, alarm := range slices.Backward(decision.Alarms) {
		if alarm.Kind == sidecardevice.PostureAlarmCompileOverdue {
			return alarm, true
		}
	}
	return sidecardevice.PostureAlarm{}, false
}

// The root's log run as device.PostureLog, which never links the root's type.
func devicePostureLogOf(log *sidecar.BridgeStateLog) *sidecardevice.PostureLog {
	if log == nil {
		return nil
	}
	return &sidecardevice.PostureLog{Entries: log.Entries, OpenRows: log.OpenRows}
}

// A posture's decision as the Forwarder reads it: legacy, pending (a fork, a full overlay or no state among it) or
// enforcing; the pins; the waiting count and the next time an alarm is due.
func deviceForwardSinkDecisionOf(decision sidecardevice.PostureDecision, overdueTimeout time.Duration) sidecar.BridgeSinkDecision {
	sink := sidecar.BridgeSinkDecision{
		Pin:           decision.Pin,
		Fork:          decision.Fork,
		CompileWanted: decision.CompileWanted,
		WaitingCount:  len(decision.Waiting),
	}
	switch {
	case decision.State == sidecardevice.PostureLegacy:
		sink.State = sidecar.BridgeSinkLegacy
	case decision.State.Enforcing() && !decision.Fork && decision.OverlayFullThroughN == 0:
		sink.State = sidecar.BridgeSinkEnforcing
	default:
		sink.State = sidecar.BridgeSinkPending
	}
	if decision.BridgeState != nil {
		sink.StatePin = decision.BridgeState.GetAuth()
	}
	if overdue := decision.Overdue; overdue != nil {
		raised := slices.ContainsFunc(decision.Alarms, func(alarm sidecardevice.PostureAlarm) bool {
			return alarm.Kind == sidecardevice.PostureAlarmCompileOverdue
		})
		sink.Overdue = &sidecar.BridgeSinkOverdue{N: overdue.N, Age: overdue.Age, Raised: raised}
		sink.NextAlarmAt = overdue.NextAlarmAt
	} else if 0 < len(decision.Waiting) && 0 < overdueTimeout {
		oldest := decision.Waiting[0].FirstSeen
		for _, waiting := range decision.Waiting {
			if waiting.FirstSeen.Before(oldest) {
				oldest = waiting.FirstSeen
			}
		}
		sink.NextAlarmAt = oldest.Add(overdueTimeout)
	}
	return sink
}

// A jwt's exp, read without verifying it, zero for one that does not read.
func deviceForwardTokenExpiry(byJwt string) time.Time {
	_, expiresAt, ok := deviceForwardTokenTimes(byJwt)
	if !ok {
		return time.Time{}
	}
	return expiresAt
}

// A jwt's iat and exp, read without verifying them: /auth/refresh is what checks a token.
func deviceForwardTokenTimes(byJwt string) (time.Time, time.Time, bool) {
	parts := strings.Split(byJwt, ".")
	if len(parts) != 3 {
		return time.Time{}, time.Time{}, false
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	claims := struct {
		Iat float64 `json:"iat"`
		Exp float64 `json:"exp"`
	}{}
	if err := json.Unmarshal(claimsBytes, &claims); err != nil || claims.Exp <= 0 || claims.Exp <= claims.Iat || math.MaxInt32 < claims.Exp {
		return time.Time{}, time.Time{}, false
	}
	return time.Unix(int64(claims.Iat), 0), time.Unix(int64(claims.Exp), 0), true
}

// When F refreshes: iat plus its lifetime times a point in [RefreshWindowStart, RefreshWindowEnd) drawn by the token's
// hash (the file's comment).
func deviceForwardRefreshAt(byJwt string, settings *deviceForwardingSettings) (time.Time, bool) {
	issuedAt, expiresAt, ok := deviceForwardTokenTimes(byJwt)
	if !ok {
		return time.Time{}, false
	}
	digest := sha256.Sum256([]byte(byJwt))
	draw := float64(binary.BigEndian.Uint64(digest[:8])) / float64(math.MaxUint64)
	fraction := settings.RefreshWindowStart + (settings.RefreshWindowEnd-settings.RefreshWindowStart)*draw
	lifetime := expiresAt.Sub(issuedAt)
	return issuedAt.Add(time.Duration(float64(lifetime) * fraction)), true
}

// min doubled count-1 times, at most max.
func deviceForwardBackoff(minTimeout time.Duration, maxTimeout time.Duration, count int) time.Duration {
	timeout := minTimeout
	for i := 1; i < count && timeout < maxTimeout; i += 1 {
		timeout *= 2
	}
	return min(timeout, maxTimeout)
}

// The labels the sidecar's services answer under beside api's (sidecar's host list, SidecarHostListV1, which the
// tunnel's leg does not link): a format value TestForwardUrlsMatchTheHostList holds equal on the host legs.
var deviceForwardServiceLabels = struct {
	api, auth, evs, gkm, sockets, dns string
}{api: "api", auth: "auth", evs: "evs", gkm: "gkm", sockets: "sockets", dns: "dns"}

// A forwarding client's settings: the network space's api and platform urls, and the services' urls beside api's.
func deviceForwardApiSettings(apiUrl string, platformUrl string) (*sidecar.SidecarSettings, error) {
	settings := sidecar.DefaultSidecarSettings()
	settings.ApiUrl = apiUrl
	settings.PlatformUrl = platformUrl
	labels := deviceForwardServiceLabels
	for _, service := range []struct {
		label string
		into  *string
	}{
		{labels.auth, &settings.AuthUrl},
		{labels.evs, &settings.EvsUrl},
		{labels.gkm, &settings.GkmUrl},
		{labels.sockets, &settings.SocketsUrl},
		{labels.dns, &settings.DnsUrl},
	} {
		serviceUrl, err := sidecarServiceUrlOf(apiUrl, labels.api, service.label)
		if err != nil {
			return nil, err
		}
		*service.into = serviceUrl
	}
	return settings, nil
}

// apiUrl with its first label's apiLabel swapped for serviceLabel, an env's "<env>-" prefix, the port and the path
// kept. An api url whose first label is not apiLabel, alone or after a prefix, refuses.
func sidecarServiceUrlOf(apiUrl string, apiLabel string, serviceLabel string) (string, error) {
	parsed, err := url.Parse(apiUrl)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return "", errors.New("the network space's api url is not an https url")
	}
	first, rest, ok := strings.Cut(parsed.Hostname(), ".")
	if !ok || rest == "" {
		return "", errors.New("the network space's api url has no host to put the sidecar's services under")
	}
	var label string
	switch {
	case first == apiLabel:
		label = serviceLabel
	case strings.HasSuffix(first, "-"+apiLabel):
		label = strings.TrimSuffix(first, apiLabel) + serviceLabel
	default:
		return "", fmt.Errorf("the network space's api host does not start with %s", apiLabel)
	}
	host := label + "." + rest
	if port := parsed.Port(); port != "" {
		host = net.JoinHostPort(host, port)
	}
	serviceUrl := &url.URL{Scheme: parsed.Scheme, Host: host, Path: parsed.Path, RawPath: parsed.RawPath}
	return serviceUrl.String(), nil
}

// Starts the VPN component's Forwarders once the device is built: F's requests dial by the device's client strategy,
// the urls are the network space's, and the device client's id and ClientKey public key name this device as host in
// its own network. Nothing without forwarding.
func (self *DeviceLocal) startForwarding() {
	if self.bridgeOwner == nil || self.bridgeOwner.forwarding == nil {
		return
	}
	deps := &deviceForwardingDeps{
		ctx:           self.ctx,
		apiUrl:        self.networkSpace.GetApiUrl(),
		platformUrl:   self.networkSpace.GetPlatformUrl(),
		transport:     sidecar.NewForwardingTransport(self.ctx, self.clientStrategy),
		statusChanged: self.notifyBridgeStatus,
		tunnelAddress: self.tunnelLocalAddress,
		hostClient: func() ([]byte, []byte) {
			client := self.providerClientSnapshot()
			if client == nil || client.ClientKeyManager() == nil {
				return nil, nil
			}
			return bytes.Clone(self.clientId[:]), bytes.Clone(client.ClientKeyManager().PublicKey())
		},
	}
	if self.settings.testingForwardingDeps != nil {
		self.settings.testingForwardingDeps(deps)
	}
	// every role's bridge builds its links through this device from here on (device_sidecar_host.go)
	self.bridgeOwner.linkHost.bind(self)
	self.bridgeOwner.forwarding.start(deps)
}
