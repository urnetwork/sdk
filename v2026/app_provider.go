//go:build !js && !ios_extension

// The macOS app's own provider (docs/MACOS-APP-PROVIDER.md).
//
// While the VPN is off, the app runs the install's client as a provider-only
// device, the way the Windows service runs one while it has no tunnel
// session. When the VPN connects, the packet tunnel extension takes the client
// and runs the provider inside the tunnel; when the VPN disconnects, the app
// takes it back. iOS keeps the provider in the extension, its only background
// runtime, and does not use this.
//
// One client per install. The app and the extension are separate processes,
// and they take turns through the client lease (client_lease.go): a device is
// built only under a hold on the lease, and the hold ends only once that
// device's close has completed. The app never asks for the client: it takes the
// lease when the VPN is off and the lease is free, and it gives the lease up
// when the tunnel asks, when the app's VPN manager wants the tunnel, or when
// the VPN status says the tunnel is starting.
//
// The app's device is a separate client host, not the app's DeviceRemote: it
// imports the app's network space into its own storage, as the extension does,
// so it never takes the app's api or local state from the remote. The app's
// DeviceRemote reaches it over the device rpc, on the same loopback address and
// certificates as the extension's device, so the app drives whichever device
// runs the client and the screens do not change.
//
// The identity the client presents (client_identity.go) is kept in this host's
// storage and handed to the extension in the tunnel profile; an identity the
// extension made before this host kept one is adopted from it.
//
// Every decision is made by `next` over a snapshot of the inputs and the run
// loop's own state, and the loop only carries out the action it names.
package sdk

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The VPN status the app observes (NEVPNStatus), as the app reports it.
const (
	// not read yet: the provider waits, since the tunnel may be running
	AppProviderTunnelStatusUnknown = "unknown"
	// no tunnel configuration is installed
	AppProviderTunnelStatusInvalid       = "invalid"
	AppProviderTunnelStatusDisconnected  = "disconnected"
	AppProviderTunnelStatusConnecting    = "connecting"
	AppProviderTunnelStatusConnected     = "connected"
	AppProviderTunnelStatusReasserting   = "reasserting"
	AppProviderTunnelStatusDisconnecting = "disconnecting"
)

// Where the client is, as the app's provider sees it.
const (
	// the app does not provide: signed out, a provide mode that does not
	// provide while the VPN is off, or the tunnel is wanted or running
	AppProviderStatusOff = "off"
	// the app should provide, and the client is held by another process (the
	// tunnel finishing its close, or another copy of the app)
	AppProviderStatusWaiting  = "waiting"
	AppProviderStatusStarting = "starting"
	AppProviderStatusRunning  = "running"
	// closing the device; the lease is released when the close has completed
	AppProviderStatusStopping = "stopping"
)

type AppProviderStatusChangeListener interface {
	AppProviderStatusChanged(status string)
}

// Fires when the identity GetClientIdentityJson answers changes, so the app can
// put it in the tunnel profile.
type AppProviderClientIdentityChangeListener interface {
	AppProviderClientIdentityChanged()
}

type appProviderSettings struct {
	// Between attempts to take the lease while another process holds it.
	AcquireRetryInterval time.Duration
	// After the device failed to start or stopped on its own, before the next
	// start. Doubles each time up to RestartBackoffMax, and starts over after
	// a device ran for RestartBackoffMax.
	RestartBackoff    time.Duration
	RestartBackoffMax time.Duration
	// After the tunnel took the client, how long a tunnel status the app had
	// before the request may not bring the client back. A status that changes
	// after the request ends it at once.
	ReleaseHoldoff time.Duration
	// Bounds the wait for the device's close when the provider closes. The
	// lease is let go only after the close completes, or with the process.
	CloseTimeout  time.Duration
	LeaseSettings *clientLeaseSettings
}

