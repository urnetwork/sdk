//go:build !ios_extension && !js

// sdk.Sidecar (§18.5, D-SDK-2): one network's sidecar for an app. The local backend runs the core in this process (the
// Android and iOS apps); the remote one forwards to `ur daemon`'s control mode (§5.8; NewSidecarRemote in
// sidecar_remote.go, over sidecar_backend.go's sidecarBackend).
// Only bound types cross: no sidecar-package value but the Go-only Core and CloseAndWait, which gobind skips. Every
// exported call runs under trace, since a panic that crosses gobind exits the app (R-SDK-5).
//
// The shell is dark (plan-SDK-small-readings #10): §18.17 lands SignEdgeLogin and the directory's seams on it at M6,
// and M8 adds the hosts' calls (SDK-M8-01's EnrollWithDevice, Unlock, GetState and SetPushToken in sidecar_enroll.go,
// sidecar_state.go and sidecar_push.go, over the host services of sidecar_host_services.go and the host class of
// sidecar_host_class.go; the wrappers' GetEvs and its siblings). NewSidecarLocal opens the instance under StateDir with the app's key store and runs the core on it,
// opening U by the key store's wrap as `ur daemon` does at start: a store that answers Locked or Failed creates
// nothing and leaves the core Locked until it can answer (D-SDK-15, §5.9's table). Whatever components the app names,
// the core runs its dns component, as each of ur daemon's networks does, so its DnsClient feeds the network's label
// table and follows the zone's hints from the core's first client generation on (§12.5's label row). On a host class
// that stays up, desktop's, the core runs D-TRUST-9's zone watch beside it, as ur daemon does and as that class runs
// D-TLS-8's CT watch; the foreground-only classes, iOS and Android, run none and leave it to the network's daemons, as
// they leave the CT watch (QD-1384).
//
// Outward calls pass the core's gate, Sidecar.Authorize, on both backends, and come back approval_pending:<id>
// (sidecarResultOf), so no wrapper adds a second check. Nothing here imports mcp/ or cli/ (R-SDK-4).

package sdk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/filedoc"
	"github.com/urnetwork/sidecar/timezone"
	"github.com/urnetwork/sidecar/urhelp"
)

