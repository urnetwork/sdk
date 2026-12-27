//go:build !sidecar_page

package sdk

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	// "github.com/urnetwork/glog"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// deviceLocalP2pUdpSocketBufferByteCount is the per-socket kernel send and
// receive buffer requested for ICE UDP sockets on a device.
const deviceLocalP2pUdpSocketBufferByteCount = 512 * 1024

type migratablePlatformTransport interface {
	ConnectedNotify() <-chan struct{}
	IsConnected() bool
	SetAuth(auth *connect.ClientAuth)
	Close()
}

// The provider half of the device: its own client, its platform transport
// group and the extender role that runs beside it.
//
// A provider whose provide mode includes public never dials the platform
// through an extender on any transport, the standby included, and dials it on
// its egress: its space's proxy when it has one, else this host's own address.
// So the platform observes the address the provider's exit leaves from and
// places the provider there (EXTENDER.md J4; owner 2026-11-18, "route through
// the proxy", for the sn miner's proxy slots). The pinned transports of the
// group are egress-only by construction (IPV6.md A4,
// connect.NewEgressClientStrategy); the standby takes the provider's own
// egress strategy while the mode includes public and the device's shared
// strategy otherwise, since a network or friends-and-family provider carries
// no location metadata and may keep using extenders. A mode change that flips
// that rebuilds the transports through the migration path.
//
// The same flip decides the provide intent every transport declares on its
// connect handshake (connect/transport_provide_intent.go): declared while the
// mode includes public, never otherwise, so the platform exempts the client
// from the network's client limit only while it provides publicly. The
// rebuild is what puts the new declaration on the wire.
//
// Every generation of the transports shares one client limit hold
// (connect/transport_client_limit.go): the platform's client limit close of
// any transport holds all of them, and a migration cannot dial through it.
type deviceLocalProvider struct {
	ctx    context.Context
	cancel context.CancelFunc
	// this is the client for provide
	client       *connect.Client
	clientOob    *connect.ApiOutOfBandControl
	localUserNat *connect.LocalUserNat

	appVersion string
	instanceId connect.Id

	// the space this provider belongs to, which the extender role takes its
	// identity, directory, node and operator urls from (G2)
	networkSpace *NetworkSpace
	api          *Api
	// the device's egress-aware dial, which is also the extender relay's
	// forward dial so the relay never enters the device's own tunnel (G2)
	dialContextSettings *connect.DialContextSettings
	// whether the extender role also binds its dns carrier on 53, the
	// device's ProvideExtenderDnsPrivilegedPort (L2)
	extenderDnsPrivilegedPort bool
	// whether the extender role serves the peer-to-peer webrtc carrier, the
	// device's ProvideExtenderWebRtc (connect/EXTENDER.md S8)
	extenderWebRtc bool
	// extenderRoleChanged, when set, is called after a role asked to be replaced
	// and has been, which the device's watch of the status must hear of (F3)
	extenderRoleChanged func()
	// when the running role was built, and the spread of the wait before the
	// next role asks to be replaced. Taken with extenderLock.
	extenderStartTime     time.Time
	extenderRestartJitter time.Duration
	// what the activation of the role that was replaced handed over, for the role
	// that replaces it. Taken with extenderLock.
	extenderActivatorState *connect.ExtenderActivatorState
	// whether a role has started in this provider, or was turned off, so no later
	// role continues from the activations a process before saved
	// (deviceLocalExtenderSettings.ContinueFromSavedActivations). Taken with
	// extenderLock.
	extenderSavedActivationsSpent bool
	// what the operator said of this provider's token, for every loop that posts to it
	// about extenders: the role's, and the ping reports
	// (deviceLocalExtenderSettings.TokenRefusal). Immutable after construction.
	extenderTokenRefusal *connect.ExtenderTokenRefusal
	// extenderSettingsConfigure, when set, adjusts the extender role's
	// settings before it is built. Tests bind ephemeral carrier ports and
	// point the activation at an in-process operator through it.
	extenderSettingsConfigure func(settings *deviceLocalExtenderSettings)
	// the device's lag.dev measurements setting, which the role reads as it
	// starts (lag.dev/PLAN.md C4)
	extenderMeasurementsEnabled func() bool
	// extenderPortMapping, when set, is the device's router port mapping
	// setting, read as each role starts (connect EXTENDER.md S10). A change
	// replaces a running role (setExtenderPortMapping). Nil maps nothing.
	extenderPortMapping func() bool

	clientStrategy *connect.ClientStrategy
	// clientStrategySettings seeds the egress strategies of the family-pinned
	// transports and of a public standby, proxy included; nil falls back to the
	// connect defaults. They carry the space's DoH settings in force when the
	// provider was built, so a bootstrap DoH change reaches these strategies
	// when the device is next built.
	clientStrategySettings *connect.ClientStrategySettings
	platformUrl            string
	// platformUrlV4 and platformUrlV6 are the family-pinned urls (IPV6.md
	// A2, A9). Empty disables that pinned transport, and with both empty the
	// group is the legacy single transport.
	platformUrlV4             string
	platformUrlV6             string
	platformTransportSettings *connect.PlatformTransportSettings
	targetMode                connect.TransportMode
	modePreferences           map[connect.TransportMode]int
	transportPolicyVersion    uint64
	// the client limit hold every transport generation shares, carried to
	// each through its settings. Immutable after construction.
	clientLimitBackoff *connect.ClientLimitBackoff
	// when retryClientLimit last ended a hold, zero before the first, and how
	// many holds it ended in a row, each within the backoff window of the one
	// before (clientLimitRetryAdmit). Guarded by stateLock.
	clientLimitRetryTime  time.Time
	clientLimitRetryCount int
	// when retryClientLimitAfterChange last ended a hold, and when it last
	// started retryClientLimit's row over; zero before the first. Guarded by
	// stateLock.
	clientLimitChangeRetryTime time.Time
	clientLimitChangeResetTime time.Time

	// a migrate frame spawns at most one in-flight migration
	migrating atomic.Bool
	// bound on waiting for the replacement to connect, the connect
	// generator's MigrateConnectTimeout by default. Non-positive uses that
	// default.
	migrateConnectTimeout time.Duration
	// bound on a server-provided absolute migrate time, the connect
	// generator's MigrateMaxScheduleDelay by default: a little over twice the
	// server's default two-minute jitter window, so clock skew or a malformed
	// far-future timestamp cannot pin migrating indefinitely. Non-positive
	// uses that default.
	migrateMaxScheduleDelay time.Duration
	// the provider client's move memory (connect/resident_move.go), shared
	// by every transport generation. Read through moveTracker.
	residentMoveTracker *connect.ResidentMoveTracker
	// Nil outside package tests. Observes each move report as it is sent, on
	// the sending goroutine.
	sendResidentMoveResultForTest func(result *protocol.ResidentMoveResult)
	// injectable for deterministic migration tests; nil uses the production
	// PlatformTransport constructor.
	newPlatformTransport func(
		auth *connect.ClientAuth,
		targetMode connect.TransportMode,
		settings *connect.PlatformTransportSettings,
	) migratablePlatformTransport

	// extenderLock serializes the extender role's start and stop, which both
	// build and join external objects. It is always taken before stateLock,
	// which guards only the pointer a status read sees.
	extenderLock sync.Mutex
	// attestorLock serializes the probe attestor's install and clear, which
	// both call the network space: whichever runs last leaves the space as
	// the provide mode is then. It is always taken before stateLock and
	// never held by anything the space calls.
	attestorLock sync.Mutex

	stateLock sync.Mutex
	// the extender role while it runs (G2), nil while provide or the setting
	// is off and on every build that does not carry it (G1)
	extender *deviceLocalExtender
	// why the role could not start while it was asked to run, empty while it
	// runs or was not asked to (N3)
	extenderStartError string
	// the attestor this provider installed on the space's network client and
	// the reporter its attested probes go to (GEOMAP §2.5), set only while
	// the provide mode is not none and nil otherwise: a device that does not
	// provide never identifies itself to an extender (connect/DESIGNNOTES4.md
	// §1). A clear takes the attestor off the space, and the reporter is
	// joined by the provider's join.
	probeAttestor *connect.ExtenderProbeAttestor
	pingReporter  *connect.ExtenderPingReporter
	// whether this provider may attest at all, which the device grants once
	// unless it is hosted, and the log and reporter settings an install
	// builds with
	probeAttestorEnabled  bool
	probeAttestorLog      connect.Logger
	pingReporterConfigure func(settings *connect.ExtenderPingReporterSettings)
	// the device's effective provide mode, which decides whether the standby
	// dials on the provider's egress alone (J4). The device hands it over on
	// every change.
	provideMode ProvideMode
	// the egress standby strategy of a public provider (J4): no extender, and
	// the space's proxy when it has one. Built on the first public transport
	// generation, reused by every later one, and closed with the provider. It
	// outlives a flip back to a non-public mode so a flip forward keeps its
	// connect pacing and costs no rebuild of the strategy itself.
	egressStandbyStrategy *connect.ClientStrategy
	closed                bool
	auth                  *connect.ClientAuth
	authVersion           uint64
	platformTransport     migratablePlatformTransport
	h1ConnectionStats     connect.H1ConnectionStats
	migrationWorkers      sync.WaitGroup
	closeOnce             sync.Once
	joinOnce              sync.Once
	closeDoneOnce         sync.Once
	closeDone             chan struct{}
	// whether the installed generation is the family group, false while it is
	// one carrier
	platformTransportFamily bool
	// the wait before the next rebuild retry (retryCarrierRebuild), zero
	// before the first of a row, and whether one is pending
	carrierRebuildRetryWait    time.Duration
	carrierRebuildRetryPending bool

	// the provider client's own transfer budget pair, when sized from the
	// provider share of the device memory target (see
	// newDeviceLocalProviderWithOverrides). nil when the provider shares the
	// device client budgets (no target).
	resendQueueBudget  *connect.TransferMemoryBudget
	receiveQueueBudget *connect.TransferMemoryBudget

	// notified in the locked scope of each install of another transport
	// generation and of the close, so a watch of the connected state
	// (platformTransportNotify) moves to the generation that carries it. nil
	// on a provider built without one (a test seam), which never notifies
	platformTransportMonitor *connect.Monitor

	// whether the provider builds its family group while it does not provide
	// for discovery (DeviceLocalSettings.ProviderFamilyTransportsWhileNotProviding).
	// False builds one carrier then. Immutable after construction.
	familyTransportsWhileNotProviding bool
	// the device's carrier budget, from which the claims of the family group's
	// pinned carriers are withheld while the installed generation is one
	// carrier (setFamilyCarriersWithheld). Nil withholds nothing, as on a
	// provider built without a device. Immutable after construction.
	platformTransportBudget *connect.PlatformTransportBudget
	// how long after a rebuild across the provide line that kept the old
	// carriers the provider asks for the new ones again, doubling up to the
	// max (DeviceLocalSettings.ProviderCarrierRebuildRetryTimeout).
	// Non-positive never retries. Immutable after construction.
	carrierRebuildRetryTimeout    time.Duration
	carrierRebuildRetryMaxTimeout time.Duration
}

// transferBudgets returns the provider client's own budget pair, or nils
// when the provider shares the device client budgets
func (self *deviceLocalProvider) transferBudgets() (resendQueueBudget *connect.TransferMemoryBudget, receiveQueueBudget *connect.TransferMemoryBudget) {
	return self.resendQueueBudget, self.receiveQueueBudget
}