func defaultAppProviderSettings() *appProviderSettings {
	return &appProviderSettings{
		AcquireRetryInterval: 2 * time.Second,
		RestartBackoff:       5 * time.Second,
		RestartBackoffMax:    5 * time.Minute,
		ReleaseHoldoff:       30 * time.Second,
		CloseTimeout:         10 * time.Second,
		LeaseSettings:        defaultClientLeaseSettings(),
	}
}

// Whether a provide control mode provides while the VPN is off. The sdk's
// mapping (DeviceLocal.applyProvideControlModeWithLock) with no destination:
// always is public, network and auto are the network tier, and never, manual
// and anything unknown do not provide. Windows applies the same rule to its
// provider-only device (ProvideLifecycle.h).
func appProviderModeProvides(mode ProvideControlMode) bool {
	switch mode {
	case ProvideControlModeAlways, ProvideControlModeNetwork, ProvideControlModeAuto:
		return true
	default:
		return false
	}
}

// Whether the VPN status says no tunnel runs the client.
func appProviderTunnelOff(status string) bool {
	switch status {
	case AppProviderTunnelStatusDisconnected, AppProviderTunnelStatusInvalid:
		return true
	default:
		return false
	}
}

// Whether the app registers itself to open at login: the user provides from
// this Mac, the login item is not on, and the app has not registered it
// before. Once registered, the user's own choice stands: a login item the user
// turned off is not turned back on.
func AppProviderShouldRegisterLoginItem(providesWhileVpnOff bool, loginItemEnabled bool, registeredBefore bool) bool {
	return providesWhileVpnOff && !loginItemEnabled && !registeredBefore
}

// The client the app's provider runs.
type appProviderIdentity struct {
	networkSpaceJson string
	byClientJwt      string
	instanceId       string
	// from the credential, unverified: only to tell clients apart
	clientId string
}

func (self appProviderIdentity) present() bool {
	return self.networkSpaceJson != "" && self.byClientJwt != "" && self.instanceId != ""
}

// The same client in the same space. A refreshed credential of the client is
// not a change: the running device keeps its own, and the next start picks
// the newer (LocalState.SelectClientJwtForInstance).
func (self appProviderIdentity) sameClient(other appProviderIdentity) bool {
	return self.instanceId == other.instanceId &&
		self.clientId == other.clientId &&
		self.networkSpaceJson == other.networkSpaceJson
}

// The device rpc the app's DeviceRemote dials: the extension's address and
// certificates, so the remote reaches whichever device runs the client.
type appProviderRpc struct {
	serverPem     string
	clientCertPem string
	hostPort      string
}

func (self appProviderRpc) present() bool {
	return self.hostPort != ""
}

type appProviderInputs struct {
	identity           appProviderIdentity
	rpc                appProviderRpc
	provideControlMode ProvideControlMode
	tunnelStatus       string
	// counts changes of tunnelStatus, so a status from before a handoff can be
	// told from one after it
	tunnelStatusGeneration uint64
	tunnelWanted           bool
	providePaused          bool
}

// The last time the client went to the tunnel on its request.
type appProviderHandoff struct {
	at                     time.Time
	tunnelStatusGeneration uint64
}

// Everything `next` decides from.
type appProviderView struct {
	inputs appProviderInputs
	now    time.Time

	deviceRunning  bool
	deviceIdentity appProviderIdentity
	deviceRpc      appProviderRpc
	devicePaused   bool
	// a hold on the lease that no device is bound to yet
	holdHeld     bool
	holdIdentity appProviderIdentity

	// the tunnel asked for the client
	releaseRequested bool
	handoff          appProviderHandoff
	restartAfter     time.Time
	// a signed out identity whose storage is still to be wiped
	signOutPending bool
	// a handed over identity still to be written
	adoptPending bool
	// the identity GetClientIdentityJson answers is not read yet
	identityUnread bool

	settings *appProviderSettings
}

type appProviderAction int