// What a test adjusts in a local Sidecar. Production passes the zero value.
type sidecarLocalOptions struct {
	// The core's settings, last, before the core runs.
	adjustCoreSettings func(settings *sidecar.SidecarSettings)
	// Nil: the OS backend over StateDir.
	backend sidecar.SidecarStoreBackend
	// Nil: defaultSidecarEventSettings.
	eventSettings *sidecarEventSettings
	// Nil: the core scans this host's stores for a readable network credential (D-TRUST-3), as an app's does. A test
	// sets what the scan finds, so the build machine's own app state never decides it.
	hostCredentialStores func() []sidecar.SidecarHostCredentialStore
	// Factories by component name that a test puts in place of the registered ones. Nil takes the registry's.
	componentFactories map[string]sidecarComponentFactory
	// Nil: defaultSidecarEvsSettings.
	evsSettings *sidecarEvsSettings
	// Nil: defaultSidecarSocketsSettings.
	socketsSettings *sidecarSocketsSettings
	// The zone watch's, on a host class that stays up. Nil: the core's DefaultDnsWatchComponentSettings, whose public
	// resolvers a test binary refuses, so a test that composes the watch names its own DNS here.
	dnsWatchSettings *sidecar.DnsWatchComponentSettings
	// Called once the components that waited for the core's identity have been built for it
	// (addDeferredComponentsOnceIdentified). Nil calls nothing.
	deferredComponentsBuilt func()
	// The free bytes on StateDir's volume a phone's search cap reads (sidecar_search_host.go). Nil: statfs.
	searchFreeByteCount func(dir string) (uint64, error)
	// The clock a background window's deadline is read on. Nil: time.Now.
	searchNow func() time.Time
	// When a reopen has found the previous owner and is about to wait, if set.
	stateDirWaiting func()
	// The storage engines the core holds its island with. Nil: the build's, which only an app's with a core of its own links
	// (sidecar_storage_engines.go), so a test on another system names them here.
	storageEngines func(settings *sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines
}

// The factory of name: a test's in place of the registry's.
func (self *sidecarLocalOptions) componentFactoryOf(name string) (sidecarComponentFactory, bool) {
	if factory, ok := self.componentFactories[name]; ok {
		return factory, true
	}
	return sidecarComponentFactoryOf(name)
}

// A host whose credential scan a test set (sidecarLocalOptions.hostCredentialStores).
type sdkSidecarScannedHost struct {
	*sdkSidecarLifecycleHost
	stores func() []sidecar.SidecarHostCredentialStore
}

// What the test set. See sidecar.SidecarHostCredentialScanner.
func (self *sdkSidecarScannedHost) HostCredentialStores() []sidecar.SidecarHostCredentialStore {
	return self.stores()
}

// One network's sidecar. Safe for concurrent use.
type Sidecar struct {
	// Person-only platform pickers and editor events, guarded by stateLock.
	fileUi         sidecarFileUi
	ctx            context.Context
	cancel         context.CancelFunc
	settings       *SidecarSettings
	presenceSigner SidecarPresenceSigner
	// see SidecarAppHost.SetGoAppsHidden
	goAppsHidden atomic.Bool
	// the app's, which says who is signed in; nil on the remote backend
	networkSpace *NetworkSpace
	// A remote Sidecar's sign-in, whose networkSpace is nil (signedInMember).
	memberOf func() sidecar.Id
	events   *sidecarEventDispatch
	// tells the app's components listeners of each deferred attachment (sidecar_component_state.go); nil on the remote
	// backend, whose components never change
	componentsNotify *sidecarComponentsNotify
	// what the app's host waits for before its pages open anew (sidecar_app_host.go)
	setUps sidecarSetUpsAtWork
	// An app's host: calls each for every storage that other people left on this device, and says whether one more couldn't
	// be read (SidecarAppHost.LeftStorage). Set before anything else has this Sidecar; nil without such a host.
	leftByOthers func(ctx context.Context, each func(byteCount int64, lastUsedAtMillis int64)) (partial bool, err error)
	// the local backend's host, whose token source EnrollWithDevice fills; nil on the remote one
	host *sdkSidecarHost
	// §18.4's host class
	hostClass *sidecarHostClass
	// what this device is called where its full store has no name (sidecar_storage_this_name.go)
	thisName sidecarThisName
	// tells the open controllers of an act that changed what the record shows (sidecar_record_news.go)
	recordNews sidecarRecordNews
	// closed once Close's teardown has finished
	closeDone chan struct{}
	// holds the local state directory through the end of teardown
	stateDirOwner *sidecarStateDirOwner
	// tracks local work admitted before Close that can still write to the state directory
	localWork sync.WaitGroup
	// keeps the host's token session changes in the order the SDK enrolls clients
	enrollmentLock sync.Mutex
	// held across one build of the waiting components, so a second waits for the first to finish: an
	// EnrollWithDevice that returns finds them built, whichever started them. Taken before stateLock, never inside it.
	deferredBuildLock sync.Mutex
	// under deferredBuildLock: the last build found the store not open yet (addDeferredComponentsAtStore)
	deferredAtStore bool
	// Serializes the app's reports to the local core and to its search and Harness surfaces.
	foregroundLock     sync.Mutex
	foregroundReported bool
	foreground         bool
	foregroundHarness  *SidecarHarness

	// held while the bot's harness opens, before every other lock
	openHarnessLock sync.Mutex

	stateLock sync.Mutex
	// the harness the bot opened last (NewHarness), on either backend, nil before one
	openedHarness *SidecarHarness
	local         *sidecar.Sidecar
	// the local backend's instance, closed once the core's run loop has ended
	instance *sidecar.SidecarInstance
	// the remote backend (sidecar_backend.go, sidecar_remote.go); nil on the local one
	remote sidecarBackend
	// the private dialog of what waits in the daemon, made as a page first opens it (sidecar_human_input_remote.go); nil on
	// the local one, whose host has its own
	remoteInputs *sidecarInputDialogs
	// where a remote backend's app keeps the invites its person accepted; nil for none (sidecar_team_join.go)
	remoteTeamJoins *sidecarTeamJoins
	// ends the core's event callback
	removeEventCallback func()
	closed              bool
	// The device's IANA zone, as the app last told the network space's Api: "" while it has not. Nil on the remote
	// backend, whose daemon reads its own.
	timeZone func() string
	// the components the factories built, by name, each attached to the core
	components map[string]sidecar.SidecarComponent
	// the names whose factories wait for the core's enrollment, in the settings' order
	deferredComponents []string
	// what builds a component by name: the registry's factories, or a test's
	componentFactoryOf func(name string) (sidecarComponentFactory, bool)
	// the wrappers' tunables
	evsSettings     *sidecarEvsSettings
	socketsSettings *sidecarSocketsSettings
	// the local backend's file links, served from when its sockets stand (sidecar_file_links.go); nil before
	fileShares *sidecar.SidecarFileShares
	// Ends the server of outside assistants (sidecar_assistants_mac.go); nil before it is up.
	endAssistants func()
	// the wrappers, made at their first Get
	evs     *SidecarEvs
	sockets *SidecarSockets
	// the team directory's wrapper (sidecar_directory.go), made at the first GetDirectory in a team network; its
	// tunables, nil for the defaults; and a test's backend in place of this Sidecar's own, nil otherwise
	directory         *SidecarDirectory
	directorySettings *sidecarDirectorySettings
	directoryBackend  sidecarDirectoryBackend
	// the app reported a connection that doesn't cost by the byte (setMetered), for a directory made after it
	linkUnmetered bool
	// the bounds SignEdgeLogin holds its arguments to (sidecar_edge_login.go), nil for the defaults
	edgeLoginSettings *sidecarEdgeLoginSettings
	// the mail wrapper (sidecar_mail.go), made at the first GetMail; its tunables, nil for the defaults; and a test's
	// backend in place of this Sidecar's own, nil otherwise
	mail         *SidecarMail
	mailSettings *sidecarMailSettings
	mailBackend  sidecarMailBackend
	// what the mail screens share (sidecar_mail_desk.go), and where it is read, made with the first of them
	mailDesk       *sidecarMailDesk
	mailDeskSource *sidecarMailOwnerSource
	// forwarding's setup for the app's VPN component (sidecar_forward_setup.go), made at the first use
	forwarding *sidecarForwarding
	// what each member changed in the Team's access policy and has not saved (sidecar_team_rules_draft.go)
	teamRulesDrafts sidecarTeamRulesDrafts
	// the approvals and device revocation wrapper (sidecar_approvals.go), made at the first GetApprovals; its
	// tunables, nil for the defaults; and a test's backend in place of this Sidecar's own, nil otherwise
	approvals         *SidecarApprovals
	approvalsSettings *sidecarApprovalsSettings
	approvalsBackend  sidecarApprovalsBackend
	// nil for a Sidecar that no constructor made
	deviceNames *sidecarDeviceNameStore
	// the search wrapper (sidecar_search.go), made at the first GetSearch; its tunables, nil for the defaults; a test's
	// backend in place of this Sidecar's own, nil otherwise; and the host's search state (sidecar_search_host.go), which
	// SetForeground and RunBackgroundSync report to, nil on the remote backend
	search         *SidecarSearch
	searchSettings *sidecarSearchSettings
	searchBackend  sidecarSearchBackend
	searchHost     *sidecarSearchHost
	// DESIGN-COMPUTE §15.3's wrappers, each made once at its accessor's first call (CSURF-M11-01) by the constructor in
	// its area's file, and closed with the Sidecar where the area gives it a close
	compute       *SidecarCompute
	models        *SidecarModels
	plans         *SidecarPlans
	harnessRuns   *SidecarHarnessRuns
	enclaves      *SidecarEnclaves
	agents        *SidecarAgents
	calendar      *SidecarCalendar
	connections   *SidecarConnections
	listeners     *SidecarListeners
	autoApprovals *SidecarAutoApprovals
	redactions    *SidecarRedactions

	// the tunings this app runs itself (sidecar_tuning_here.go), made with the first page that shows them
	tunings *sidecarTuningHere

	// The remote harness controller, made at the first RemoteHarnesses call.
	remoteHarnesses    *SidecarRemoteHarnesses
	harnessPreferences *SidecarHarnessPreferences
	// The person's programs (sidecar_programs.go), made at the first Programs call.
	programs *SidecarPrograms
	// The member’s open questions and work (sidecar_threads.go).
	threads *SidecarThreads
	// The cloud setup wizard's calls (sidecar_cloud_setup.go), made at the first CloudSetup call.
	cloudSetup *SidecarCloudSetup

	// the disclosures' locale and what Disclosures() last returned per id (sidecar_disclosures.go), made at its first use
	disclosures *sidecarDisclosureMemory
	// the Account and Team screens' view controller (sidecar_team.go), made at the first Team and closed with the Sidecar
	team *SidecarTeam
	// the Connected apps controller, made at the first ConnectedApps and closed with the Sidecar
	connectedApps *SidecarConnectedApps
	// the storage view controller (sidecar_storage.go), made at the first Storage and closed with the Sidecar
	storage *SidecarStorage
	// SetStorageFolders', nil for a host whose folders are paths
	storageFolders SidecarStorageFolders
	// ends the use of a phone's given folders, nil for none (sidecar_given_folders.go)
	removeGivenFolders func()
	// the public names' sign-in controller (sidecar_tls_sign_in.go), made at the first TlsSignIn and closed with the
	// Sidecar
	tlsSignIn *SidecarTlsSignIn
	// the app process's support log ring on the local backend (sidecar_support.go), nil on the remote one or where
	// none opens
	supportLog *sidecarSupportLog
	// the app's compute hosts, as its setters last set them (sidecar_compute_host.go); nil until set
	connectHost          SidecarConnectHost
	localInferenceHost   SidecarLocalInferenceHost
	safetyClassifierHost SidecarSafetyClassifierHost
	// what opens a sign-in's page in a desktop app (sidecar_page_opener.go); nil until set
	pageOpener SidecarPageOpener
}

// A Sidecar on the local backend: the instance under settings' StateDir, the app's keyStore wrapping U, networkSpace's
// service urls, and settings' components by name. presenceSigner may be nil, in which case another device approves.
// A StateDir still in use past the configured close wait returns SidecarCodeStateDirBusy and may be retried.
func NewSidecarLocal(networkSpace *NetworkSpace, keyStore SidecarKeyStore, presenceSigner SidecarPresenceSigner, settings *SidecarSettings) (*Sidecar, error) {
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), networkSpace, keyStore, presenceSigner, settings, &sidecarLocalOptions{})
	})
}