func newDeviceLocalProviderWithOverrides(
	ctx context.Context,
	networkSpace *NetworkSpace,
	byJwt string,
	appVersion string,
	instanceId connect.Id,
	settings *connect.ClientSettings,
	clientId connect.Id,
	providerMemoryTargetByteCount ByteCount,
	deviceMemoryTargetByteCount ByteCount,
	platformTransportBudget *connect.PlatformTransportBudget,
	targetMode connect.TransportMode,
	modePreferences map[connect.TransportMode]int,
	dialContextSettings *connect.DialContextSettings,
	localDialContextSettings *connect.DialContextSettings,
	dnsPumpHost string,
	transferMemory *deviceLocalTransferMemory,
	moveDecline func() bool,
	// the device hosts in its client's network (DeviceLocalSettings.EnableBridgeHosting): the client runs C16
	bridgeHosting *atomic.Bool,
	schedulerPauseDetector *connect.SchedulerPauseDetector,
	familyTransportsWhileNotProviding bool,
	carrierRebuildRetryTimeout time.Duration,
	carrierRebuildRetryMaxTimeout time.Duration,
	sessionApis ...*Api,
) (*deviceLocalProvider, error) {
	providerApi := networkSpace.GetApi()
	if len(sessionApis) > 0 && sessionApis[0] != nil {
		providerApi = sessionApis[0]
	}
	ctx = providerApi.clientInfoContext(ctx)
	providerCtx, providerCancel := context.WithCancel(ctx)
	apiUrl := networkSpace.apiUrl
	clientStrategy := networkSpace.clientStrategy

	clientOob := connect.NewApiOutOfBandControl(providerCtx, clientStrategy, byJwt, apiUrl)

	clientSettings := newDeviceClientSettings(settings, apiUrl, clientStrategy)
	// A controlled mobile provider pinned to explicit H1 must select the same
	// negotiated flow lanes as its client peer; otherwise only request/TCP-ACK
	// traffic is isolated and every download still shares provider lane zero.
	// Auto and H3 remain unchanged until the provider-side physical A/B proves a
	// safe default across carrier fallback.
	applyMobileH1PerformanceClientSettingsForPlatform(
		clientSettings,
		deviceMemoryTargetByteCount,
		mobileRuntime() || transferMemory != nil,
		targetMode == connect.TransportModeH1,
	)
	if providerMemoryTargetByteCount > 0 && deviceLocalReceiveBackingEnabled(deviceMemoryTargetByteCount, mobileRuntime() || transferMemory != nil) {
		// A distinct provider RX owner keeps its existing H1 policy. The
		// enlarged consumer handoff is not authority to resize this role.
		clientSettings.ReceiveBufferSettings.H1SequenceBufferSize = min(
			clientSettings.ReceiveBufferSettings.H1SequenceBufferSize,
			mobileTargetScaledCount(mobileH1ReceiveSequenceBufferMaxCount, deviceMemoryTargetByteCount),
		)
	}
	// the provider always enables the e2e encryption sessions: the responder
	// serves plain and e2e peers seamlessly (a session only forms when an
	// initiator starts a handshake), and every enabled provider grows the
	// e2e-capable pool for pqe initiators
	if clientSettings.EncryptionSettings == nil {
		clientSettings.EncryptionSettings = connect.DefaultEncryptionSettings()
	}
	clientSettings.EncryptionSettings.Mode = connect.EncryptionModeOpportunistic
	applyDeviceBridgeHostingEncryption(clientSettings.EncryptionSettings, bridgeHosting)
	// This top-level client exists to provide/relay traffic. Apply provide-mode
	// reductions to every P2P stream direction, including stale companion
	// return streams restored by StreamReset after a process restart. Window
	// clients created for an outbound destination leave this false.
	clientSettings.ProviderStreamPolicy = true
	var providerTransferParent *connect.TransferMemoryBudget
	if transferMemory != nil {
		providerTransferParent = transferMemory.provider
	}

	resendQueueBudget, receiveQueueBudget := configureDeviceLocalProviderMemory(
		clientSettings,
		providerMemoryTargetByteCount,
		providerTransferParent,
	)
	transferMemory.configureProviderHeadRecovery(clientSettings)
	// Admit the fallback NAT while the new device root is still empty, before
	// starting the provider client. It is a lifetime owner even with providing
	// disabled. Refusal is observable; never install a dead/nil NAT as a route.
	// It carries the device's local route, so it dials through that seam.
	localUserNatSettings := providerLocalUserNatSettingsForProfile(
		providerMemoryTargetByteCount,
		deviceMemoryTargetByteCount,
		mobileRuntime() || transferMemory != nil,
		clientSettings.Log,
		localDialContextSettings,
	)
	if transferMemory != nil {
		localUserNatSettings.MemoryBudget = transferMemory.nat
	}
	localUserNat, err := connect.TryNewLocalUserNat(providerCtx, clientId.String(), localUserNatSettings)
	if err != nil {
		providerCancel()
		_ = clientOob.CloseAndWait(context.Background())
		return nil, fmt.Errorf("admit fallback NAT: %w", err)
	}

	client := connect.NewClient(
		providerCtx,
		clientId,
		clientOob,
		clientSettings,
	)
	// The provider takes contracts from peers but makes none until it carries
	// traffic: its control answers (registration, close reports) measure the
	// clock it judges them on, the device's (connect platform_clock.go).
	clientOob.SetPlatformClock(client.PlatformClock())

	// the provider starts at provide mode none and declares no provide intent.
	// The device hands over its mode next (setProvideMode), and a mode that
	// includes public rebuilds the transports with the declaration
	auth := &connect.ClientAuth{
		ByJwt:      byJwt,
		InstanceId: instanceId,
		AppVersion: appVersion,
		ClientInfo: networkSpace.GetApi().connectClientInfo(), StreamLeaseVersion: 1,
	}
	platformTransportSettings := newDeviceLocalPlatformTransportSettingsForProfile(
		deviceMemoryTargetByteCount,
		platformTransportBudget,
		dialContextSettings,
		networkSpace.GetAltUrl(),
		dnsPumpHost,
		mobileRuntime() || transferMemory != nil,
		moveDecline,
	)
	// the provider's carrier dials take their turn in the device's ledger,
	// one at a time over the backstop's line
	platformTransportSettings.DialMemoryBudget = transferMemory.dialBudget()
	platformTransportSettings.MemoryBackstop = transferMemory.memoryBackstop()
	// a host that naps keeps its connections (connect
	// PlatformTransportSettings.HostSleepPingTimeout)
	platformTransportSettings.SchedulerPauseDetector = schedulerPauseDetector
	platformTransportSettings.AuthorizationClosed = func(cause connect.AuthorizationCloseCause) {
		if cause != connect.AuthorizationCloseUnavailable {
			providerApi.RequestJwtRefresh()
		}
	}
	platformTransportSettings.Log = clientSettings.Log
	platformTransportSettings.ModePreferences = maps.Clone(modePreferences)
	// The provider exists before outbound client windows. Its optional Auto-H3
	// lease must therefore be reclaimable by foreground client Auto/H3 demand;
	// otherwise creation order permanently leaves every outbound window on H1.
	// Explicit provider H3 is a required reservation and ignores this priority.
	platformTransportSettings.PlatformTransportBudgetPriority =
		connect.PlatformTransportBudgetPriorityBackground
	// one hold for every generation: a migration copies these settings
	clientLimitBackoff := connect.NewClientLimitBackoff()
	platformTransportSettings.ClientLimitBackoff = clientLimitBackoff
	// one move memory for every generation too: the moves seen, the held
	// targets, and the targets reconnects prefer after a move (D10)
	residentMoveTracker := connect.NewResidentMoveTracker()
	platformTransportSettings.ResidentMoveTracker = residentMoveTracker
	migrateSettings := connect.DefaultApiMultiClientGeneratorSettings()

	provider := &deviceLocalProvider{
		ctx:          providerCtx,
		cancel:       providerCancel,
		client:       client,
		clientOob:    clientOob,
		localUserNat: localUserNat,

		appVersion: appVersion,
		instanceId: instanceId,

		networkSpace:              networkSpace,
		api:                       providerApi,
		dialContextSettings:       dialContextSettings,
		clientStrategy:            clientStrategy,
		clientStrategySettings:    networkSpace.derivedClientStrategySettings(),
		platformUrl:               networkSpace.platformUrl,
		platformUrlV4:             networkSpace.GetPlatformUrlV4(),
		platformUrlV6:             networkSpace.GetPlatformUrlV6(),
		platformTransportSettings: platformTransportSettings,
		targetMode:                targetMode,
		modePreferences:           maps.Clone(modePreferences),
		transportPolicyVersion:    1,
		clientLimitBackoff:        clientLimitBackoff,
		extenderTokenRefusal:      connect.NewExtenderTokenRefusal(),
		migrateConnectTimeout:     migrateSettings.MigrateConnectTimeout,
		migrateMaxScheduleDelay:   migrateSettings.MigrateMaxScheduleDelay,
		residentMoveTracker:       residentMoveTracker,
		auth:                      auth,
		resendQueueBudget:         resendQueueBudget,
		receiveQueueBudget:        receiveQueueBudget,
		platformTransportMonitor:  connect.NewMonitor(),
	}
	provider.familyTransportsWhileNotProviding = familyTransportsWhileNotProviding
	provider.platformTransportBudget = platformTransportBudget
	provider.carrierRebuildRetryTimeout = carrierRebuildRetryTimeout
	provider.carrierRebuildRetryMaxTimeout = carrierRebuildRetryMaxTimeout
	// a providing provider proves both address families through its
	// family-pinned transports (IPV6.md A1, A4); it starts at provide mode
	// none, so with one carrier unless it builds the group whatever the mode,
	// and the pinned carriers' claims are withheld meanwhile. Nothing else
	// runs on the provider yet, so the transport is installed without the
	// lock
	platformTransportSettings.H1ConnectionStats = &provider.h1ConnectionStats
	family := provider.familyTransportsWanted()
	provider.platformTransport = provider.newProviderPlatformTransportWithFamily(
		auth,
		targetMode,
		platformTransportSettings,
		family,
	)
	provider.platformTransportFamily = family
	provider.setFamilyCarriersWithheld(!family)
	// the platform asks the client to migrate its transport when the resident
	// is draining (make-before-break, CONNECTDRAIN2.md §3.3)
	client.AddReceiveCallback(provider.handleControlFrames)
	// the device's webrtc extender dials signal through this client's exchange
	// connection (connect/EXTENDER.md S8), which opens the space's gate
	networkSpace.setExtenderWebRtcDialClient(client.WebRtcManager(), client.ClientId())
	return provider, nil
}

// Whether a provide mode serves public peers (J4). Provide modes are a set of
// independent relationships, not an ordered scale (protocol.ProvideMode), so
// this names the one device mode that provides publicly: setProvideModeWithLock
// grants the public contract mode only to ProvideModePublic. A stream mode
// provides nothing publicly, so it must neither declare provide intent nor
// give up the extender dialers a censored network may need.
func provideModeIncludesPublic(provideMode ProvideMode) bool {
	return provideMode == ProvideModePublic
}

// The strategy the standby transport of a new generation dials with (J4).
// While the provide mode includes public it is the provider's own egress
// strategy -- no extender dialers, and the space's proxy when it has one -- so
// the platform observes the address the provider's exit leaves from on every
// transport; every other mode keeps the device's shared strategy and its
// extender dialers.
//
// The egress strategy is built once and reused by every later generation, and
// is closed with the provider. It is built with no lock held, because the
// strategy constructor subscribes to network changes; a loser of the race
// closes its own build.
func (self *deviceLocalProvider) standbyClientStrategy(
	clientStrategySettings *connect.ClientStrategySettings,
) *connect.ClientStrategy {
	egressStandbyStrategy, public := func() (*connect.ClientStrategy, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.egressStandbyStrategy, provideModeIncludesPublic(self.provideMode)
	}()
	if !public {
		return self.clientStrategy
	}
	if egressStandbyStrategy != nil {
		return egressStandbyStrategy
	}
	egressStandbyStrategy = connect.NewEgressClientStrategy(
		self.client.Ctx(),
		clientStrategySettings,
		0,
	)
	installed := func() *connect.ClientStrategy {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.egressStandbyStrategy == nil {
			self.egressStandbyStrategy = egressStandbyStrategy
		}
		return self.egressStandbyStrategy
	}()
	if installed != egressStandbyStrategy {
		egressStandbyStrategy.Close()
	}
	return installed
}