const (
	appProviderActionNone appProviderAction = iota
	// close the device and wait for the close; its hold ends with it
	appProviderActionStopDevice
	// end a hold that no device runs under
	appProviderActionReleaseHold
	// wipe the signed out identity's storage
	appProviderActionSignOut
	// write the handed over identity
	appProviderActionAdoptIdentity
	// read the stored identity for GetClientIdentityJson
	appProviderActionReadIdentity
	// one attempt to take the lease
	appProviderActionAcquire
	appProviderActionStartDevice
	// apply the live inputs (provide paused, rpc) to the running device
	appProviderActionApply
)

func (self appProviderView) heldOff() bool {
	if self.handoff.at.IsZero() {
		return false
	}
	if self.handoff.tunnelStatusGeneration < self.inputs.tunnelStatusGeneration {
		// the status changed after the tunnel took the client, so it says
		// what the tunnel did since
		return false
	}
	return self.now.Before(self.handoff.at.Add(self.settings.ReleaseHoldoff))
}

// Whether the inputs have the app run the client, the holdoff and the restart
// backoff aside.
func (self appProviderView) wantedBeforeTimers() bool {
	return self.inputs.identity.present() &&
		appProviderModeProvides(self.inputs.provideControlMode) &&
		!self.inputs.tunnelWanted &&
		appProviderTunnelOff(self.inputs.tunnelStatus) &&
		!self.releaseRequested
}

// Whether the app should run the client now.
func (self appProviderView) wanted() bool {
	return self.wantedBeforeTimers() &&
		!self.heldOff() &&
		!self.now.Before(self.restartAfter)
}

// The one action the loop takes next.
func (self appProviderView) next() appProviderAction {
	switch {
	case self.deviceRunning:
		if !self.wanted() || !self.deviceIdentity.sameClient(self.inputs.identity) {
			return appProviderActionStopDevice
		}
		if self.devicePaused != self.inputs.providePaused || self.deviceRpc != self.inputs.rpc {
			return appProviderActionApply
		}
		return appProviderActionNone
	case self.holdHeld && (!self.wanted() || !self.holdIdentity.sameClient(self.inputs.identity)):
		return appProviderActionReleaseHold
	case self.signOutPending:
		return appProviderActionSignOut
	case self.adoptPending && self.inputs.identity.present():
		return appProviderActionAdoptIdentity
	case self.identityUnread && self.inputs.identity.present():
		return appProviderActionReadIdentity
	case self.wanted() && !self.holdHeld:
		return appProviderActionAcquire
	case self.wanted() && self.holdHeld:
		return appProviderActionStartDevice
	default:
		return appProviderActionNone
	}
}

// The status the view shows.
func (self appProviderView) status() string {
	switch {
	case self.deviceRunning:
		return AppProviderStatusRunning
	case self.wanted() && self.holdHeld:
		return AppProviderStatusStarting
	case self.wantedBeforeTimers():
		return AppProviderStatusWaiting
	default:
		return AppProviderStatusOff
	}
}

// One provider-only device.
type appProviderDevice interface {
	setProvidePaused(providePaused bool)
	setRpc(rpc appProviderRpc) error
	clientIdentity() (*clientIdentityDocument, error)
	// asks the device to close; done closes when the close has completed
	close()
	done() <-chan struct{}
}

// Builds the devices and keeps their storage. Called only from the run loop.
type appProviderHost interface {
	startDevice(identity appProviderIdentity, rpc appProviderRpc, providePaused bool) (appProviderDevice, error)
	storedClientIdentity(identity appProviderIdentity) (*clientIdentityDocument, error)
	adoptClientIdentity(identity appProviderIdentity, document *clientIdentityDocument) error
	signOut(identity appProviderIdentity) error
	close()
}

// The macOS app's provider. Safe for concurrent use: the setters record
// inputs, and one run loop, started by the constructor, acts on them.
type AppProvider struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *appProviderSettings
	log      connect.Logger
	host     appProviderHost
	newLease func(instanceId *Id) (*ClientLease, error)

	stateLock        sync.Mutex
	inputs           appProviderInputs
	releaseRequested bool
	// the tunnel status generation when the request arrived: a status from
	// before it does not bring the client back
	releaseRequestGeneration uint64
	signOutIdentity          appProviderIdentity
	signOutPending           bool
	adoptDocument            *clientIdentityDocument
	adoptInstanceId          string
	identity                 *clientIdentityDocument
	identityInstance         string
	identityRead             bool
	update                   *connect.Monitor

	status                  *connect.MonitorValue[string]
	statusListeners         *connect.CallbackList[AppProviderStatusChangeListener]
	clientIdentityListeners *connect.CallbackList[AppProviderClientIdentityChangeListener]
	runDone                 chan struct{}
	// tests only, set at construction: runs after each action the loop took
	afterActionForTest func(action appProviderAction)
}