// NewSidecarLocal with a test's options. Everything it opened is closed when it refuses.
func newSidecarLocal(
	ctx context.Context,
	networkSpace *NetworkSpace,
	keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner,
	settings *SidecarSettings,
	options *sidecarLocalOptions,
) (*Sidecar, error) {
	if networkSpace == nil {
		return nil, errors.New("a local sidecar needs a network space")
	}
	if keyStore == nil {
		return nil, errors.New("a local sidecar needs the app's key store")
	}
	if settings != nil && settings.Instance == "" {
		class, err := sidecarHostClassOf(settings.HostClass)
		if err != nil {
			return nil, err
		}
		if class.name == SidecarHostClassIos || class.name == SidecarHostClassAndroid {
			return nil, errors.New("a local mobile sidecar needs an explicit instance name")
		}
	}
	settings, err := checkedSidecarSettingsWith(settings, options.backend == nil, options.componentFactoryOf)
	if err != nil {
		return nil, err
	}
	components := settings.Components.getAll()

	coreSettings := sidecar.DefaultSidecarSettings()
	coreSettings.Instance = settings.Instance
	coreSettings.FileDocuments = filedoc.NewTools(nil)
	// its agents read the help that ur's daemon gives its own (sidecar DESIGN-COMPUTE.md section 7.11, CO-257)
	coreSettings.Harness.CommandText = urhelp.AgentText
	// a person who has this app alone gives their network its time zone with it, as ur's daemon does (CO-265)
	coreSettings.DeviceTimeZone = timezone.Device
	hostClass, err := applySidecarHostClass(settings, coreSettings)
	if err != nil {
		return nil, err
	}
	// the class's search, as an app host's: its policy, working set and caps (SDK-M10-02)
	searchHost := newSidecarSearchHost(hostClass, settings.StateDir, options.searchFreeByteCount, options.searchNow)
	searchHost.apply(coreSettings)
	if err := applySidecarServiceUrls(networkSpace, coreSettings); err != nil {
		return nil, err
	}
	// a phone sends its member's mail to addresses outside URnetwork itself, while the app is open
	coreSettings.Connect.SmtpProver = newSidecarSmtpProver(hostClass)
	// the core dials as the app's own api calls and device do (network_space_strategy.go)
	var spaceStrategySettings *connect.ClientStrategySettings
	if networkSpace.clientStrategy != nil && networkSpace.clientStrategySettings != nil {
		spaceStrategySettings = networkSpace.derivedClientStrategySettings()
		coreSettings.Connect.ClientStrategySettings = spaceStrategySettings
	}
	// the app's launches, once the signed policy pins a Cathedral room; no_enclave_provider until then (DESIGN-COMPUTE
	// §11.7's "The device's source")
	coreSettings.Enclave.Client.Provision = sidecar.EnclaveBrokerProvision
	if options.adjustCoreSettings != nil {
		options.adjustCoreSettings(coreSettings)
	}
	applySidecarStorageEngines(coreSettings, options.storageEngines)

	closeDone := make(chan struct{})
	var stateDirOwner *sidecarStateDirOwner
	backend := options.backend
	if backend == nil {
		// The backend makes the directory if necessary. Reserve its identity before opening or sweeping any state.
		backend, err = sidecar.NewSidecarOsBackend(settings.StateDir)
		if err != nil {
			return nil, err
		}
		stateDirOwner, err = claimSidecarStateDir(ctx, settings, closeDone, options.stateDirWaiting)
		if err != nil {
			return nil, err
		}
		defer func() {
			if stateDirOwner != nil {
				stateDirOwner.finish()
			}
		}()
	}
	keyStoreAdapter := newSidecarKeyStoreAdapter(keyStore)
	// §28.7's support log, which the core writes through (sidecar_support.go)
	supportLog := openSidecarSupportLog(settings.StateDir, coreSettings)
	keyStoreAdapter.support = supportLog
	cancelCtx, cancel := context.WithCancel(ctx)
	if spaceStrategySettings != nil && coreSettings.Connect.ClientStrategySettings == spaceStrategySettings {
		coreSettings.Connect.ClientStrategyOpened = func(strategy *connect.ClientStrategy) {
			networkSpace.followClientStrategy(cancelCtx, strategy)
		}
	}
	instance, err := sidecar.NewSidecarInstance(cancelCtx, &sidecar.SidecarInstanceArgs{
		Backend:   backend,
		KeyStore:  keyStoreAdapter,
		MachineId: sidecar.SidecarMachineId(),
		Settings:  coreSettings,
	})
	if err != nil {
		supportLog.failedStartup()
		supportLog.close()
		cancel()
		return nil, err
	}
	// the ring writes once the instance has opened: nothing reaches the state directory while it is locked or failed
	supportLog.startWhenOpen(cancelCtx, instance)
	// one network a Sidecar until several networks land (CORE-M6-01), or the one that started over (sidecar_start_over.go)
	networkId := sidecarHostNetworkId(instance)
	host := &sdkSidecarHost{human: newSidecarInputDialogs(cancelCtx, presenceSigner, !hostClass.foregroundOnly), store: instance.Store(networkId), keyStore: keyStoreAdapter}
	lifecycleHost := &sdkSidecarLifecycleHost{sdkSidecarHost: host, foreground: hostClass.foregroundSettings(settings)}
	var coreHost sidecar.SidecarHost = lifecycleHost
	if options.hostCredentialStores != nil {
		coreHost = &sdkSidecarScannedHost{sdkSidecarLifecycleHost: lifecycleHost, stores: options.hostCredentialStores}
	}
	local, err := sidecar.NewSidecar(cancelCtx, coreHost, nil, coreSettings)
	if err != nil {
		instance.Close()
		supportLog.failedStartup()
		supportLog.close()
		cancel()
		return nil, err
	}
	if signer, ok := presenceSigner.(sidecarBoundSigner); ok {
		signer.bind(cancelCtx, local)
	}
	installSidecarMacFolders(local, hostClass)
	searchHost.setCore(local)
	searchHost.appBackground = hostClass.foregroundOnly && settings.InitiallyPaused
	if hostClass.foregroundOnly {
		local.SetForeground(!settings.InitiallyPaused)
	}

	eventSettings := options.eventSettings
	if eventSettings == nil {
		eventSettings = defaultSidecarEventSettings()
	}
	evsSettings := options.evsSettings
	if evsSettings == nil {
		evsSettings = defaultSidecarEvsSettings()
	}
	socketsSettings := options.socketsSettings
	if socketsSettings == nil {
		socketsSettings = defaultSidecarSocketsSettings()
	}
	self := &Sidecar{
		ctx:                sidecarViewUseContext(cancelCtx, local),
		cancel:             cancel,
		networkSpace:       networkSpace,
		settings:           settings,
		presenceSigner:     presenceSigner,
		events:             newSidecarEventDispatch(cancelCtx, eventSettings),
		componentsNotify:   newSidecarComponentsNotify(cancelCtx),
		host:               host,
		hostClass:          hostClass,
		searchHost:         searchHost,
		foregroundReported: hostClass.foregroundOnly && settings.InitiallyPaused,
		closeDone:          closeDone,
		stateDirOwner:      stateDirOwner,
		local:              local,
		instance:           instance,
		components:         map[string]sidecar.SidecarComponent{},
		componentFactoryOf: options.componentFactoryOf,
		evsSettings:        evsSettings,
		socketsSettings:    socketsSettings,
		supportLog:         supportLog,
	}
	if api := networkSpace.GetApi(); api != nil {
		self.timeZone = api.GetMailLocaleTimeZone
		api.setClientRemovalSigner(self)
	}
	self.deviceNames = newSidecarDeviceNameStore(self)
	self.ctx = withSidecarStorageFailure(self.ctx, local, self.deviceNames.nameOf)
	stateDirOwner = nil // Close now owns release, including after a failed component startup.
	ready := false
	defer func() {
		if !ready {
			self.Close()
		}
	}()
	self.removeEventCallback = local.AddEventCallback(self.events.offerCore)
	self.serveTunings(local)
	followSidecarFetchLanguage(cancelCtx, networkSpace, local)
	if err := installSidecarModelExits(cancelCtx, local); err != nil {
		return nil, fmt.Errorf("the model exit dialer: %w", err)
	}
	self.endAssistants = serveSidecarAssistants(cancelCtx, local, hostClass, coreSettings)
	startSidecarSkills(cancelCtx, local, settings.StateDir, hostClass.foregroundOnly, sidecarInAppLog{})
	// whatever components the app names, the network's label table, which every zone the core's DnsClient fetches
	// writes, and the zone's hints, from the core's first client generation on (the core's dns component, §12.5's
	// label row), as ur daemon adds it to each network's Sidecar; the core closes it with itself
	if _, err := local.AddComponent(local.NewDnsComponent()); err != nil {
		return nil, fmt.Errorf("the dns component: %w", err)
	}
	// the network's label read from api at each client generation, as ur daemon and ur.io's page read it: an app that has
	// fetched no zone still knows the zones its private names answer under (§12.9), and its label, which a program's link
	// and a mail address need
	if _, err := local.AddComponent(local.NewNetworkLabelRefreshComponent(nil)); err != nil {
		return nil, fmt.Errorf("the network's label: %w", err)
	}
	// an Owner's or Admin's app takes a role from somebody who left the group that it follows, as ur daemon does
	if _, err := local.AddComponent(local.NewDirectoryRolesComponent(nil)); err != nil {
		return nil, fmt.Errorf("the roles that follow a group: %w", err)
	}
	// D-TRUST-9's zone watch on a host class that stays up, as ur daemon adds it beside the dns component and as that
	// class runs the CT watch (sidecar_dns_watch.go; QD-1384); a foreground-only class leaves it to the network's daemons
	if watch := newSidecarDnsWatchComponent(local, hostClass, options.dnsWatchSettings); watch != nil {
		if _, err := local.AddComponent(watch); err != nil {
			watch.Close()
			return nil, fmt.Errorf("the zone watch: %w", err)
		}
	}
	for _, name := range components {
		if err := self.addComponent(local, name); err != nil {
			if errors.Is(err, errSidecarComponentNotEnrolled) {
				// built once EnrollWithDevice has enrolled the core, or once a restart's unlock gives it its identity
				// (addDeferredComponents)
				self.deferredComponents = append(self.deferredComponents, name)
				continue
			}
			return nil, fmt.Errorf("component %s: %w", name, err)
		}
	}
	// the key store's wrap of U, as ur daemon opens it at start. A store that is locked, failed or lost creates
	// nothing and leaves the core Locked or Unenrolled(keystore_lost); the app calls Unlock("") once it can answer
	local.Unlock(nil)
	self.localWork.Add(3)
	// a panic in one ends that work alone, not the app
	go connect.HandleError(func() {
		self.addDeferredComponentsOnceIdentified(local, options.deferredComponentsBuilt)
	})
	go connect.HandleError(func() {
		self.addDeferredComponentsAtStore(local)
	})
	go connect.HandleError(func() {
		self.followApprovalNotices(local)
	})
	ready = true
	return self, nil
}