// Records the device's effective provide mode. When the public flag flips, the
// transports are rebuilt make-before-break so the new generation's standby
// carries the right strategy (J4) and the new generation declares the provide
// intent the flag calls for. When the mode starts or stops providing for
// discovery, they are rebuilt make-before-break as the family group or as one
// carrier (familyTransportsWanted): the one carrier keeps carrying the
// provider client until the group connects, and the group until the one
// carrier does. A change that does neither only records the mode. The policy
// version is bumped for the same reason SetTransportPolicy bumps it: a
// migration already in flight then sees the change and repeats with the new
// mode instead of installing a generation built for the old one.
//
// The current generation takes the new declaration too, so a redial before the
// rebuild completes, or after a rebuild that timed out, declares it. The client
// limit hold is reset first: a hold in force judged the old declaration, the
// platform has not judged the new one, and a close of a connection dialed
// before the reset starts no hold (connect/transport_client_limit.go). Reset
// before the new auth, so no connection dials with the new declaration under
// the old reset generation.
func (self *deviceLocalProvider) setProvideMode(provideMode ProvideMode) {
	changed := false
	rebuild := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.provideMode == provideMode {
			return false
		}
		changed = true
		flipped := provideModeIncludesPublic(self.provideMode) !=
			provideModeIncludesPublic(provideMode)
		familyWanted := self.familyTransportsWantedWithLock()
		self.provideMode = provideMode
		// starting or stopping to provide for discovery rebuilds the carriers
		// as the family group or as one carrier
		reshaped := familyWanted != self.familyTransportsWantedWithLock()
		if flipped || reshaped {
			self.transportPolicyVersion += 1
		}
		if flipped {
			if self.clientLimitBackoff != nil {
				self.clientLimitBackoff.Reset()
			}
			auth := *self.auth
			auth.ProvideIntent = provideModeIncludesPublic(provideMode)
			self.auth = &auth
			self.authVersion += 1
			if self.platformTransport != nil {
				self.platformTransport.SetAuth(&auth)
			}
		}
		return flipped || reshaped
	}()
	if changed {
		// the attestor follows the mode: installed when it leaves none,
		// cleared when it returns to none
		self.updateProbeAttestor()
	}
	if rebuild {
		self.requestPlatformTransportMigration(time.Now())
	}
}

// Whether the provider wants its family transport group now: it has family
// urls, and it provides for discovery or builds the group whatever the mode
// (familyTransportsWhileNotProviding). One carrier otherwise.
func (self *deviceLocalProvider) familyTransportsWanted() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.familyTransportsWantedWithLock()
}

func (self *deviceLocalProvider) familyTransportsWantedWithLock() bool {
	if self.platformUrlV4 == "" && self.platformUrlV6 == "" {
		return false
	}
	return self.familyTransportsWhileNotProviding || provideModeProvidesForDiscovery(self.provideMode)
}

// The claims of the family group's pinned carriers under the provider's
// carrier policy: what the group claims beside one carrier
// (providerControlCarrierClaims), each pinned carrier's h1 claim, or its h3
// claim under an h3 policy. The device's windows are sized beside the whole
// group (deviceProviderControlCarriers), so these are what the provider frees
// while it runs one carrier.
func (self *deviceLocalProvider) familyCarrierClaims() (connect.ByteCount, int) {
	self.stateLock.Lock()
	familyPaths := 0
	if self.platformUrlV4 != "" {
		familyPaths += 1
	}
	if self.platformUrlV6 != "" {
		familyPaths += 1
	}
	targetMode := self.targetMode
	modePreferences := maps.Clone(self.modePreferences)
	settings := self.platformTransportSettings
	self.stateLock.Unlock()
	if familyPaths == 0 || settings == nil {
		return 0, 0
	}
	familyBytes, familySlots := providerControlCarrierClaims(settings, targetMode, modePreferences, familyPaths, nil)
	singleBytes, singleSlots := providerControlCarrierClaims(settings, targetMode, modePreferences, 0, nil)
	return max(0, familyBytes-singleBytes), max(0, familySlots-singleSlots)
}

// Withholds the claims of the family group's pinned carriers from the device's
// carrier budget while withheld, and nothing otherwise. The migration owner
// releases them before it builds the group and withholds them again once a
// generation of one carrier is settled as the installed one, so the claims the
// group would take are free for it while it starts, and taken by nothing while
// the provider runs one carrier (DeviceLocalSettings.ProviderFamilyTransportsWhileNotProviding).
func (self *deviceLocalProvider) setFamilyCarriersWithheld(withheld bool) {
	if self.platformTransportBudget == nil {
		return
	}
	var byteCount connect.ByteCount
	var transportCount int
	if withheld {
		byteCount, transportCount = self.familyCarrierClaims()
	}
	self.platformTransportBudget.SetWithheld(byteCount, transportCount)
}

// Withholds what the installed generation leaves free: the pinned carriers'
// claims while it is one carrier, nothing while it is the group.
func (self *deviceLocalProvider) settleFamilyCarriersWithheld() {
	self.stateLock.Lock()
	family := self.platformTransportFamily
	closed := self.closed
	self.stateLock.Unlock()
	if closed {
		return
	}
	self.setFamilyCarriersWithheld(!family)
}

// clientLimitStatus is the readout of the client limit hold every transport
// generation shares, and a channel that closes on its next change. A provider
// built without a hold (a test seam) reads none and a channel that never
// closes.
func (self *deviceLocalProvider) clientLimitStatus() (connect.ClientLimitStatus, chan struct{}) {
	if self.clientLimitBackoff == nil {
		return connect.ClientLimitStatus{}, nil
	}
	return self.clientLimitBackoff.Get()
}