// The app's provider. `storagePath` is a directory of the app's own that only
// this provider uses, as the extension's documents directory is the
// extension's. `clientInfo` is what the app reports for its api calls (device
// type, version, distribution), and the device description, spec, version and
// memory target are what the extension builds its device with.
func NewAppProvider(
	storagePath string,
	clientInfo *ClientInfo,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	memoryTargetByteCount int64,
) *AppProvider {
	settings := defaultAppProviderSettings()
	host := &appProviderSpaceHost{
		storagePath:           storagePath,
		clientInfo:            clientInfo,
		deviceDescription:     deviceDescription,
		deviceSpec:            deviceSpec,
		appVersion:            appVersion,
		memoryTargetByteCount: memoryTargetByteCount,
		log:                   connect.DefaultLogger(),
	}
	return newAppProvider(context.Background(), settings, host, nil, nil)
}

func newAppProvider(
	ctx context.Context,
	settings *appProviderSettings,
	host appProviderHost,
	newLease func(instanceId *Id) (*ClientLease, error),
	afterActionForTest func(action appProviderAction),
) *AppProvider {
	cancelCtx, cancel := context.WithCancel(ctx)
	if newLease == nil {
		newLease = func(instanceId *Id) (*ClientLease, error) {
			return newClientLease(cancelCtx, instanceId, ClientLeaseRoleApp, settings.LeaseSettings)
		}
	}
	self := &AppProvider{
		ctx:      cancelCtx,
		cancel:   cancel,
		settings: settings,
		log:      connect.DefaultLogger(),
		host:     host,
		newLease: newLease,
		inputs: appProviderInputs{
			provideControlMode: ProvideControlModeNever,
			tunnelStatus:       AppProviderTunnelStatusUnknown,
		},
		update:                  connect.NewMonitor(),
		status:                  connect.NewMonitorValue(AppProviderStatusOff),
		statusListeners:         connect.NewCallbackList[AppProviderStatusChangeListener](),
		clientIdentityListeners: connect.NewCallbackList[AppProviderClientIdentityChangeListener](),
		runDone:                 make(chan struct{}),
		afterActionForTest:      afterActionForTest,
	}
	go self.run()
	return self
}

// Records an input change and wakes the loop, only on an actual change.
func (self *AppProvider) setInputs(update func(inputs *appProviderInputs)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	inputs := self.inputs
	update(&inputs)
	if inputs.tunnelStatus != self.inputs.tunnelStatus {
		inputs.tunnelStatusGeneration = self.inputs.tunnelStatusGeneration + 1
	}
	if inputs == self.inputs {
		return
	}
	self.inputs = inputs
	self.update.NotifyAll()
}

// The signed in client: the app's network space as json, the client
// credential and the client's instance. The app calls this again after a
// credential refresh; only a change of client or space restarts the device.
func (self *AppProvider) SetIdentity(networkSpaceJson string, byClientJwt string, instanceId *Id) {
	identity := appProviderIdentity{}
	if instanceId != nil && networkSpaceJson != "" && byClientJwt != "" {
		identity = appProviderIdentity{
			networkSpaceJson: networkSpaceJson,
			byClientJwt:      byClientJwt,
			instanceId:       instanceId.String(),
		}
		if client, err := parseStartupClientJwt(byClientJwt); err == nil {
			identity.clientId = client.clientId.String()
		}
	}
	self.setInputs(func(inputs *appProviderInputs) {
		inputs.identity = identity
	})
}