// Leases the approval notices of the logs this app decides from until the Sidecar ends, so that a request raises
// approval_pending while the app runs and wakes it by its push token while it does not (§16.6, §18.7).
func (self *Sidecar) followApprovalNotices(local *sidecar.Sidecar) {
	defer self.localWork.Done()
	local.FollowApprovalNotices(self.ctx)
}

// Builds the components that waited, once the core holds an identity, unless the Sidecar ends first, then calls built
// when it is set: at a restart the keychain's opening, by the Unlock above or the app's own, gives the core its
// identity with no EnrollWithDevice to build them, and a component that needs the identity, tls among them, waits for
// it (TLS-M8-01). A first enrollment builds them in EnrollWithDevice as well; whichever comes second finds none left.
// What the device's closed store refused is built once it opens (addDeferredComponentsAtStore).
func (self *Sidecar) addDeferredComponentsOnceIdentified(local *sidecar.Sidecar, built func()) {
	didBuild := func() bool {
		defer self.localWork.Done()
		if _, err := awaitSidecarIdentity(self.ctx, local); err != nil {
			return false
		}
		self.addDeferredComponents(local)
		return true
	}()
	if didBuild && built != nil {
		built()
	}
}

// Builds the components whose store was not open when they were first built, and the member replica, at each event until
// the Sidecar ends: on Community the core opens this device's island a moment after it adopts the identity, at an
// enrollment and at each start, and a component built in between has no store to reach. A restore from an export that was
// cut keeps the store closed, over a restart too, until the person goes on with it or gives it up, and what comes then
// reads the network's log through the replica.
func (self *Sidecar) addDeferredComponentsAtStore(local *sidecar.Sidecar) {
	defer self.localWork.Done()
	opened := make(chan struct{}, 1)
	remove := local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case opened <- struct{}{}:
		default:
		}
	})
	defer remove()
	for {
		// taken after a build under way ends, so a store that opened during it is seen
		self.deferredBuildLock.Lock()
		waits := self.deferredAtStore
		self.deferredBuildLock.Unlock()
		if waits {
			// a panic ends this pass alone: the next event builds what still waits
			connect.HandleError(func() {
				self.addDeferredComponents(local)
			})
		}
		select {
		case <-opened:
		case <-self.ctx.Done():
			return
		}
	}
}