// retryClientLimit ends the client limit hold in force at `now`, so the
// transports parked on it dial again, and returns whether it did. It ends
// none when no hold is in force, and none before the retry floor since the
// last hold it ended (clientLimitRetryAdmit: `minInterval`, doubling with each
// retry in a row up to `maxInterval`); see DeviceLocal.RetryClientLimit. A
// provider built without a hold ends none.
func (self *deviceLocalProvider) retryClientLimit(now time.Time, minInterval time.Duration, maxInterval time.Duration) bool {
	if self.clientLimitBackoff == nil {
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.clientLimitBackoff.Status().Exceeded {
		return false
	}
	admit, count := clientLimitRetryAdmit(
		self.clientLimitRetryTime,
		self.clientLimitRetryCount,
		now,
		minInterval,
		maxInterval,
	)
	if !admit {
		return false
	}
	self.clientLimitRetryTime = now
	self.clientLimitRetryCount = count
	// under the lock, as setProvideMode resets it: the platform judges the next
	// dial again, and a refusal starts a new hold
	self.clientLimitBackoff.Reset()
	return true
}

// retryClientLimitAfterChange ends the client limit hold in force at `now`
// after a change that frees a slot or raises the limit, and returns whether it
// did (DeviceLocal.RetryClientLimitAfterChange). The backoff of the ordinary
// retries refused before it does not hold it back: change retries are bounded
// on their own, none within `minInterval` of the last one admitted. It ends
// none when no hold is in force. A provider built without a hold ends none.
//
// The change also starts the ordinary retries' row over, since the retries
// refused before it were refused for a reason it removed, but at most once per
// twice the larger of `minInterval` and `maxInterval`, the quiet that starts a
// row over on its own (clientLimitChangeResetAdmit). So a host that calls both
// retries in a loop gets the change retries' bound plus the ordinary retries'
// own backoff, not both at their least floor.
func (self *deviceLocalProvider) retryClientLimitAfterChange(now time.Time, minInterval time.Duration, maxInterval time.Duration) bool {
	if self.clientLimitBackoff == nil {
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.clientLimitBackoff.Status().Exceeded {
		return false
	}
	if !clientLimitChangeRetryAdmit(self.clientLimitChangeRetryTime, now, minInterval) {
		return false
	}
	self.clientLimitChangeRetryTime = now
	if clientLimitChangeResetAdmit(self.clientLimitChangeResetTime, now, minInterval, maxInterval) {
		// the change's retry is the first of a new row
		self.clientLimitChangeResetTime = now
		self.clientLimitRetryTime = now
		self.clientLimitRetryCount = 1
	}
	self.clientLimitBackoff.Reset()
	return true
}

// clientLimitChangeRetryAdmit decides a change retry at `now`, the last one at
// `last` (zero before the first): at most one per minInterval, whatever the
// backoff of the ordinary retries. A non-positive minInterval does not limit.
func clientLimitChangeRetryAdmit(last time.Time, now time.Time, minInterval time.Duration) bool {
	return last.IsZero() || minInterval <= 0 || minInterval <= now.Sub(last)
}

// clientLimitChangeResetAdmit decides whether a change retry at `now` starts
// the ordinary retries' row over, the last change retry that did at `last`
// (zero before the first): the first does, and then one more than twice the
// larger interval after the last that did, as a row starts over on its own
// after that much quiet (clientLimitRetryAdmit).
func clientLimitChangeResetAdmit(last time.Time, now time.Time, minInterval time.Duration, maxInterval time.Duration) bool {
	return last.IsZero() || 2*max(minInterval, maxInterval) < now.Sub(last)
}

// clientLimitRetryAdmit decides a retry at `now`, after `count` retries in a
// row that ended a hold, the last at `last` (zero before the first): whether it
// may end the hold in force, and the count to keep when it does.
//
// A hold is in force at every retry, so each retry after the first in a row
// follows a redial the platform refused again. The floor after the first is
// minInterval, and it doubles with each retry in a row up to maxInterval (the
// platform's shortest hold), so an app that loops on the retry costs at most
// the dials the holds themselves allow, not one per minInterval. A retry more
// than twice the larger interval after the last starts a new row. A
// non-positive minInterval does not limit.
func clientLimitRetryAdmit(
	last time.Time,
	count int,
	now time.Time,
	minInterval time.Duration,
	maxInterval time.Duration,
) (admit bool, nextCount int) {
	if last.IsZero() || minInterval <= 0 {
		return true, 1
	}
	elapsed := now.Sub(last)
	if 2*max(minInterval, maxInterval) < elapsed {
		return true, 1
	}
	if elapsed < clientLimitRetryFloor(count, minInterval, maxInterval) {
		return false, count
	}
	return true, count + 1
}

// clientLimitRetryFloor is how long after the last of `count` retries in a row
// the next may end a hold: minInterval after the first, doubling with each
// retry since, up to maxInterval, and never less than minInterval.
func clientLimitRetryFloor(count int, minInterval time.Duration, maxInterval time.Duration) time.Duration {
	floor := minInterval
	for i := 1; i < count && floor < maxInterval; i += 1 {
		floor *= 2
	}
	return max(minInterval, min(floor, maxInterval))
}

// Builds the provider's transport group as the provide mode wants it now
// (familyTransportsWanted).
func (self *deviceLocalProvider) newProviderPlatformTransport(
	auth *connect.ClientAuth,
	targetMode connect.TransportMode,
	settings *connect.PlatformTransportSettings,
) migratablePlatformTransport {
	return self.newProviderPlatformTransportWithFamily(auth, targetMode, settings, self.familyTransportsWanted())
}

// Builds the provider's transport group. With family, the v4 and v6 pinned
// transports when the network space derives family urls, plus the
// family-agnostic standby; without, the standby alone, which dials at once and
// carries the provider client's control and contract traffic. Both
// construction and migration build through here so a replacement carries the
// pins the provide mode calls for.
func (self *deviceLocalProvider) newProviderPlatformTransportWithFamily(
	auth *connect.ClientAuth,
	targetMode connect.TransportMode,
	settings *connect.PlatformTransportSettings,
	family bool,
) migratablePlatformTransport {
	clientStrategySettings := self.clientStrategySettings
	if clientStrategySettings == nil {
		clientStrategySettings = connect.DefaultClientStrategySettings()
	}
	platformUrlV4, platformUrlV6 := "", ""
	if family {
		platformUrlV4, platformUrlV6 = self.platformUrlV4, self.platformUrlV6
	}
	return connect.NewFamilyPlatformTransportGroup(
		self.client.Ctx(),
		clientStrategySettings,
		self.standbyClientStrategy(clientStrategySettings),
		self.client.RouteManager(),
		self.platformUrl,
		platformUrlV4,
		platformUrlV6,
		auth,
		targetMode,
		settings,
		nil,
	)
}

// canMakeBeforeBreak reports whether `next` may be brought up while
// `previous` keeps carrying traffic. A group pairs each transport with its
// counterpart; across a group and a single transport the standby, which is
// the family-agnostic carrier a policy replacement is bounded by, stands in
// for the group. Unknown (test) transports never force break-before-make.
func canMakeBeforeBreak(next migratablePlatformTransport, previous migratablePlatformTransport) bool {
	switch nextTransport := next.(type) {
	case *connect.FamilyPlatformTransportGroup:
		switch previousTransport := previous.(type) {
		case *connect.FamilyPlatformTransportGroup:
			return nextTransport.CanMakeBeforeBreakFrom(previousTransport)
		case *connect.PlatformTransport:
			return nextTransport.StandbyTransport().CanMakeBeforeBreakFrom(previousTransport)
		}
	case *connect.PlatformTransport:
		switch previousTransport := previous.(type) {
		case *connect.PlatformTransport:
			return nextTransport.CanMakeBeforeBreakFrom(previousTransport)
		case *connect.FamilyPlatformTransportGroup:
			return nextTransport.CanMakeBeforeBreakFrom(previousTransport.StandbyTransport())
		}
	}
	return true
}

// familyTransportStatus is the per-family readout of the current transport
// generation. A legacy single transport (a test seam, or a space without
// family urls handled by an older build) reports through its connected bit.
func (self *deviceLocalProvider) familyTransportStatus() *ProviderFamilyTransportStatus {
	self.stateLock.Lock()
	closed := self.closed
	platformTransport := self.platformTransport
	self.stateLock.Unlock()
	if closed || platformTransport == nil {
		return unknownProviderFamilyTransportStatus()
	}
	if group, ok := platformTransport.(*connect.FamilyPlatformTransportGroup); ok {
		return newProviderFamilyTransportStatus(group.Status())
	}
	return legacyProviderFamilyTransportStatus(platformTransport.IsConnected())
}

// configureDeviceLocalProviderMemory applies all provider-owned queue and P2P
// budgets in one testable step. Without a target the provider keeps the
// historical wiring and shares the budgets carried in on the copied settings.
func configureDeviceLocalProviderMemory(
	clientSettings *connect.ClientSettings,
	memoryTargetByteCount ByteCount,
	parents ...*connect.TransferMemoryBudget,
) (resendQueueBudget *connect.TransferMemoryBudget, receiveQueueBudget *connect.TransferMemoryBudget) {
	if memoryTargetByteCount <= 0 {
		return
	}

	// Half the provider share is the transfer pair, split 3:4 send:receive,
	// the resend budget keeping its whole part (send's
	// ResendQueueBudgetFraction, none by default) and following the root's
	// live limit (deviceLocalResendBudgetWithParent); egress NAT flow caps own
	// the other half.
	pairTarget := memoryTargetByteCount / 2
	parented := 0 < len(parents) && parents[0] != nil
	resendQueueBudget = deviceLocalResendBudgetWithParent(
		clientSettings.SendBufferSettings.ResendQueueBudgetByteCount(max(byteCountFraction(pairTarget, 3, 7), 256*1024), parented),
		parents...,
	)
	receiveQueueBudget = deviceLocalTransferBudgetWithParent(max(byteCountFraction(pairTarget, 4, 7), 384*1024), parents...)
	clientSettings.SendBufferSettings.ResendQueueBudget = resendQueueBudget
	clientSettings.ReceiveBufferSettings.ReceiveQueueBudget = receiveQueueBudget
	if !parented {
		// This receive pool is a tree of its own. The device's budget for
		// waiting messages would only limit them a second time here, on top
		// of connect's limit for each connection, which the provider keeps.
		clientSettings.ReceiveBufferSettings.PackQueueBudget = nil
	}
	// A provider's distinct RX parent cannot inherit the consumer-only child.
	clientSettings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget = nil
	clientSettings.ReceiveBufferSettings.AdvertisedReceiveWindowBudgetScaleNumerator = 0
	clientSettings.ReceiveBufferSettings.AdvertisedReceiveWindowBudgetScaleDenominator = 0

	// Public P2P connections admit against a dedicated phone-sized pool, not
	// the active transfer receive queue (which is legitimately full precisely
	// when P2P is needed).
	clientSettings.WebRtcSettings.ReceiveBufferSize = deviceLocalP2pReceiveBufferByteCount
	clientSettings.WebRtcSettings.MemoryBudget = deviceLocalWebRtcBudget(memoryTargetByteCount, parents...)
	// ICE UDP socket buffers: 4 MiB is the server default; a phone keeps the
	// provider's ACK drops away at 512 KiB per socket without the footprint
	// of a gathered candidate set at server size (FLIGHTGATEFIX §13.7,
	// finding 5; MEMSTEADY gates it).
	clientSettings.WebRtcSettings.UdpSocketBufferByteCount = deviceLocalP2pUdpSocketBufferByteCount

	// A trusted ProvideMode_Network peer gets the symmetric selected-peer
	// window from its own bounded two-connection pool. It cannot enlarge or
	// starve the many-peer public pool.
	clientSettings.WebRtcSettings.NetworkPeerReceiveBufferSize =
		deviceLocalNetworkPeerP2pReceiveBufferByteCount
	clientSettings.WebRtcSettings.NetworkPeerMemoryBudget = deviceLocalTransferBudgetWithParent(
		deviceLocalNetworkPeerP2pConnectionCount*deviceLocalNetworkPeerP2pReceiveBufferByteCount,
		parents...,
	)
	return
}

// ReceiveFunction
func (self *deviceLocalProvider) handleControlFrames(source connect.TransferPath, frames []*protocol.Frame, peer connect.Peer) {
	if !source.IsControlSource() {
		return
	}
	for _, frame := range frames {
		if frame.MessageType == protocol.MessageType_TransferNetworkSessionsChanged {
			if message, err := connect.FromFrame(frame); err == nil {
				if hint, ok := message.(*protocol.NetworkSessionsChanged); ok {
					self.api.networkSessionsChanged(&NetworkSessionsRevision{Generation: hint.Generation, EventId: int64(hint.EventId)})
				}
			}
			continue
		}
		if frame.MessageType != protocol.MessageType_TransferResidentMigrate {
			continue
		}
		message, err := connect.FromFrame(frame)
		if err != nil {
			continue
		}
		residentMigrate, ok := message.(*protocol.ResidentMigrate)
		if !ok {
			continue
		}
		self.requestPlatformTransportMove(connect.NewResidentMove(residentMigrate))
	}
}

// One migration of the provider's transports: a carrier policy change, or the
// platform's migrate or move (server/connect/MOVE.md §5.2).
type deviceLocalProviderMigration struct {
	migrateTime time.Time
	// the platform asked for it -- a drain or a move -- so it never breaks
	// before it makes: the platform closes the old transports at its own
	// deadline if the replacement cannot be held beside them
	platformDirected bool
	// set for a move whose replacement dials targets
	moveDial *connect.ResidentMoveDial
	// the move's close time, zero when it has none
	closeTime time.Time
}

// The provider client's move memory, shared by every transport generation:
// the one the transport settings carry, and for a provider a fixture built
// without one, a memory of its own.
func (self *deviceLocalProvider) moveTracker() *connect.ResidentMoveTracker {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.residentMoveTracker == nil {
		if self.platformTransportSettings != nil && self.platformTransportSettings.ResidentMoveTracker != nil {
			self.residentMoveTracker = self.platformTransportSettings.ResidentMoveTracker
		} else {
			self.residentMoveTracker = connect.NewResidentMoveTracker()
		}
	}
	return self.residentMoveTracker
}

// Sends one move report from the provider client, best effort.
func (self *deviceLocalProvider) sendResidentMoveResult(result *protocol.ResidentMoveResult) {
	if self.sendResidentMoveResultForTest != nil {
		self.sendResidentMoveResultForTest(result)
	}
	connect.SendResidentMoveResult(self.client, result)
}

// The provider's transports as a move sees them: each transport of a family
// group, else the single transport.
func providerResidentMoveTransports(transport migratablePlatformTransport) []connect.ResidentMoveTransport {
	switch v := transport.(type) {
	case nil:
		return nil
	case *connect.FamilyPlatformTransportGroup:
		moveTransports := []connect.ResidentMoveTransport{}
		for _, platformTransport := range v.Transports() {
			moveTransports = append(moveTransports, platformTransport)
		}
		return moveTransports
	case connect.ResidentMoveTransport:
		return []connect.ResidentMoveTransport{v}
	default:
		return []connect.ResidentMoveTransport{&providerResidentMoveTransportView{transport: v}}
	}
}

// A transport that cannot answer for itself (a test seam): a connected,
// family-agnostic carrier of unknown mode.
type providerResidentMoveTransportView struct {
	transport migratablePlatformTransport
}

func (self *providerResidentMoveTransportView) IpFamily() int {
	return 0
}

func (self *providerResidentMoveTransportView) IsConnected() bool {
	return self.transport.IsConnected()
}

func (self *providerResidentMoveTransportView) ActiveMode() connect.TransportMode {
	return connect.TransportModeNone
}

func (self *providerResidentMoveTransportView) RelayCarried() bool {
	return false
}

// Handles the platform's migrate or move on the receive callback, so it never
// waits (MOVE.md §5.2). A drain, a provider with moves disabled, and a
// compulsory move no transport can use a target for migrate by name. A
// repeated move id is dropped. An advisory move is declined by
// connect.PlanResidentMove's rules and while a migration is in progress, each
// decline reported once; otherwise every transport whose family has a
// target is moved, make-before-break.
func (self *deviceLocalProvider) requestPlatformTransportMove(move *connect.ResidentMove) {
	settings, previous, closed := func() (*connect.PlatformTransportSettings, migratablePlatformTransport, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.platformTransportSettings, self.platformTransport, self.closed
	}()
	if closed || move == nil {
		return
	}
	if settings == nil {
		settings = connect.DefaultPlatformTransportSettings()
	}
	moving := move.Moving() && settings.EnableMove
	declineInProgress := func() {
		if moving && move.Advisory() {
			self.sendResidentMoveResult(connect.NewResidentMoveDeclined(
				*move.MoveId,
				protocol.ResidentMoveReason_ResidentMoveReasonMoveInProgress,
				0,
			))
		}
	}
	migration := deviceLocalProviderMigration{
		migrateTime:      move.MigrateTime,
		platformDirected: true,
		closeTime:        move.CloseTime,
	}
	if moving {
		tracker := self.moveTracker()
		if !tracker.AdmitMoveId(*move.MoveId, settings.MoveIdDedupeCount) {
			// a repeat of a move this client already handled
			return
		}
		if self.migrating.Load() {
			declineInProgress()
			return
		}
		plan := connect.PlanResidentMove(
			move,
			providerResidentMoveTransports(previous),
			settings,
			tracker,
			time.Now(),
		)
		if plan.Declined {
			self.sendResidentMoveResult(connect.NewResidentMoveDeclined(
				*move.MoveId,
				plan.DeclineReason,
				plan.DeclineIpFamily,
			))
			return
		}
		migration.moveDial = plan.Dial
	}
	if !self.requestPlatformTransportMigrationWith(migration) {
		declineInProgress()
	}
}

// Asks again for the carriers the provide mode wants after a rebuild across
// the provide line kept the old ones, because the new ones did not connect
// within the migrate timeout (an offline device that started providing). The
// old carriers keep carrying the provider meanwhile. The first retry waits
// carrierRebuildRetryTimeout and each one after it twice the one before, up
// to carrierRebuildRetryMaxTimeout, until a rebuild settles. One is pending
// at a time, and the wait holds no migration, so a migration the platform
// asks for meanwhile runs, and builds the carriers the mode wants.
func (self *deviceLocalProvider) retryCarrierRebuild() {
	if self.carrierRebuildRetryTimeout <= 0 {
		return
	}
	self.stateLock.Lock()
	if self.closed || self.carrierRebuildRetryPending {
		self.stateLock.Unlock()
		return
	}
	wait := self.carrierRebuildRetryTimeout
	if 0 < self.carrierRebuildRetryWait {
		wait = self.carrierRebuildRetryWait * 2
	}
	if 0 < self.carrierRebuildRetryMaxTimeout {
		wait = min(wait, max(self.carrierRebuildRetryTimeout, self.carrierRebuildRetryMaxTimeout))
	}
	self.carrierRebuildRetryWait = wait
	self.carrierRebuildRetryPending = true
	self.migrationWorkers.Add(1)
	self.stateLock.Unlock()
	go connect.HandleError(func() {
		defer self.migrationWorkers.Done()
		select {
		case <-self.ctx.Done():
		case <-time.After(wait):
		}
		self.stateLock.Lock()
		self.carrierRebuildRetryPending = false
		unsettled := self.platformTransportFamily != self.familyTransportsWantedWithLock()
		self.stateLock.Unlock()
		if self.ctx.Err() == nil && unsettled {
			self.requestPlatformTransportMigration(time.Now())
		}
	})
}

// A carrier policy migration at `migrateTime`.
func (self *deviceLocalProvider) requestPlatformTransportMigration(migrateTime time.Time) {
	self.requestPlatformTransportMigrationWith(deviceLocalProviderMigration{migrateTime: migrateTime})
}

// Starts one migration worker, false when one is already in flight or the
// provider is closed.
func (self *deviceLocalProvider) requestPlatformTransportMigrationWith(migration deviceLocalProviderMigration) bool {
	self.stateLock.Lock()
	if self.closed || !self.migrating.CompareAndSwap(false, true) {
		self.stateLock.Unlock()
		return false
	}
	self.migrationWorkers.Add(1)
	self.stateLock.Unlock()
	go connect.HandleError(func() {
		defer self.migrationWorkers.Done()
		// a retry is scheduled once this migration no longer runs, so its
		// request is never declined for this one
		retry := false
		defer func() {
			if retry {
				self.retryCarrierRebuild()
			}
		}()
		defer self.migrating.Store(false)
		for {
			attemptedPolicyVersion := self.migratePlatformTransportWithPolicy(migration)
			self.stateLock.Lock()
			currentPolicyVersion := self.transportPolicyVersion
			// a rebuild across the provide line whose new carriers did not
			// connect in time kept the old ones
			unsettled := self.platformTransportFamily != self.familyTransportsWantedWithLock()
			if !unsettled {
				self.carrierRebuildRetryWait = 0
			}
			self.stateLock.Unlock()
			if attemptedPolicyVersion == 0 {
				return
			}
			if attemptedPolicyVersion == currentPolicyVersion {
				retry = unsettled
				return
			}
			// The policy changed while the replacement was pending. Apply the
			// latest policy immediately; do not replay server migration jitter.
			migration = deviceLocalProviderMigration{migrateTime: time.Now()}
		}
	})
	return true
}

// migratePlatformTransport performs the drain's make-before-break at
// `migrateTime`: build a replacement platform transport while the current one
// keeps carrying traffic, wait for the replacement to connect (bounded), then
// close the old transport so its routes drop and traffic continues over the
// replacement. On timeout the replacement is closed and the old transport
// stays: the draining server evicts it, and the reconnect falls back to the
// drain excuse path (CONNECTDRAIN2.md §3.3).
func (self *deviceLocalProvider) migratePlatformTransport(migrateTime time.Time) {
	self.migratePlatformTransportWithPolicy(deviceLocalProviderMigration{
		migrateTime:      migrateTime,
		platformDirected: true,
	})
}

// Runs one migration after its migrate time and returns the policy version it
// built for, zero when it did not run. A replacement the memory budget cannot
// hold beside the old transports never breaks a migration the platform asked
// for: the replacement is closed and the old transports stay until the
// platform's own deadline closes them (MOVE.md §2.2). Only a carrier policy
// change, which nothing else would ever apply, releases the old H3 working
// set first. A move's replacement dials its targets and resolves as
// connect.ResidentMoveDial.Wait decides; a failed move keeps the old
// transports and reports.
func (self *deviceLocalProvider) migratePlatformTransportWithPolicy(migration deviceLocalProviderMigration) uint64 {
	if migration.moveDial != nil {
		// from here on, transports dial as usual: a replacement that stays
		// keeps any preference its arrival recorded
		defer migration.moveDial.Conclude()
	}
	migrateTime := migration.migrateTime
	maxScheduleDelay := self.migrateMaxScheduleDelay
	if maxScheduleDelay <= 0 {
		maxScheduleDelay = connect.DefaultApiMultiClientGeneratorSettings().MigrateMaxScheduleDelay
	}
	if latest := time.Now().Add(maxScheduleDelay); latest.Before(migrateTime) {
		migrateTime = latest
	}
	if wait := time.Until(migrateTime); 0 < wait {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-self.ctx.Done():
			return 0
		case <-timer.C:
		}
	}

	family, installedFamily := false, false
	auth, authVersion, targetMode, modePreferences, policyVersion, platformTransportSettings := func() (
		*connect.ClientAuth,
		uint64,
		connect.TransportMode,
		map[connect.TransportMode]int,
		uint64,
		*connect.PlatformTransportSettings,
	) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		// the shape the provide mode wants, read with the policy version it
		// is built for
		family = self.familyTransportsWantedWithLock()
		installedFamily = self.platformTransportFamily
		auth := *self.auth
		settings := *connect.DefaultPlatformTransportSettings()
		if self.platformTransportSettings != nil {
			settings = *self.platformTransportSettings
		}
		if self.clientLimitBackoff != nil {
			// the replacement holds where its predecessor holds
			settings.ClientLimitBackoff = self.clientLimitBackoff
		}
		settings.ModePreferences = maps.Clone(self.modePreferences)
		targetMode := self.targetMode
		if targetMode == connect.TransportModeNone {
			targetMode = connect.TransportModeAuto
		}
		return &auth,
			self.authVersion,
			targetMode,
			maps.Clone(self.modePreferences),
			self.transportPolicyVersion,
			&settings
	}()
	platformTransportSettings.ModePreferences = modePreferences
	tracker := self.moveTracker()
	// every generation shares the client's move memory
	platformTransportSettings.ResidentMoveTracker = tracker
	// a move's replacement transports dial its targets, each the target of
	// its own family (MOVE.md §5.2)
	platformTransportSettings.ResidentMoveDial = migration.moveDial
	if family && !installedFamily {
		// the group's pinned carriers claim what one carrier left withheld,
		// from before they are built
		self.setFamilyCarriersWithheld(false)
	}
	// whatever generation this leaves installed, the budget withholds what it
	// leaves free; the deferred settle runs after a replaced generation has
	// been joined, so its claims are already released
	defer self.settleFamilyCarriersWithheld()
	var next migratablePlatformTransport
	if self.newPlatformTransport != nil {
		next = self.newPlatformTransport(auth, targetMode, platformTransportSettings)
	} else {
		next = self.newProviderPlatformTransportWithFamily(auth, targetMode, platformTransportSettings, family)
	}
	brokeBeforeMake := false
	madeBeforeBreak := func() bool {
		self.stateLock.Lock()
		previous := self.platformTransport
		self.stateLock.Unlock()
		if previous == nil || canMakeBeforeBreak(next, previous) {
			return true
		}
		if migration.platformDirected {
			// make-before-break or nothing: the old transports keep carrying
			// until the platform closes them, and their own reconnect runs
			return false
		}
		// A second full H3 working set would escape the shared memory cap.
		// H1 transitions use Connect's bounded handoff and keep the old route;
		// only a budget-blocked H3-to-H3-family policy change breaks first, so
		// the policy is applied at all.
		closeMigratablePlatformTransportAndWait(previous)
		brokeBeforeMake = true
		return true
	}()
	if !madeBeforeBreak {
		closeMigratablePlatformTransportAndWait(next)
		if migration.moveDial != nil && migration.moveDial.Strict() {
			self.sendResidentMoveResult(connect.NewResidentMoveDeclined(
				migration.moveDial.MoveId(),
				protocol.ResidentMoveReason_ResidentMoveReasonMemoryBudget,
				0,
			))
		}
		return policyVersion
	}
	installNext := func() (migratablePlatformTransport, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil, false
		}
		// Token refresh can race replacement construction/connection. Reapply
		// the current immutable auth while holding the same lock used by
		// SetByJwt and the swap; a later refresh therefore updates next, while
		// an earlier one cannot be overwritten by the captured stale auth.
		if authVersion != self.authVersion {
			next.SetAuth(self.auth)
		}
		previous := self.platformTransport
		self.platformTransport = next
		self.platformTransportFamily = family
		self.platformTransportChangedWithLock()
		return previous, true
	}

	connectTimeout := self.migrateConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = connect.DefaultApiMultiClientGeneratorSettings().MigrateConnectTimeout
	}
	if migration.moveDial != nil {
		self.moveProviderPlatformTransport(migration, next, connectTimeout, installNext, tracker)
		return policyVersion
	}

	connectTimer := time.NewTimer(connectTimeout)
	defer connectTimer.Stop()
	for {
		notify := next.ConnectedNotify()
		if next.IsConnected() {
			break
		}
		select {
		case <-self.ctx.Done():
			closeMigratablePlatformTransportAndWait(next)
			return policyVersion
		case <-notify:
		case <-connectTimer.C:
			if brokeBeforeMake {
				// The old full-H3 carrier is already closed to honor the memory
				// cap. Keep the replacement installed so its owned reconnect loop
				// continues instead of leaving a closed source as current.
				if _, installed := installNext(); !installed {
					closeMigratablePlatformTransportAndWait(next)
				}
				return policyVersion
			}
			// the replacement did not come up; keep the old transport
			closeMigratablePlatformTransportAndWait(next)
			return policyVersion
		}
	}

	previous, installed := installNext()
	if !installed {
		closeMigratablePlatformTransportAndWait(next)
		return policyVersion
	}
	if previous != nil && !brokeBeforeMake {
		closeMigratablePlatformTransportAndWait(previous)
	}
	return policyVersion
}