// Signs the provider out: the device closes, the lease is let go, and this
// provider's storage of the client is wiped, as a sign-out wipes the app's.
func (self *AppProvider) SignOut() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.inputs.identity.present() {
		return
	}
	self.signOutIdentity = self.inputs.identity
	self.signOutPending = true
	self.inputs.identity = appProviderIdentity{}
	self.adoptDocument = nil
	self.adoptInstanceId = ""
	self.update.NotifyAll()
}

// The device rpc the app's DeviceRemote dials, the extension's material. An
// empty hostPort runs the device without a server.
func (self *AppProvider) SetRpcServer(serverPem string, clientCertPem string, hostPort string) {
	self.setInputs(func(inputs *appProviderInputs) {
		inputs.rpc = appProviderRpc{
			serverPem:     serverPem,
			clientCertPem: clientCertPem,
			hostPort:      hostPort,
		}
	})
}

// The user's provide control mode. Never until set.
func (self *AppProvider) SetProvideControlMode(provideControlMode ProvideControlMode) {
	self.setInputs(func(inputs *appProviderInputs) {
		inputs.provideControlMode = provideControlMode
	})
}

// The VPN status the app observes, one of the AppProviderTunnelStatus values.
// Unknown until set; an unrecognized value counts as unknown.
func (self *AppProvider) SetTunnelStatus(tunnelStatus string) {
	switch tunnelStatus {
	case AppProviderTunnelStatusInvalid,
		AppProviderTunnelStatusDisconnected,
		AppProviderTunnelStatusConnecting,
		AppProviderTunnelStatusConnected,
		AppProviderTunnelStatusReasserting,
		AppProviderTunnelStatusDisconnecting:
	default:
		tunnelStatus = AppProviderTunnelStatusUnknown
	}
	self.setInputs(func(inputs *appProviderInputs) {
		inputs.tunnelStatus = tunnelStatus
	})
}

// Whether the app's VPN manager wants the tunnel up. True gives the client up
// before the tunnel asks for it.
func (self *AppProvider) SetTunnelWanted(tunnelWanted bool) {
	self.setInputs(func(inputs *appProviderInputs) {
		inputs.tunnelWanted = tunnelWanted
	})
}

// Pauses providing, as the extension does for the network path and the power
// state (ProvidePausePolicy in the app).
func (self *AppProvider) SetProvidePaused(providePaused bool) {
	self.setInputs(func(inputs *appProviderInputs) {
		inputs.providePaused = providePaused
	})
}

// Whether the user's choices have the app provide while the VPN is off,
// whatever the VPN does now: the login item follows this
// (AppProviderShouldRegisterLoginItem).
func (self *AppProvider) GetProvidesWhileVpnOff() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.inputs.identity.present() && appProviderModeProvides(self.inputs.provideControlMode)
}

// One of the AppProviderStatus values.
func (self *AppProvider) GetStatus() string {
	return self.status.Value()
}

func (self *AppProvider) AddStatusChangeListener(listener AppProviderStatusChangeListener) Sub {
	callbackId := self.statusListeners.Add(listener)
	return newSub(func() {
		self.statusListeners.Remove(callbackId)
	})
}

func (self *AppProvider) AddClientIdentityChangeListener(listener AppProviderClientIdentityChangeListener) Sub {
	callbackId := self.clientIdentityListeners.Add(listener)
	return newSub(func() {
		self.clientIdentityListeners.Remove(callbackId)
	})
}

// The identity the signed in client presents, as a document for the tunnel
// profile (ImportClientIdentityJson). Empty when this provider keeps none
// yet: the tunnel then keeps its own, and the app adopts it.
func (self *AppProvider) GetClientIdentityJson() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.identity == nil || self.identityInstance != self.inputs.identity.instanceId {
		return ""
	}
	identityJson, err := self.identity.toJson()
	if err != nil {
		return ""
	}
	return identityJson
}