// Builds name's component by its factory and attaches it to local, keeping it by name. A factory's refusal, its
// errSidecarComponentNotEnrolled among them, attaches nothing.
func (self *Sidecar) addComponent(local *sidecar.Sidecar, name string) error {
	factory, ok := self.componentFactoryOf(name)
	if !ok {
		return fmt.Errorf("the sidecar component %q is not bound in this sdk yet", name)
	}
	component, err := traceWithReturnError(func() (sidecar.SidecarComponent, error) {
		return factory(self.ctx, local, self.settings)
	})
	if err != nil {
		return err
	}
	if component == nil {
		return errors.New("its factory built nothing")
	}
	// a panic in what it runs, such as the component's own binding, refuses this component as its factory's does
	if err := traceWithError(func() error {
		_, err := local.AddComponent(component)
		return err
	}); err != nil {
		// one that panics here too is refused all the same, or the names after it would wait for nothing
		connect.HandleError(component.Close)
		return err
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.components[name] = component
	}()
	if name == SidecarComponentSockets {
		self.serveFileLinks(local)
	}
	return nil
}

// Builds and attaches each component that waited for the enrollment, once EnrollWithDevice has enrolled the core. One
// that still refuses waits on for the next enrollment, its wrapper answering unavailable meanwhile, and the enrollment
// stands: it answers the names that wait. A build already running finishes before this one looks. Each attachment is
// offered to the components listeners once addComponent has published it, so a listener told of it reads it attached
// (AN-51); the constructor's attachments come before the app holds the Sidecar and offer nothing.
func (self *Sidecar) addDeferredComponents(local *sidecar.Sidecar) []string {
	self.deferredBuildLock.Lock()
	defer self.deferredBuildLock.Unlock()
	// Every local member host follows its verified configuration, including one whose
	// exported components use only sockets, mail or forwarding.
	replica, err := local.OpenMemberReplica(self.ctx)
	if err == nil {
		replica.SetPresenceCheck(sidecarPresenceCheckOf(self.presenceSigner))
		hostSidecarMacSchedules(local, self.hostClass)
		if self.settings.Components.Contains(SidecarComponentTls) {
			serveSidecarShares(self.ctx, local, self.hostClass)
		}
	}
	atStore := errors.Is(err, sidecar.ErrStorageStoreUnreachable)
	names := func() []string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		names := self.deferredComponents
		self.deferredComponents = nil
		return names
	}()
	waiting := []string{}
	for _, name := range names {
		if err := self.addComponent(local, name); err != nil {
			waiting = append(waiting, name)
			atStore = atStore || errors.Is(err, sidecar.ErrStorageStoreUnreachable)
		} else if self.componentsNotify != nil {
			self.componentsNotify.offer()
		}
	}
	self.deferredAtStore = atStore
	if 0 < len(waiting) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.deferredComponents = append(waiting, self.deferredComponents...)
	}
	return waiting
}

// The component the factories built under name, nil while none is attached.
func (self *Sidecar) component(name string) sidecar.SidecarComponent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.components[name]
}

// A copy of settings that NewSidecarLocal can run: the default instance for an empty one, an instance name the core
// takes, an absolute StateDir where one is needed, no negative budget, and only components this sdk binds, each
// once.
func checkedSidecarSettings(settings *SidecarSettings, needsStateDir bool) (*SidecarSettings, error) {
	return checkedSidecarSettingsWith(settings, needsStateDir, sidecarComponentFactoryOf)
}