// Resolves one move's replacement (MOVE.md §5.2): an advisory move swaps once
// a moved transport arrived at its target and otherwise keeps the old
// transports, holding the failed targets and reporting; a compulsory move
// swaps once the replacement connects at all -- through its targets or, after
// they failed, by name -- waiting no later than the close time.
func (self *deviceLocalProvider) moveProviderPlatformTransport(
	migration deviceLocalProviderMigration,
	next migratablePlatformTransport,
	connectTimeout time.Duration,
	installNext func() (migratablePlatformTransport, bool),
	tracker *connect.ResidentMoveTracker,
) {
	dial := migration.moveDial
	startTime := time.Now()
	if !migration.closeTime.IsZero() {
		// the platform closes the old transports at the close time, so
		// waiting past it keeps nothing
		if untilClose := time.Until(migration.closeTime); 0 < untilClose && untilClose < connectTimeout {
			connectTimeout = untilClose
		}
	}
	resolution := dial.Wait(self.ctx, next, connectTimeout)
	failureReport := func() *protocol.ResidentMoveResult {
		if failure, ok := dial.Failure(); ok {
			return connect.NewResidentMoveFailed(dial.MoveId(), failure)
		}
		if resolution == connect.ResidentMoveResolutionTimedOut {
			return connect.NewResidentMoveFailed(dial.MoveId(), connect.ResidentMoveFailure{
				Reason:  protocol.ResidentMoveReason_ResidentMoveReasonConnectTimeout,
				Elapsed: time.Since(startTime),
			})
		}
		return nil
	}
	switch resolution {
	case connect.ResidentMoveResolutionCanceled:
		closeMigratablePlatformTransportAndWait(next)
		return
	case connect.ResidentMoveResolutionConnected:
	default:
		// keep the old transports: they still carry the client
		closeMigratablePlatformTransportAndWait(next)
		if report := failureReport(); report != nil {
			self.sendResidentMoveResult(report)
		}
		return
	}
	previous, installed := installNext()
	if !installed {
		closeMigratablePlatformTransportAndWait(next)
		return
	}
	if dial.Arrived() {
		tracker.NoteMoved(time.Now())
	}
	// Only now break the old routes. Until this close the route manager can
	// carry traffic over both generations.
	if previous != nil {
		closeMigratablePlatformTransportAndWait(previous)
	}
	if !dial.Arrived() {
		// a compulsory move that connected by name: a target that failed is
		// still reported
		if report := failureReport(); report != nil {
			self.sendResidentMoveResult(report)
		}
	}
}