// Adopts the identity the tunnel presents (ExportClientIdentityJson), for the
// signed in client. It is written before the app's device next starts, so the
// client keeps the keys peers know it by.
func (self *AppProvider) AdoptClientIdentityJson(clientIdentityJson string) error {
	document, err := parseClientIdentityJson(clientIdentityJson)
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.inputs.identity.present() {
		return errors.New("client identity adoption needs a signed in client")
	}
	if self.identity != nil && self.identityInstance == self.inputs.identity.instanceId && self.identity.equal(document) {
		return nil
	}
	self.adoptDocument = document
	self.adoptInstanceId = self.inputs.identity.instanceId
	self.update.NotifyAll()
	return nil
}

// Closes the device, waits for its close up to the settings' bound, lets the
// lease go and stops. The app calls this when it quits.
func (self *AppProvider) Close() {
	self.cancel()
	<-self.runDone
}

func (self *AppProvider) setStatus(status string) {
	if self.status.Set(status) {
		self.log.Infof("[appprovider]%s\n", status)
		for _, listener := range self.statusListeners.Get() {
			listener.AppProviderStatusChanged(status)
		}
	}
}

func (self *AppProvider) setClientIdentity(instanceId string, document *clientIdentityDocument) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.identityRead = true
		if self.identityInstance == instanceId && self.identity.equal(document) {
			return false
		}
		self.identity = document
		self.identityInstance = instanceId
		return true
	}()
	if changed {
		for _, listener := range self.clientIdentityListeners.Get() {
			listener.AppProviderClientIdentityChanged()
		}
	}
}