// checkedSidecarSettings with the factories of factoryOf.
func checkedSidecarSettingsWith(settings *SidecarSettings, needsStateDir bool, factoryOf func(name string) (sidecarComponentFactory, bool)) (*SidecarSettings, error) {
	if settings == nil {
		return nil, errors.New("a local sidecar needs settings")
	}
	checked := &SidecarSettings{
		Instance:                   settings.Instance,
		StateDir:                   settings.StateDir,
		StateDirCloseWaitMillis:    settings.StateDirCloseWaitMillis,
		ForegroundPauseGraceMillis: settings.ForegroundPauseGraceMillis,
		InitiallyPaused:            settings.InitiallyPaused,
		Components:                 NewStringList(),
		MemoryBudgetByteCount:      settings.MemoryBudgetByteCount,
		SessionCopyByteCount:       settings.SessionCopyByteCount,
		HostClass:                  settings.HostClass,
		DaemonSocketDir:            settings.DaemonSocketDir,
	}
	if _, err := sidecarHostClassOf(settings.HostClass); err != nil {
		return nil, err
	}
	instance, err := sidecar.SidecarInstanceName(settings.Instance)
	if err != nil {
		return nil, err
	}
	checked.Instance = instance
	if needsStateDir && (settings.StateDir == "" || !filepath.IsAbs(settings.StateDir)) {
		return nil, errors.New("a local sidecar's StateDir must be an absolute directory")
	}
	if checked.StateDirCloseWaitMillis < 0 || math.MaxInt64/int64(time.Millisecond) < checked.StateDirCloseWaitMillis {
		return nil, errors.New("a sidecar's StateDir close wait is out of range")
	}
	if checked.StateDirCloseWaitMillis == 0 {
		checked.StateDirCloseWaitMillis = DefaultSidecarSettings().StateDirCloseWaitMillis
	}
	if checked.ForegroundPauseGraceMillis < 0 || math.MaxInt64/int64(time.Millisecond) < checked.ForegroundPauseGraceMillis {
		return nil, errors.New("a sidecar's foreground grace is out of range")
	}
	if checked.ForegroundPauseGraceMillis == 0 {
		checked.ForegroundPauseGraceMillis = DefaultSidecarSettings().ForegroundPauseGraceMillis
	}
	if settings.MemoryBudgetByteCount < 0 {
		return nil, errors.New("a sidecar's memory budget must not be negative")
	}
	if settings.SessionCopyByteCount < 0 {
		return nil, errors.New("a sidecar's limit for the text of runs must not be negative")
	}
	if settings.Components != nil {
		for _, name := range settings.Components.getAll() {
			if !slices.Contains(sidecarComponentNames, name) {
				return nil, fmt.Errorf("no sidecar component %q", name)
			}
			if checked.Components.Contains(name) {
				return nil, fmt.Errorf("the sidecar component %q is named twice", name)
			}
			if _, ok := factoryOf(name); !ok {
				return nil, fmt.Errorf("the sidecar component %q is not bound in this sdk yet", name)
			}
			checked.Components.Add(name)
		}
	}
	return checked, nil
}

// The backends, under the lock.
func (self *Sidecar) backends() (*sidecar.Sidecar, sidecarBackend) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.local, self.remote
}

// The backends of a Sidecar that is open, none of one that closed. Called with stateLock held.
func (self *Sidecar) openBackendsWithLock() (*sidecar.Sidecar, sidecarBackend) {
	if self.closed {
		return nil, nil
	}
	return self.local, self.remote
}