// SetTransportPolicy applies a provider carrier policy make-before-break. A
// duplicate policy is a no-op; a change racing resident migration is replayed
// once after that migration reaches a terminal state.
func (self *deviceLocalProvider) SetTransportPolicy(
	targetMode connect.TransportMode,
	modePreferences map[connect.TransportMode]int,
) {
	self.stateLock.Lock()
	if self.closed {
		self.stateLock.Unlock()
		return
	}
	if self.targetMode == targetMode && maps.Equal(self.modePreferences, modePreferences) {
		self.stateLock.Unlock()
		return
	}
	self.targetMode = targetMode
	self.modePreferences = maps.Clone(modePreferences)
	self.transportPolicyVersion += 1
	self.stateLock.Unlock()
	self.requestPlatformTransportMigration(time.Now())
}

func (self *deviceLocalProvider) Client() *connect.Client {
	return self.client
}

// Reports whether the current provider carrier has registered at least one
// route. Migration swaps the carrier under stateLock, so the external status
// read occurs only after the current generation has been captured.
func (self *deviceLocalProvider) IsConnected() bool {
	self.stateLock.Lock()
	if self.closed {
		self.stateLock.Unlock()
		return false
	}
	platformTransport := self.platformTransport
	self.stateLock.Unlock()
	return platformTransport != nil && platformTransport.IsConnected()
}

// Reads the current transport generation and whether the provider is closed,
// with a channel that closes on the next install of another generation or on
// the close. The three are read in one locked scope, so no install or close
// can slip between the read and a wait on the channel. The channel is nil on a
// provider built without a monitor.
func (self *deviceLocalProvider) platformTransportNotify() (migratablePlatformTransport, bool, <-chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	var notify <-chan struct{}
	if self.platformTransportMonitor != nil {
		notify = self.platformTransportMonitor.NotifyChannel()
	}
	return self.platformTransport, self.closed, notify
}

// Wakes the watches of the connected state after an install or the close.
// Must be called with stateLock, in the scope of the change.
func (self *deviceLocalProvider) platformTransportChangedWithLock() {
	if self.platformTransportMonitor != nil {
		self.platformTransportMonitor.NotifyAll()
	}
}

func (self *deviceLocalProvider) LocalUserNat() *connect.LocalUserNat {
	return self.localUserNat
}

func (self *deviceLocalProvider) SetByJwt(byJwt string) {
	extender, changed := self.setAuthByJwt(byJwt)
	if changed && extender != nil {
		extender.tokenChanged()
	}
}

// Installs the token on the provider's transports, and answers the running extender
// role, which reads it at its next post. False once the provider is closed.
func (self *deviceLocalProvider) setAuthByJwt(byJwt string) (*deviceLocalExtender, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, false
	}
	info := connect.ClientInfoFromContext(self.ctx)
	if self.auth != nil {
		info = self.auth.ClientInfo
	}
	if self.api != nil {
		info = self.api.connectClientInfo()
	}
	auth := &connect.ClientAuth{
		ByJwt:      byJwt,
		InstanceId: self.instanceId,
		AppVersion: self.appVersion,
		ClientInfo: info, StreamLeaseVersion: 1,
		// the declaration follows the provide mode, never the token
		ProvideIntent: provideModeIncludesPublic(self.provideMode),
	}
	self.auth = auth
	self.authVersion += 1
	if self.clientOob != nil {
		self.clientOob.SetByJwt(byJwt)
	}
	self.platformTransport.SetAuth(auth)
	return self.extender, true
}

func closeMigratablePlatformTransportAndWait(transport migratablePlatformTransport) {
	if transport == nil {
		return
	}
	transport.Close()
	if joiningTransport, ok := transport.(interface {
		CloseAndWait(context.Context) error
	}); ok {
		_ = joiningTransport.CloseAndWait(context.Background())
	}
}

func (self *deviceLocalProvider) closeCompletion() chan struct{} {
	self.closeDoneOnce.Do(func() {
		self.closeDone = make(chan struct{})
	})
	return self.closeDone
}

// Requests callback-safe provider shutdown. The asynchronous join owns all
// migration, transport, client, OOB and NAT completion.
func (self *deviceLocalProvider) Close() {
	done := self.closeCompletion()
	self.closeOnce.Do(func() {
		self.stateLock.Lock()
		self.closed = true
		self.platformTransportChangedWithLock()
		platformTransport := self.platformTransport
		// the role is joined by the asynchronous close below, since it closes
		// a libp2p host and a listening server
		extender := self.extender
		self.extender = nil
		self.stateLock.Unlock()
		// nothing may attest in this provider's name once it is gone. The
		// clear waits out an install in flight, since both are made under the
		// attestor lock, and it clears this provider's own attestor only
		self.updateProbeAttestor()
		if extender != nil {
			self.migrationWorkers.Add(1)
			go connect.HandleError(func() {
				defer self.migrationWorkers.Done()
				extender.Close()
			})
		}
		if self.cancel != nil {
			self.cancel()
		}
		if platformTransport != nil {
			platformTransport.Close()
		}
		if self.client != nil {
			// no webrtc extender dial signals through a client that is closing
			// (connect/EXTENDER.md S8); another device's client stays
			self.networkSpace.clearExtenderWebRtcDialClient(self.client.WebRtcManager())
			self.client.Close()
		}
		if self.localUserNat != nil {
			self.localUserNat.Close()
		}
	})
	self.joinOnce.Do(func() {
		go func() {
			self.migrationWorkers.Wait()
			self.stateLock.Lock()
			platformTransport := self.platformTransport
			// read after the migration workers have drained, so a generation
			// built by the last migration is covered too
			egressStandbyStrategy := self.egressStandbyStrategy
			self.stateLock.Unlock()
			closeMigratablePlatformTransportAndWait(platformTransport)
			if egressStandbyStrategy != nil {
				// after the transports that dial with it are joined (J4)
				egressStandbyStrategy.Close()
			}
			if self.client != nil {
				_ = self.client.CloseAndWait(context.Background())
			}
			if self.clientOob != nil {
				_ = self.clientOob.CloseAndWait(context.Background())
			}
			if self.localUserNat != nil {
				_ = self.localUserNat.CloseAndWait(context.Background())
			}
			close(done)
		}()
	})
}

// Joins every provider-owned worker. External device owners use this after
// callback-safe Close has detached the provider from routing.
func (self *deviceLocalProvider) CloseAndWait(ctx context.Context) error {
	done := self.closeCompletion()
	self.Close()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		select {
		case <-done:
			return nil
		default:
			return ctx.Err()
		}
	}
}

// Clone mutable settings containers, retaining explicit shared-budget
// pointers until the constructing owner replaces them with its own budgets.
func cloneDeviceClientSettings(settings *connect.ClientSettings) *connect.ClientSettings {
	if settings == nil {
		return nil
	}
	clientSettings := *settings
	if clientSettings.EncryptionSettings != nil {
		encryptionSettings := *clientSettings.EncryptionSettings
		clientSettings.EncryptionSettings = &encryptionSettings
	}
	// copy the buffer settings structs too, so a caller-specific budget
	// assignment (the provider pair, the window client stamps) never mutates
	// the caller's structs through the alias. the budget pointers inside
	// carry over, preserving sharing until a caller overwrites them.
	if clientSettings.SendBufferSettings != nil {
		sendBufferSettings := *clientSettings.SendBufferSettings
		clientSettings.SendBufferSettings = &sendBufferSettings
	}
	if clientSettings.ReceiveBufferSettings != nil {
		receiveBufferSettings := *clientSettings.ReceiveBufferSettings
		clientSettings.ReceiveBufferSettings = &receiveBufferSettings
	}
	if clientSettings.ForwardBufferSettings != nil {
		forwardBufferSettings := *clientSettings.ForwardBufferSettings
		clientSettings.ForwardBufferSettings = &forwardBufferSettings
	}
	if clientSettings.ContractManagerSettings != nil {
		contractManagerSettings := *clientSettings.ContractManagerSettings
		clientSettings.ContractManagerSettings = &contractManagerSettings
	}
	if clientSettings.WebRtcSettings != nil {
		webRtcSettings := *clientSettings.WebRtcSettings
		clientSettings.WebRtcSettings = &webRtcSettings
	}
	return &clientSettings
}

// C16 on the provider client of a device that hosts (sidecar §4.6's C16, §17.6, D-BRIDGE-5; BRIDGE-M8-01): the sticky
// Required latch, so a peer that has sealed carries no plaintext application frame either way for the life of its
// contract and a host's replies to it are sealed too, and the verified peer key the hook's Sealed row and its principal
// check read. Opportunistic stays for the provider's public role, so a peer that never seals is served as today. Both
// act only while hosting is true, from the network's first forwarding role on, so the provider of a network without
// Sidecar serves as it did before there was one; nil hosting is a provider that never hosts.
func applyDeviceBridgeHostingEncryption(encryptionSettings *connect.EncryptionSettings, hosting *atomic.Bool) {
	if hosting == nil || encryptionSettings == nil {
		return
	}
	encryptionSettings.StickyRequiredWhile = hosting
	encryptionSettings.StickyRequired = true
	encryptionSettings.ExposeVerifiedPeerClientKey = true
}