func (self *AppProvider) run() {
	defer close(self.runDone)

	var lease *ClientLease
	var leaseInstance string
	var leaseRequestSub Sub
	var hold *ClientLeaseHold
	var holdIdentity appProviderIdentity
	var device appProviderDevice
	var deviceIdentity appProviderIdentity
	var deviceRpc appProviderRpc
	var devicePaused bool
	var deviceStartedAt time.Time
	var handoff appProviderHandoff
	var restartAfter time.Time
	restartBackoff := self.settings.RestartBackoff
	// the earliest a failed attempt to take the lease is tried again
	var acquireAfter time.Time

	closeLease := func() {
		if leaseRequestSub != nil {
			leaseRequestSub.Close()
			leaseRequestSub = nil
		}
		if lease != nil {
			lease.Close()
			lease = nil
			leaseInstance = ""
		}
	}
	// the lease of `identity`'s instance, made on first use
	leaseFor := func(identity appProviderIdentity) *ClientLease {
		if lease != nil && leaseInstance == identity.instanceId {
			return lease
		}
		closeLease()
		instanceId, err := ParseId(identity.instanceId)
		if err != nil {
			return nil
		}
		newLease, err := self.newLease(instanceId)
		if err != nil {
			self.log.Infof("[appprovider]lease err = %s\n", err)
			return nil
		}
		lease = newLease
		leaseInstance = identity.instanceId
		leaseRequestSub = lease.AddReleaseRequestListener(&appProviderReleaseRequest{provider: self})
		return lease
	}
	// closes the device and waits for the close to complete, or for the
	// provider's close bound
	stopDevice := func(waitCtx context.Context) bool {
		self.setStatus(AppProviderStatusStopping)
		device.close()
		select {
		case <-device.done():
			device = nil
			return true
		case <-waitCtx.Done():
			return false
		}
	}

	defer func() {
		if device != nil {
			waitCtx, cancel := context.WithTimeout(context.Background(), self.settings.CloseTimeout)
			if !stopDevice(waitCtx) {
				// the lease stays bound to the device's close, or goes with
				// the process; it is not let go under a running client
				self.log.Infof("[appprovider]the device did not close in %s\n", self.settings.CloseTimeout)
			}
			cancel()
		}
		if hold != nil {
			hold.End()
			hold = nil
		}
		if device == nil {
			closeLease()
		}
		self.host.close()
		self.setStatus(AppProviderStatusOff)
	}()

	for {
		update := self.update.NotifyChannel()
		if device == nil && hold == nil {
			// a request that reached the lease as its last hold ended has
			// nothing left to give up: the tunnel takes the free lease
			if requested, generation := self.takeReleaseRequest(); requested {
				handoff = appProviderHandoff{at: time.Now(), tunnelStatusGeneration: generation}
			}
		}
		now := time.Now()
		view := func() appProviderView {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return appProviderView{
				inputs:           self.inputs,
				now:              now,
				deviceRunning:    device != nil,
				deviceIdentity:   deviceIdentity,
				deviceRpc:        deviceRpc,
				devicePaused:     devicePaused,
				holdHeld:         hold != nil,
				holdIdentity:     holdIdentity,
				releaseRequested: self.releaseRequested,
				handoff:          handoff,
				restartAfter:     restartAfter,
				signOutPending:   self.signOutPending,
				adoptPending:     self.adoptDocument != nil && self.adoptInstanceId == self.inputs.identity.instanceId,
				identityUnread:   !self.identityRead || self.identityInstance != self.inputs.identity.instanceId,
				settings:         self.settings,
			}
		}()
		action := view.next()
		if action == appProviderActionAcquire && now.Before(acquireAfter) {
			action = appProviderActionNone
		}

		// a pending request is answered by the stop or release it causes
		consumeReleaseRequest := func() {
			if requested, generation := self.takeReleaseRequest(); requested {
				handoff = appProviderHandoff{at: time.Now(), tunnelStatusGeneration: generation}
				self.log.Infof("[appprovider]handed the client to the tunnel\n")
			}
		}

		switch action {
		case appProviderActionStopDevice:
			// keys the role made while the device ran (the extender identity
			// is made on first use) go with the identity the tunnel is given
			if document, err := device.clientIdentity(); err == nil && document != nil {
				self.setClientIdentity(deviceIdentity.instanceId, document)
			}
			if !stopDevice(self.ctx) {
				return
			}
			consumeReleaseRequest()
			if !deviceIdentity.sameClient(view.inputs.identity) {
				// another client: the old one's lease goes with its close
				closeLease()
			}
			deviceIdentity = appProviderIdentity{}
			deviceRpc = appProviderRpc{}
		case appProviderActionReleaseHold:
			hold.End()
			hold = nil
			holdIdentity = appProviderIdentity{}
			consumeReleaseRequest()
		case appProviderActionSignOut:
			signOutIdentity := func() appProviderIdentity {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				identity := self.signOutIdentity
				self.signOutIdentity = appProviderIdentity{}
				self.signOutPending = false
				return identity
			}()
			closeLease()
			if err := self.host.signOut(signOutIdentity); err != nil {
				self.log.Infof("[appprovider]sign out err = %s\n", err)
			}
			self.setClientIdentity("", nil)
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.identityRead = false
			}()
		case appProviderActionAdoptIdentity:
			document := func() *clientIdentityDocument {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				document := self.adoptDocument
				self.adoptDocument = nil
				self.adoptInstanceId = ""
				return document
			}()
			if err := self.host.adoptClientIdentity(view.inputs.identity, document); err != nil {
				self.log.Infof("[appprovider]adopt identity err = %s\n", err)
			} else {
				self.setClientIdentity(view.inputs.identity.instanceId, document)
			}
		case appProviderActionReadIdentity:
			document, err := self.host.storedClientIdentity(view.inputs.identity)
			if err != nil {
				self.log.Infof("[appprovider]read identity err = %s\n", err)
				document = nil
			}
			self.setClientIdentity(view.inputs.identity.instanceId, document)
		case appProviderActionAcquire:
			if currentLease := leaseFor(view.inputs.identity); currentLease != nil {
				hold = currentLease.TryAcquire()
			}
			if hold != nil {
				holdIdentity = view.inputs.identity
				acquireAfter = time.Time{}
			} else {
				acquireAfter = now.Add(self.settings.AcquireRetryInterval)
			}
		case appProviderActionStartDevice:
			self.setStatus(AppProviderStatusStarting)
			startedDevice, err := self.host.startDevice(view.inputs.identity, view.inputs.rpc, view.inputs.providePaused)
			if err != nil || startedDevice == nil {
				self.log.Infof("[appprovider]start err = %v\n", err)
				hold.End()
				hold = nil
				holdIdentity = appProviderIdentity{}
				restartAfter = time.Now().Add(restartBackoff)
				restartBackoff = min(2*restartBackoff, self.settings.RestartBackoffMax)
				break
			}
			if !hold.bindDone(startedDevice.done()) {
				// unreachable: the hold is the loop's own and unbound
				startedDevice.close()
				<-startedDevice.done()
				hold = nil
				break
			}
			hold = nil
			holdIdentity = appProviderIdentity{}
			device = startedDevice
			deviceIdentity = view.inputs.identity
			deviceRpc = view.inputs.rpc
			devicePaused = view.inputs.providePaused
			deviceStartedAt = time.Now()
			if document, err := device.clientIdentity(); err == nil && document != nil {
				self.setClientIdentity(deviceIdentity.instanceId, document)
			}
		case appProviderActionApply:
			if devicePaused != view.inputs.providePaused {
				device.setProvidePaused(view.inputs.providePaused)
				devicePaused = view.inputs.providePaused
			}
			if deviceRpc != view.inputs.rpc {
				if err := device.setRpc(view.inputs.rpc); err != nil {
					self.log.Infof("[appprovider]rpc err = %s\n", err)
				}
				deviceRpc = view.inputs.rpc
			}
		}

		if self.afterActionForTest != nil {
			self.afterActionForTest(action)
		}
		if action != appProviderActionNone {
			// act on the state the action left before waiting
			self.setStatus(func() string {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				return appProviderView{
					inputs:           self.inputs,
					now:              time.Now(),
					deviceRunning:    device != nil,
					holdHeld:         hold != nil,
					releaseRequested: self.releaseRequested,
					handoff:          handoff,
					restartAfter:     restartAfter,
					settings:         self.settings,
				}.status()
			}())
			continue
		}
		self.setStatus(view.status())

		// wait for an input, the device's own close, or the earliest time a
		// decision can change
		var wake time.Time
		for _, at := range []time.Time{
			acquireAfter,
			restartAfter,
			handoff.at.Add(self.settings.ReleaseHoldoff),
		} {
			if now.Before(at) && (wake.IsZero() || at.Before(wake)) {
				wake = at
			}
		}
		var wakeChannel <-chan time.Time
		if !wake.IsZero() {
			wakeChannel = time.After(wake.Sub(now))
		}
		var deviceDone <-chan struct{}
		if device != nil {
			deviceDone = device.done()
		}
		select {
		case <-self.ctx.Done():
			return
		case <-update:
		case <-wakeChannel:
		case <-deviceDone:
			// closed on its own: start again after the backoff
			self.log.Infof("[appprovider]the device closed on its own\n")
			device = nil
			if self.settings.RestartBackoffMax <= time.Since(deviceStartedAt) {
				restartBackoff = self.settings.RestartBackoff
			}
			restartAfter = time.Now().Add(restartBackoff)
			restartBackoff = min(2*restartBackoff, self.settings.RestartBackoffMax)
			deviceIdentity = appProviderIdentity{}
			deviceRpc = appProviderRpc{}
		}
	}
}

// Records the tunnel's request for the client; the run loop gives it up.
type appProviderReleaseRequest struct {
	provider *AppProvider
}

func (self *appProviderReleaseRequest) ClientLeaseReleaseRequested() {
	self.provider.stateLock.Lock()
	defer self.provider.stateLock.Unlock()
	if !self.provider.releaseRequested {
		self.provider.releaseRequested = true
		self.provider.releaseRequestGeneration = self.provider.inputs.tunnelStatusGeneration
		self.provider.update.NotifyAll()
	}
}

// Takes a pending request, with the tunnel status generation it arrived at.
func (self *AppProvider) takeReleaseRequest() (bool, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	requested := self.releaseRequested
	self.releaseRequested = false
	return requested, self.releaseRequestGeneration
}