// This sidecar's sidecar_id, nil before it has one: while its keychain has never opened, and before enrollment.
func (self *Sidecar) GetSidecarId() *Id {
	sidecarId, err := traceWithReturn(func() *Id {
		local, remote := self.backends()
		if local != nil {
			identity := local.Identity()
			if identity == nil {
				return nil
			}
			return newId([16]byte(identity.SidecarId))
		}
		if remote != nil {
			return remote.sidecarId()
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return sidecarId
}

// Calls listener with each event from here on, in order, on a Go thread, until the answer closes (§18.5).
func (self *Sidecar) AddEventListener(listener SidecarEventListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil {
			return newSub(func() {})
		}
		remove := self.events.addListener(listener)
		var once sync.Once
		return newSub(func() {
			once.Do(remove)
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Ends the Sidecar without waiting: no event reaches a listener after it returns, the core's run loop ends its
// generation and closes each component, and then the instance closes. Safe to call again and from a listener.
func (self *Sidecar) Close() {
	trace(func() {
		var local *sidecar.Sidecar
		var instance *sidecar.SidecarInstance
		var remote sidecarBackend
		var removeEventCallback func()
		var evs *SidecarEvs
		var directory *SidecarDirectory
		var mail *SidecarMail
		var approvals *SidecarApprovals
		var search *SidecarSearch
		var team *SidecarTeam
		var connectedApps *SidecarConnectedApps
		var storage *SidecarStorage
		var tlsSignIn *SidecarTlsSignIn
		var computeWrappers []any
		var tunings *sidecarTuningHere
		var fileShares *sidecar.SidecarFileShares
		var endAssistants func()
		alreadyClosed := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return true
			}
			self.closed = true
			local, instance, remote, removeEventCallback = self.local, self.instance, self.remote, self.removeEventCallback
			evs = self.evs
			directory = self.directory
			mail = self.mail
			approvals = self.approvals
			search = self.search
			team = self.team
			connectedApps = self.connectedApps
			storage = self.storage
			tlsSignIn = self.tlsSignIn
			computeWrappers = self.computeWrappersWithLock()
			tunings = self.tunings
			fileShares = self.fileShares
			endAssistants = self.endAssistants
			return false
		}()
		if alreadyClosed {
			return
		}
		if removeEventCallback != nil {
			removeEventCallback()
		}
		self.events.close()
		// nor does a components change (sidecar_component_state.go)
		if self.componentsNotify != nil {
			self.componentsNotify.close()
		}
		// no repo change reaches a listener after Close returns, as no event does
		if evs != nil {
			evs.close()
		}
		// nor a page of the directory, whose open view closes with it
		if directory != nil {
			directory.close()
		}
		// and a mail call in flight answers unavailable
		if mail != nil {
			mail.close()
		}
		// as does an approvals call, and no pending list reaches a listener after it
		if approvals != nil {
			approvals.close()
		}
		// and every open search ends, its pages with it
		if search != nil {
			search.close()
		}
		if self.networkSpace != nil {
			if api := self.networkSpace.GetApi(); api != nil {
				api.dropClientRemovalSigner(self)
			}
		}
		// and the team's reader stops, no listener hearing it after, and the Api it held is dropped
		if team != nil {
			team.close()
		}
		if connectedApps != nil {
			connectedApps.close()
		}
		// and no storage state reaches a listener after it, an act in flight answering closed
		if storage != nil {
			storage.close()
		}
		// and no sign-in state reaches a listener after it, a write in flight answering closed
		if tlsSignIn != nil {
			tlsSignIn.close()
		}
		// and each compute wrapper its area gives a close ends what it holds (§15.3)
		for _, wrapper := range computeWrappers {
			if closer, ok := wrapper.(sidecarComputeWrapperCloser); ok {
				closer.close()
			}
		}
		// and no witness goes to the VPN component after it
		self.stopForwarding()
		if remote != nil {
			remote.close()
		}
		if local == nil {
			self.cancel()
			close(self.closeDone)
			return
		}
		// no file link is served after it, and each stands for the next run
		if fileShares != nil {
			fileShares.Close()
		}
		// what an assistant did here is recorded while the core still can
		if endAssistants != nil {
			endAssistants()
		}
		// a tuning stops before what it runs on, so it says that the app ended it
		tunings.cancel()
		local.Close()
		go func() {
			defer self.finishClose()
			// what a tuning paid for is written down while the core still can
			tunings.close()
			// the instance outlives the run loop, which seals its last writes through it
			local.CloseAndWait(context.Background())
			self.cancel()
			self.localWork.Wait()
			instance.Close()
			// the app's stop, recorded once the core can write nothing more (sidecar_support.go)
			self.supportLog.close()
			// the child token's session goes once no generation can read it
			if self.host != nil {
				if session := self.host.swapSession(nil); session != nil {
					session.close()
				}
			}
		}()
	})
}

// Close, then waits until the core's run loop has ended and the instance has closed, or ctx ends. Go only: never
// from a listener, which it may wait for (connect/CODESTYLE.md:171).
func (self *Sidecar) CloseAndWait(ctx context.Context) error {
	self.Close()
	select {
	case <-self.closeDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// The core of a local Sidecar, nil on the remote backend. Go only: gobind skips it, and an app never holds a
// sidecar-package value.
func (self *Sidecar) Core() *sidecar.Sidecar {
	local, _ := self.backends()
	return local
}

// What a compute wrapper's constructor and an area's sdk function are given: the Sidecar's ctx, which ends at its
// Close, and its backends, the core on the local backend or the daemon on the remote one, whose methods are each
// area's (sidecarBackend.call). Read before stateLock is taken, since a wrapper's constructor runs under it and must
// neither block nor take it.
type sidecarComputeArgs struct {
	support *sidecarSupportLog
	ctx     context.Context
	local   *sidecar.Sidecar
	remote  sidecarBackend
	// The app's presence key for an act this device signs, nil for none.
	presence sidecar.SidecarPresenceCheck
	// The most recent app-wide report, when a new local Harness joins after that report.
	foreground *bool
	// The local app's events context retires Work before core teardown.
	harnessWorkCtx context.Context
	// The owner's close flag also fences admission while event removal is in progress.
	harnessWorkClosed func() bool
	// See Sidecar.timeZone.
	timeZone func() string
}

// This Sidecar's args, read under stateLock.
func (self *Sidecar) computeArgs() *sidecarComputeArgs {
	local, remote := self.backends()
	return &sidecarComputeArgs{ctx: self.ctx, local: local, remote: remote, support: self.supportLog,
		presence: sidecarPresenceCheckOf(self.presenceSigner), timeZone: self.timeZone}
}

// What a compute wrapper implements, in its area's file, to end what it holds at the Sidecar's Close.
type sidecarComputeWrapperCloser interface {
	close()
}

// The compute wrappers made so far, for Close. Called with stateLock held.
func (self *Sidecar) computeWrappersWithLock() []any {
	wrappers := []any{}
	add := func(wrapper any, made bool) {
		if made {
			wrappers = append(wrappers, wrapper)
		}
	}
	add(self.compute, self.compute != nil)
	add(self.models, self.models != nil)
	add(self.plans, self.plans != nil)
	add(self.harnessRuns, self.harnessRuns != nil)
	add(self.enclaves, self.enclaves != nil)
	add(self.agents, self.agents != nil)
	add(self.calendar, self.calendar != nil)
	add(self.connections, self.connections != nil)
	add(self.listeners, self.listeners != nil)
	add(self.autoApprovals, self.autoApprovals != nil)
	add(self.redactions, self.redactions != nil)
	add(self.remoteHarnesses, self.remoteHarnesses != nil)
	add(self.harnessPreferences, self.harnessPreferences != nil)
	add(self.programs, self.programs != nil)
	add(self.threads, self.threads != nil)
	add(self.cloudSetup, self.cloudSetup != nil)
	return wrappers
}

// A Harness on this Sidecar (§15.3, §7): its settings as JSON, the agents it launches and the events it emits
// (sidecar_harness.go).
func (self *Sidecar) NewHarness(settingsJson string) (*SidecarHarness, error) {
	return traceWithReturnError(func() (*SidecarHarness, error) {
		self.foregroundLock.Lock()
		defer self.foregroundLock.Unlock()
		args := self.computeArgs()
		if args.local != nil && self.events != nil {
			args.harnessWorkCtx = self.events.ctx
			args.harnessWorkClosed = func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				return self.closed
			}
		}
		if self.foregroundReported && args.local != nil {
			foreground := self.foreground
			args.foreground = &foreground
		}
		harness, err := newSidecarHarness(args, settingsJson)
		if err == nil && args.local != nil {
			self.foregroundHarness = harness
		}
		if err == nil {
			self.stateLock.Lock()
			self.openedHarness = harness
			self.stateLock.Unlock()
		}
		return harness, err
	})
}

// The bot's harness, opened where none is: two windows that open at once share one.
func (self *Sidecar) openBotHarness(settingsJson string) (*SidecarHarness, error) {
	self.openHarnessLock.Lock()
	defer self.openHarnessLock.Unlock()
	if harness := self.botHarness(); harness != nil {
		return harness, nil
	}
	return self.NewHarness(settingsJson)
}

// The harness the bot opened on this Sidecar, nil before it has: the views of its runs share it, since a second one
// would take its place as the app's.
func (self *Sidecar) botHarness() *SidecarHarness {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.openedHarness
}

// The member's remote harnesses (§7.10 and §15.3, sidecar_remote_harnesses.go).
func (self *Sidecar) RemoteHarnesses() *SidecarRemoteHarnesses {
	remoteHarnesses, _ := traceWithReturn(func() *SidecarRemoteHarnesses {
		return sidecarComputeWrapperOf(self, &self.remoteHarnesses, newSidecarRemoteHarnesses)
	})
	return remoteHarnesses
}

// The person's programs: the list, a program's page, Run, Stop and Favorite, and the shell of export, import, trust,
// share and schedule (DESIGN-COMPUTE §29.6, §15.3; sidecar_programs.go).
func (self *Sidecar) Programs() *SidecarPrograms {
	programs, _ := traceWithReturn(func() *SidecarPrograms {
		return sidecarComputeWrapperOf(self, &self.programs, newSidecarPrograms)
	})
	return programs
}

// The signed-in person's open questions, work and reported problems (DESIGN-COMPUTE §36.11).
func (self *Sidecar) Threads() *SidecarThreads {
	threads, _ := traceWithReturn(func() *SidecarThreads {
		return sidecarComputeWrapperOf(self, &self.threads, newSidecarThreads)
	})
	return threads
}

// The cloud setup wizard's calls: resources in the person's own Google Cloud project or AWS account (owner decision
// 817; §18.5's CloudSetup(), D-SDK-38, D-SDK-39; sidecar_cloud_setup.go). Nil on js (sidecar_cloud_setup_js.go).
func (self *Sidecar) CloudSetup() *SidecarCloudSetup {
	cloudSetup, _ := traceWithReturn(func() *SidecarCloudSetup {
		return sidecarComputeWrapperOf(self, &self.cloudSetup, func(args *sidecarComputeArgs) *SidecarCloudSetup {
			return newSidecarCloudSetup(args, self)
		})
	})
	return cloudSetup
}

// The compute balance, purchases, auto-renew, budgets and the spend view (§15.3, §9; sidecar_compute.go).
func (self *Sidecar) Compute() *SidecarCompute {
	compute, _ := traceWithReturn(func() *SidecarCompute {
		return sidecarComputeWrapperOf(self, &self.compute, func(args *sidecarComputeArgs) *SidecarCompute {
			compute := newSidecarCompute(args)
			compute.owner = self
			return compute
		})
	})
	return compute
}

// Attached sessions and tasks. Independent of Harness().Runs, the storage view.
func (self *Sidecar) HarnessRuns() *SidecarHarnessRuns {
	runs, _ := traceWithReturn(func() *SidecarHarnessRuns {
		return sidecarComputeWrapperOf(self, &self.harnessRuns, newSidecarHarnessRuns)
	})
	return runs
}

// The model catalog, local model pulls and the person's models key (§15.3, §6, §16.4; sidecar_models.go).
func (self *Sidecar) Models() *SidecarModels {
	models, _ := traceWithReturn(func() *SidecarModels {
		return sidecarComputeWrapperOf(self, &self.models, newSidecarModels)
	})
	return models
}

// A member's personal model subscriptions and device permissions (§30).
func (self *Sidecar) Plans() *SidecarPlans {
	plans, _ := traceWithReturn(func() *SidecarPlans {
		return sidecarComputeWrapperOf(self, &self.plans, func(args *sidecarComputeArgs) *SidecarPlans { return newSidecarPlans(args, self) })
	})
	return plans
}

// The network's enclaves (§15.3, §11; sidecar_enclaves.go).
func (self *Sidecar) Enclaves() *SidecarEnclaves {
	enclaves, _ := traceWithReturn(func() *SidecarEnclaves {
		return sidecarComputeWrapperOf(self, &self.enclaves, newSidecarEnclaves)
	})
	return enclaves
}

// A terminal session over the bundled SSH to host as user, cols by rows, its output to listener (§15.3, §12;
// sidecar_ssh.go).
func (self *Sidecar) OpenSsh(host string, user string, cols int, rows int, listener SidecarSshListener) (*SidecarSshSession, error) {
	return traceWithReturnError(func() (*SidecarSshSession, error) {
		return openSidecarSsh(self.computeArgs(), host, user, cols, rows, listener)
	})
}

// The sidecar skill's agents, their inboxes and the agent graph (§15.3, §20; sidecar_agents.go). A wrapper first made
// after Close took the wrappers it ends admits no listener, since the Sidecar's ctx can outlive Close until the core's
// teardown ends.
func (self *Sidecar) Agents() *SidecarAgents {
	agents, _ := traceWithReturn(func() *SidecarAgents {
		return sidecarComputeWrapperOf(self, &self.agents, func(args *sidecarComputeArgs) *SidecarAgents {
			agents := newSidecarAgents(args)
			// under stateLock, where Close sets closed and takes the wrappers
			if self.closed {
				agents.cancelListeners()
			}
			return agents
		})
	})
	return agents
}

// The person's calendar links and events (§15.3, §23; sidecar_calendar.go).
func (self *Sidecar) Calendar() *SidecarCalendar {
	calendar, _ := traceWithReturn(func() *SidecarCalendar {
		return sidecarComputeWrapperOf(self, &self.calendar, func(args *sidecarComputeArgs) *SidecarCalendar {
			return newSidecarCalendar(args, self)
		})
	})
	return calendar
}

// The member's connected services (§15.3, §25; sidecar_connections.go).
func (self *Sidecar) Connections() *SidecarConnections {
	connections, _ := traceWithReturn(func() *SidecarConnections {
		return sidecarComputeWrapperOf(self, &self.connections, func(args *sidecarComputeArgs) *SidecarConnections {
			return newSidecarConnections(args, self)
		})
	})
	return connections
}

// The network's listeners (§15.3, §26; sidecar_listeners.go).
func (self *Sidecar) Listeners() *SidecarListeners {
	listeners, _ := traceWithReturn(func() *SidecarListeners {
		return sidecarComputeWrapperOf(self, &self.listeners, newSidecarListeners)
	})
	return listeners
}

// Every disclosure of the newest verified policy, as JSON (§15.3, §2.8; sidecar_disclosures.go).
func (self *Sidecar) Disclosures() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return sidecarDisclosures(self.computeArgs(), self.disclosureMemoryOf())
	})
}

// The person's acknowledgment of disclosure id, their act in the app's UI after it showed the whole text (§15.3,
// §2.8, D-CSURF-1; sidecar_disclosures.go). No tool, MCP call or RPC reaches it.
func (self *Sidecar) AckDisclosure(id string) error {
	return traceWithError(func() error {
		return ackSidecarDisclosure(self.computeArgs(), self.disclosureMemoryOf(), id)
	})
}

// An Owner's or Admin's acknowledgment of disclosure id for the network, from the app's network settings (§15.3,
// §2.8, CO-41; sidecar_disclosures.go).
func (self *Sidecar) AckNetworkDisclosure(id string) error {
	return traceWithError(func() error {
		return ackSidecarNetworkDisclosure(self.computeArgs(), self.disclosureMemoryOf(), id)
	})
}

// The person's automatic approvals: their mode, the network's limit and the day's digest (§15.3, §27;
// sidecar_auto_approvals.go).
func (self *Sidecar) AutoApprovals() *SidecarAutoApprovals {
	autoApprovals, _ := traceWithReturn(func() *SidecarAutoApprovals {
		return sidecarComputeWrapperOf(self, &self.autoApprovals, newSidecarAutoApprovals)
	})
	return autoApprovals
}

// The app's browser seam for connected services (§15.3, §25.5; sidecar_compute_host.go).
func (self *Sidecar) SetConnectHost(host SidecarConnectHost) {
	trace(func() {
		setSidecarComputeHost(self, &self.connectHost, host, sidecarConnectHostAdapter)
	})
}

// The app's local inference engine (§15.3, §6.5; sidecar_compute_host.go).
func (self *Sidecar) SetLocalInferenceHost(host SidecarLocalInferenceHost) {
	trace(func() {
		setSidecarComputeHost(self, &self.localInferenceHost, host, sidecarLocalInferenceHostAdapter)
	})
}

// The app's safety classifier (§15.3, §27.5; sidecar_compute_host.go).
func (self *Sidecar) SetSafetyClassifierHost(host SidecarSafetyClassifierHost) {
	trace(func() {
		setSidecarComputeHost(self, &self.safetyClassifierHost, host, sidecarSafetyClassifierHostAdapter)
	})
}