// Install owner-local defaults and API fetchers only at the client boundary.
func newDeviceClientSettings(
	settings *connect.ClientSettings,
	apiUrl string,
	clientStrategy *connect.ClientStrategy,
) *connect.ClientSettings {
	clientSettings := cloneDeviceClientSettings(settings)
	if clientSettings == nil {
		clientSettings = connect.DefaultClientSettings()
	}
	// A caller may intentionally provide a partial ClientSettings override.
	// Provider memory sizing dereferences these nested settings before
	// connect.NewClient fills defaults, so complete only the missing pieces
	// here while preserving every supplied value and pointer-sharing choice.
	defaults := connect.DefaultClientSettings()
	if clientSettings.SendBufferSettings == nil {
		sendBufferSettings := *defaults.SendBufferSettings
		clientSettings.SendBufferSettings = &sendBufferSettings
	}
	if clientSettings.ReceiveBufferSettings == nil {
		receiveBufferSettings := *defaults.ReceiveBufferSettings
		clientSettings.ReceiveBufferSettings = &receiveBufferSettings
	}
	if clientSettings.WebRtcSettings == nil {
		webRtcSettings := *defaults.WebRtcSettings
		clientSettings.WebRtcSettings = &webRtcSettings
	}
	// a client whose egress is a proxy opens no p2p stream: ice would gather
	// this host's candidates, hand them to the peer and carry the stream over
	// this host's udp, outside the proxy (connect#227, owner 2026-11-18). Its
	// peers stay on the platform transport, which goes through the proxy. And
	// the platform sees its transports at the proxy's address, which is not
	// this host's, so it keeps them out of the process's provider-local guard,
	// where they would replace this host's own public address. The settings
	// are this client's own copy.
	if clientStrategy != nil && clientStrategy.ConnectSettings().ProxySettings != nil {
		clientSettings.WebRtcSettings.DisablePeerConnections = true
		clientSettings.SkipObservedAddresses = true
	}
	// Install the default out-of-band peer-key cross-check when none
	// is configured. Callers who want to disable the check can set a
	// no-op NewPeerClientPublicKeyFetcher in their settings.
	if clientSettings.EncryptionSettings != nil &&
		clientSettings.EncryptionSettings.NewPeerClientPublicKeyFetcher == nil {
		clientSettings.EncryptionSettings.NewPeerClientPublicKeyFetcher = func(peerId connect.Id) func(context.Context) ([]byte, error) {
			url := fmt.Sprintf("%s/key/%s", apiUrl, peerId)
			return func(fetchCtx context.Context) ([]byte, error) {
				r, err := connect.HttpGetWithStrategy(
					fetchCtx,
					clientStrategy,
					url,
					"",
					&connect.GetClientKeyResult{},
					connect.NewNoopApiCallback[*connect.GetClientKeyResult](),
				)
				if err != nil {
					return nil, err
				}
				return r.PublicKey, nil
			}
		}
	}

	// a caller's own history fetcher is kept as the one the sessions use
	callerHistoryFetcher := clientSettings.EncryptionSettings != nil &&
		(clientSettings.EncryptionSettings.NewPeerClientKeyHistoryFetcher != nil ||
			clientSettings.EncryptionSettings.NewPeerClientKeyHistoryResultFetcher != nil)

	// Install the signed-identity resolver when none is configured. Unlike the
	// cross-check above this one is enforcing under `EncryptionModeRequired`:
	// it withholds the session cipher until the contract-supplied identity key
	// is corroborated against evidence the operator signed, and a verified
	// disagreement is terminal for that peer. See connect/DESIGNNOTES3.
	if clientSettings.EncryptionSettings != nil &&
		clientSettings.EncryptionSettings.NewPeerClientKeyHistoryFetcher == nil {
		clientSettings.EncryptionSettings.NewPeerClientKeyHistoryFetcher = func(peerId connect.Id) func(context.Context) ([][]byte, error) {
			// asks for registration v2, as connect's own fetchers do
			url := fmt.Sprintf("%s/key/%s/history?%s", apiUrl, peerId, connect.ClientKeyHistoryRegistrationV2Query)
			return func(fetchCtx context.Context) ([][]byte, error) {
				r, err := connect.HttpGetWithStrategy(
					fetchCtx,
					clientStrategy,
					url,
					"",
					&connect.GetClientKeyHistoryResult{},
					connect.NewNoopApiCallback[*connect.GetClientKeyHistoryResult](),
				)
				if err != nil {
					// an availability failure, never evidence of substitution
					return nil, err
				}
				return r.History, nil
			}
		}
	}

	// The same resolver as the whole answer, which a PQ-on client asks to
	// carry the platform's post-quantum attestation of the history's head,
	// and the strategy's platform-auth policy, which checks it (G6, connect
	// PLATFORM-AUTH.md §11). The sessions use it in place of the one above.
	if clientSettings.EncryptionSettings != nil && !callerHistoryFetcher {
		clientSettings.EncryptionSettings.NewPeerClientKeyHistoryResultFetcher = connect.NewApiPeerClientKeyHistoryResultFetcher(apiUrl, clientStrategy)
	}
	if clientSettings.EncryptionSettings != nil &&
		clientSettings.EncryptionSettings.PlatformAuthPolicy == nil &&
		clientStrategy != nil {
		clientSettings.EncryptionSettings.PlatformAuthPolicy = clientStrategy.PlatformAuthPolicy()
	}

	// Install the post-quantum identity listing when none is configured, as
	// connect.NewOperatorClientSettings does: under `EncryptionModeRequired` a
	// session seals only once it holds the platform's listing for the peer's
	// Ed25519 key, and checks the post-quantum key listed beside it
	// (connect/PQ-IDENTITY.md). A failed read is retried, never read as "no key".
	if clientSettings.EncryptionSettings != nil &&
		clientSettings.EncryptionSettings.NewPeerClientKeyListingFetcher == nil {
		clientSettings.EncryptionSettings.NewPeerClientKeyListingFetcher = connect.NewApiPeerClientKeyListingFetcher(apiUrl, clientStrategy)
	}

	return clientSettings
}

// All destination generations reuse the device's durable ratchet. Copy the
// encryption options before attaching it; never mutate shared defaults.
func shareDevicePeerKeyPinStore(client, device *connect.ClientSettings) {
	if device.EncryptionSettings == nil {
		return
	}
	if client.EncryptionSettings == nil {
		client.EncryptionSettings = connect.DefaultEncryptionSettings()
	}
	encryption := *client.EncryptionSettings
	encryption.PeerClientKeyPinStore = device.EncryptionSettings.PeerClientKeyPinStore
	client.EncryptionSettings = &encryption
}

// setExtenderEnabled starts or stops the provider extender role (G2). It is
// called after every provide change and after the setting of F3 changes, and
// is a no-op when the role is already in the requested state or when this
// build carries none (G1).
//
// A role that was asked for and could not be built records why, which the
// status reports as the start error of N3 until the role is asked for again
// or no longer asked for.
func (self *deviceLocalProvider) setExtenderEnabled(enabled bool) {
	self.extenderLock.Lock()
	defer self.extenderLock.Unlock()
	if !enabled {
		// a role asked for again later starts as a new one does
		self.extenderActivatorState = nil
	}
	running := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.extender != nil
	}()
	self.setExtenderEnabledWithLock(enabled)
	if !enabled && running && self.networkSpace != nil {
		// turned off: a role asked for again, in this process or the next, is the
		// user's and posts at once, so nothing continues from what this one saved
		// as it closed
		self.extenderSavedActivationsSpent = true
		if activationsFile := self.networkSpace.extenderActivationsFile(); activationsFile != "" {
			if err := os.Remove(activationsFile); err != nil && !os.IsNotExist(err) {
				self.networkSpace.logger().Infof("[extender]provide remove saved activations err = %s\n", err)
			}
		}
	}
}

// Replaces a role that asked for it: its server ended, or its tcp carrier stayed
// lost (G2). A role that is no longer the one running was stopped or replaced
// since it asked, and a setting that turned the role off meanwhile stands. The
// wait before the next ask doubles while the replacements do not last, so a role
// that ends at once is not rebuilt in a loop.
func (self *deviceLocalProvider) restartExtender(role *deviceLocalExtender) {
	self.extenderLock.Lock()
	defer self.extenderLock.Unlock()

	current, closed := func() (*deviceLocalExtender, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.extender, self.closed
	}()
	if closed || current != role {
		return
	}
	if extenderProvideRestartStableTimeout <= time.Since(self.extenderStartTime) {
		self.extenderRestartJitter = 0
	} else {
		self.extenderRestartJitter = min(
			max(2*self.extenderRestartJitter, extenderProvideRestartMinJitter),
			extenderProvideRestartMaxJitter,
		)
	}
	self.setExtenderEnabledWithLock(false)
	// what its activation was holding outlives it, so a fleet whose roles are
	// replaced together does not post together. It is closed by now, so what it
	// hands over is settled. A role that never got as far as activating leaves what
	// it was handed.
	if activatorState := role.activatorState(); activatorState != nil {
		self.extenderActivatorState = activatorState
	}
	self.setExtenderEnabledWithLock(true)
	// the watch of the status holds the old role's channel (F3)
	if self.extenderRoleChanged != nil {
		self.extenderRoleChanged()
	}
}

// Replaces a role whose key the operator refused as another network's (C2c)
// with one on a key of this network's own, when the space makes one
// (NetworkSpace.renewExtenderKeyForNetwork); otherwise the refusal stands in the
// status and the role goes on as it was. The new role starts as a new process
// does: what the old one's activation held is another identity's, and the new
// key has no record to wait on. A role that is no longer the one running was
// stopped or replaced since it asked, and a setting that turned the role off
// meanwhile stands.
func (self *deviceLocalProvider) renewExtenderKey(role *deviceLocalExtender) {
	self.extenderLock.Lock()
	defer self.extenderLock.Unlock()

	current, closed := func() (*deviceLocalExtender, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.extender, self.closed
	}()
	if closed || current != role || self.networkSpace == nil {
		return
	}
	networkId := extenderKeyNetworkIdOfJwt(self.byJwt())
	if self.networkSpace.renewExtenderKeyForNetwork(networkId, role.identityPublicKey(), role.now()) == nil {
		self.networkSpace.logger().Infof(
			"[extender]provide the operator refused this extender's key as another network's, and the space makes no other key for it now\n")
		return
	}
	self.networkSpace.logger().Infof(
		"[extender]provide the operator refused this extender's key as another network's: the role starts again on a key of this network's own\n")
	self.setExtenderEnabledWithLock(false)
	self.extenderActivatorState = nil
	self.setExtenderEnabledWithLock(true)
	// the watch of the status holds the old role's channel (F3)
	if self.extenderRoleChanged != nil {
		self.extenderRoleChanged()
	}
}

func (self *deviceLocalProvider) setExtenderEnabledWithLock(enabled bool) {
	current, closed := func() (*deviceLocalExtender, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.extender, self.closed
	}()
	if closed || !extenderProvideSupported || !extenderProvideRoleEnabled {
		// ios, android and js carry no role at all (G1)
		enabled = false
	}
	if proxySettings, _ := self.networkSpace.egressProxy(); proxySettings != nil {
		// the role binds and forwards on this host, outside the proxy every
		// other egress of the space takes: a proxied space never runs it, as
		// the device already decides (extenderProvideProviding)
		enabled = false
	}
	if !enabled {
		// nothing is asked for, so nothing failed to start
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.extender = nil
			self.extenderStartError = ""
		}()
		if current != nil {
			current.Close()
		}
		return
	}
	if current != nil {
		return
	}

	settings, err := self.extenderSettings()
	if err != nil {
		self.setExtenderStartError(err)
		return
	}
	// the first role of a process only (extenderSavedActivationsSpent)
	settings.ContinueFromSavedActivations = !self.extenderSavedActivationsSpent
	self.extenderSavedActivationsSpent = true
	self.extenderStartTime = time.Now()
	extender, err := newDeviceLocalExtender(self.ctx, settings)
	if err != nil {
		self.setExtenderStartError(err)
		return
	}
	installed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return false
		}
		self.extender = extender
		self.extenderStartError = ""
		return true
	}()
	if !installed {
		// the provider closed while the role was being built
		extender.Close()
	}
}

func (self *deviceLocalProvider) setExtenderStartError(err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return
	}
	self.extenderStartError = err.Error()
}

// The role's settings for this space and this device (G2, G3), or an error
// when there is nothing to run: a device with no space, or a space with no
// identity to activate under, since an extender whose key changed on every
// launch would be revoked as fast as it activates. The identity is the space's (B1): its persisted `.extender_key`,
// the seed an embedder supplied through the device's key material, or one the
// space generated, which the embedder can read back and keep.
func (self *deviceLocalProvider) extenderSettings() (*deviceLocalExtenderSettings, error) {
	networkSpace := self.networkSpace
	if networkSpace == nil {
		return nil, errors.New("the device has no network space")
	}
	// the key of the network this device activates for, which is a key the
	// space made for it when the operator refused `.extender_key` as another
	// network's (C2c)
	networkSpace.setExtenderKeyNetwork(extenderKeyNetworkIdOfJwt(self.byJwt()))
	identityKeySeed := networkSpace.extenderIdentityKeySeed()
	if len(identityKeySeed) == 0 {
		return nil, errors.New("the network space has no extender identity")
	}

	// the relay's forward dial is the device's own egress: the extender
	// narrows it by the client's family itself (A7, G2). A space whose egress
	// is a proxy never runs the role (setExtenderEnabledWithLock); a proxy is
	// still left out here, as it is from the role's activations (C2): the
	// operator proved this host's address, and a proxy can't keep the client's
	// family
	connectSettings := *connect.DefaultConnectSettings()
	if self.clientStrategySettings != nil {
		connectSettings = self.clientStrategySettings.ConnectSettings
	}
	connectSettings.ProxySettings = nil
	if self.dialContextSettings != nil {
		connectSettings.DialContextSettings = self.dialContextSettings
	}
	// a client names where the relay forwards to, and the name resolves on
	// this host, so every forward socket is judged before it connects: an
	// address that is not public, or is this host's own or on its links, is
	// refused (connect docs/IP_SECURITY.md §2.2.4). A dial the host supplies
	// itself (dialContextSettings, a test harness seam) is the host's
	connectSettings.DialControl = extenderForwardDialControl(connectSettings.DialControl)
	// the datagram relay's udp sockets: the same control and resolver as the
	// stream forward's
	packetDialer := &net.Dialer{
		Resolver: connectSettings.Resolver,
		Control:  connectSettings.DialControl,
	}

	settings := &deviceLocalExtenderSettings{
		Log:                    networkSpace.logger(),
		NetworkSpace:           networkSpace,
		AllowedHosts:           networkSpace.extenderAllowedHosts(),
		IdentityKeySeed:        identityKeySeed,
		TcpPort:                connect.ExtenderTcpPort,
		UdpPort:                connect.ExtenderQuicPort,
		DnsPort:                connect.ExtenderDnsPort,
		DnsPrivilegedPort:      self.extenderDnsPrivilegedPort,
		WebRtcCarrier:          self.extenderWebRtc,
		SignalingManager:       self.signalingManager,
		DnsTld:                 connect.DefaultDnsTld,
		ApiUrlV4:               networkSpace.GetApiUrlV4(),
		ApiUrlV6:               networkSpace.GetApiUrlV6(),
		ApiUrl:                 networkSpace.apiUrl,
		HelloUrl:               networkSpace.apiUrl,
		ByJwt:                  self.byJwt,
		TokenRefusal:           self.extenderTokenRefusal,
		ClientStrategySettings: self.clientStrategySettings,
		DialContext:            connectSettings.DialContext,
		DialPacketContext:      packetDialer.DialContext,
		Restart:                self.restartExtender,
		RenewKey:               self.renewExtenderKey,
		RestartJitter:          self.extenderRestartJitter,
		ActivatorState:         self.extenderActivatorState,
		ActivationsFile:        networkSpace.extenderActivationsFile(),
	}
	settings.MeasurementsEnabled = self.extenderMeasurementsEnabled
	settings.PortMapping = self.extenderPortMapping != nil && self.extenderPortMapping()
	if self.extenderSettingsConfigure != nil {
		self.extenderSettingsConfigure(settings)
	}
	return settings, nil
}

// The manager the extender role's webrtc carrier answers offers on: this
// provider's client's, which is the client the activation is posted under and
// so the client the operator names in the record as the rendezvous
// (connect/EXTENDER.md S8). Nil while there is no client.
func (self *deviceLocalProvider) signalingManager() *connect.WebRtcManager {
	if client := self.Client(); client != nil {
		return client.WebRtcManager()
	}
	return nil
}

// Applies the device's measurements setting, as it stands now, to the running
// role at once (lag.dev/PLAN.md C4). Taken with the role's start and stop, so a
// role being built is given the change once it stands; a role built later reads
// the setting as it starts. The setting is read here rather than passed: of two
// changes made at once, the one stored first may be applied last.
func (self *deviceLocalProvider) applyExtenderMeasurementsEnabled() {
	self.extenderLock.Lock()
	defer self.extenderLock.Unlock()
	extender := func() *deviceLocalExtender {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.extender
	}()
	if extender != nil && self.extenderMeasurementsEnabled != nil {
		extender.setMeasurementsEnabled(self.extenderMeasurementsEnabled())
	}
}

// Applies the router port mapping setting to the running role (connect
// EXTENDER.md S10): a role that maps otherwise than the setting now says is
// replaced at once, which removes what its router forwards when the setting
// turns off, and asks the router when it turns on. The new role starts as a new
// process does, every family due, since a family the operator refused for want
// of a reachable port is what the setting changes. Taken with the role's start
// and stop, so a role being built reads the setting once it stands.
func (self *deviceLocalProvider) setExtenderPortMapping(portMapping bool) {
	self.extenderLock.Lock()
	defer self.extenderLock.Unlock()
	current, closed := func() (*deviceLocalExtender, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.extender, self.closed
	}()
	if closed || current == nil || current.portMappingEnabled() == portMapping {
		return
	}
	self.setExtenderEnabledWithLock(false)
	self.extenderActivatorState = nil
	self.setExtenderEnabledWithLock(true)
	// the watch of the status holds the old role's channel (F3)
	if self.extenderRoleChanged != nil {
		self.extenderRoleChanged()
	}
}

// The client jwt of this provider, read at each activation and at each ping
// report so a refresh is picked up by the next one (G3, GEOMAP §2.5).
func (self *deviceLocalProvider) byJwt() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.auth == nil {
		return ""
	}
	return self.auth.ByJwt
}

// Lets this provider attest its probes while it provides (DESIGNNOTES4.md §1
// and GEOMAP §2.5 of connect), with configure, when set, adjusting the
// reporter's settings before each is built. The device calls it once, after
// the provider is built, unless the device is hosted. Nothing is installed
// until the provide mode leaves none.
func (self *deviceLocalProvider) enableProbeAttestor(
	log connect.Logger,
	configure func(settings *connect.ExtenderPingReporterSettings),
) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.probeAttestorEnabled = true
		self.probeAttestorLog = log
		self.pingReporterConfigure = configure
	}()
	self.updateProbeAttestor()
}

// Brings the attestor in line with the provide mode (connect/DESIGNNOTES4.md
// §1 constraint 2, GEOMAP §2.5). While this provider provides in any mode, the
// space's network client attests its probes under this provider's client id
// and client key, and this provider reports them to the operator itself,
// batched, under its own client credential; once the mode returns to none, or
// the provider closes, the attestor comes off the space and the reporter is
// joined by the provider's join. A space with no network client yet keeps the
// pair for the first one a settings change builds (K6).
//
// Transitions are serialized by the attestor lock and each reads the mode
// afresh, so whichever runs last leaves the space as the mode is then, and a
// close cannot land between an install's read and its write. The space is
// called under the attestor lock only, never under the state lock.
func (self *deviceLocalProvider) updateProbeAttestor() {
	self.attestorLock.Lock()
	defer self.attestorLock.Unlock()

	install := false
	var log connect.Logger
	var configure func(settings *connect.ExtenderPingReporterSettings)
	var clearedAttestor *connect.ExtenderProbeAttestor
	var clearedPingReporter *connect.ExtenderPingReporter
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		attesting := self.probeAttestorEnabled && !self.closed && self.provideMode != ProvideModeNone
		switch {
		case attesting && self.probeAttestor == nil:
			install = true
			log = self.probeAttestorLog
			configure = self.pingReporterConfigure
		case !attesting && self.probeAttestor != nil:
			clearedAttestor = self.probeAttestor
			clearedPingReporter = self.pingReporter
			self.probeAttestor = nil
			self.pingReporter = nil
		}
	}()

	if clearedAttestor != nil {
		// clears this provider's own attestor only: of two devices sharing a
		// space, the other's stays
		self.networkSpace.clearExtenderProbeAttestor(clearedAttestor)
		// joined by the provider's join, so a close requested from a callback
		// never waits on a post in flight; what the reporter still held is a
		// measurement, dropped rather than posted on the way out
		self.migrationWorkers.Add(1)
		go connect.HandleError(func() {
			defer self.migrationWorkers.Done()
			clearedPingReporter.Close()
		})
		return
	}
	if !install || self.networkSpace == nil || self.client == nil {
		return
	}
	keyManager := self.client.ClientKeyManager()
	if keyManager == nil {
		return
	}

	reporterSettings := connect.DefaultExtenderPingReporterSettings()
	reporterSettings.Log = log
	reporterSettings.ApiUrl = self.networkSpace.apiUrl
	// a getter, so the refresh SetByJwt hands the transports reaches the
	// next report as well
	reporterSettings.ByJwt = self.byJwt
	reporterSettings.TokenRefusal = self.extenderTokenRefusal
	// the space's strategy, which every other api call of this provider takes
	reporterSettings.ClientStrategy = self.clientStrategy
	if configure != nil {
		configure(reporterSettings)
	}
	pingReporter := connect.NewExtenderPingReporter(self.ctx, reporterSettings)
	attestor := connect.NewExtenderProbeProviderAttestor(self.client.ClientId(), keyManager.Sign)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.probeAttestor = attestor
		self.pingReporter = pingReporter
	}()
	self.networkSpace.setExtenderProbeAttestor(attestor, pingReporter)
}

// The provider extender status (F3). A provider with no role reports a
// disabled status, carrying why the role did not start when it was asked to
// (N3).
func (self *deviceLocalProvider) extenderProvideStatus() *ExtenderProvideStatus {
	self.stateLock.Lock()
	extender := self.extender
	startError := self.extenderStartError
	self.stateLock.Unlock()
	if extender == nil && startError != "" {
		status := disabledExtenderProvideStatus()
		status.StartError = startError
		return status
	}
	return extender.status()
}

// The relayed traffic of the running role (O2), nil while there is none.
func (self *deviceLocalProvider) extenderStats() *ExtenderStats {
	self.stateLock.Lock()
	extender := self.extender
	self.stateLock.Unlock()
	return extender.stats()
}

// A channel armed at the instant of the read, so a consumer is woken when the
// running role's status changes.
func (self *deviceLocalProvider) extenderStatusUpdate() chan struct{} {
	self.stateLock.Lock()
	extender := self.extender
	self.stateLock.Unlock()
	return extender.statusUpdate()
}
