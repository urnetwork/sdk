package sdk

// Fixed IP's backup on the composed path (advanced_provider_settings.go,
// connect ip_remote_multi_client_sticky_backup.go): the user's settings in a
// LocalState, the profile it builds, a DeviceLocal that installs it, and the
// connection's real windows, against an in-process network of providers. Every
// test runs in a synctest bubble, so the connection's own timers (the
// transport-down hold, the fixed exit's recheck, evaluation and verdict
// deadlines) run at their production values on the bubble's clock, and a bound
// below is virtual time.

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// One provider of the network: a real connect client that acknowledges what
// the window clients send it. It forwards no traffic anywhere.
type testingFixedIpProvider struct {
	clientId connect.Id
	client   *connect.Client
}

// The routes between one window client and one provider, both directions.
type testingFixedIpRoutes struct {
	// removes both halves
	unwire func()
	// removes the provider's half only, and drops what the window client
	// sends from then on, unacknowledged
	kill func()
}

// An in-process network for the connection's windows, as its generator: the
// platform's answers (discovery of the destination, a provider by name, the
// providers of a place) and the routes from each window client to each
// provider, all set by the test.
//
// A provider can be:
//   - listed: the platform answers it, by name, in discovery and in its place;
//   - reachable: a new window client gets routes to it;
//   - dead: what its window clients send it is taken and dropped, so nothing
//     is acknowledged, while their routes stay up, as a provider that left
//     the platform (killProvider).
//
// Safe for concurrent use.
type testingFixedIpNetwork struct {
	ctx context.Context
	// how long the platform takes to answer discovery and a provider by name,
	// set before the connection
	answerDelay time.Duration

	stateLock         sync.Mutex
	clientIdProviders map[connect.Id]*testingFixedIpProvider
	// what discovery of the connection's destination answers, in order
	discoveredClientIds []connect.Id
	listedClientIds     map[connect.Id]bool
	reachableClientIds  map[connect.Id]bool
	// the providers of each place or collection, by its id
	placeIdClientIds  map[connect.Id][]connect.Id
	excludedClientIds map[connect.Id]bool
	// window client id -> provider id -> routes
	windowClientIdProviderRoutes map[connect.Id]map[connect.Id]*testingFixedIpRoutes
	// every provider asked for by name, in order
	namedClientIds []connect.Id
	// every place asked for, in order
	placeIds []connect.Id
}

func newTestingFixedIpNetwork(ctx context.Context) *testingFixedIpNetwork {
	return &testingFixedIpNetwork{
		ctx:                          ctx,
		clientIdProviders:            map[connect.Id]*testingFixedIpProvider{},
		listedClientIds:              map[connect.Id]bool{},
		reachableClientIds:           map[connect.Id]bool{},
		placeIdClientIds:             map[connect.Id][]connect.Id{},
		excludedClientIds:            map[connect.Id]bool{},
		windowClientIdProviderRoutes: map[connect.Id]map[connect.Id]*testingFixedIpRoutes{},
	}
}

// Adds a listed, reachable provider with a generated id.
func (self *testingFixedIpNetwork) addProvider() connect.Id {
	clientId := connect.NewId()
	settings := connect.DefaultClientSettings()
	settings.Log = connect.NewNoopLogger()
	client := connect.NewClient(self.ctx, clientId, connect.NewNoContractClientOob(), settings)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clientIdProviders[clientId] = &testingFixedIpProvider{
		clientId: clientId,
		client:   client,
	}
	self.listedClientIds[clientId] = true
	self.reachableClientIds[clientId] = true
	return clientId
}

// Ends every provider and waits for each.
func (self *testingFixedIpNetwork) close(t *testing.T) {
	providers := func() []*testingFixedIpProvider {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		providers := []*testingFixedIpProvider{}
		for _, provider := range self.clientIdProviders {
			providers = append(providers, provider)
		}
		return providers
	}()
	for _, provider := range providers {
		provider.client.Cancel()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := provider.client.CloseAndWait(ctx); err != nil {
			t.Errorf("provider close: %v", err)
		}
		cancel()
	}
}

func (self *testingFixedIpNetwork) setDiscovered(clientIds ...connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.discoveredClientIds = slices.Clone(clientIds)
}

func (self *testingFixedIpNetwork) setPlace(placeId connect.Id, clientIds ...connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.placeIdClientIds[placeId] = slices.Clone(clientIds)
}

// The provider comes back: listed, and reachable by every new window client.
func (self *testingFixedIpNetwork) setOnline(clientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listedClientIds[clientId] = true
	self.reachableClientIds[clientId] = true
}

// The provider leaves the platform: no longer listed, and no new window client
// reaches it. The routes window clients already have stay, as they would.
func (self *testingFixedIpNetwork) setOffline(clientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listedClientIds[clientId] = false
	self.reachableClientIds[clientId] = false
}

// The provider stays listed, so the platform answers it, but no new window
// client reaches it: a try of it fails its evaluation.
func (self *testingFixedIpNetwork) setUnreachable(clientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reachableClientIds[clientId] = false
}

// The provider dies: it is no longer listed or reachable, and what every
// window client sends it from now on is dropped unacknowledged. The window
// clients keep their routes, so none of them is in an outage of ours.
func (self *testingFixedIpNetwork) killProvider(clientId connect.Id) {
	kills := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listedClientIds[clientId] = false
		self.reachableClientIds[clientId] = false
		kills := []func(){}
		for _, providerRoutes := range self.windowClientIdProviderRoutes {
			if routes, ok := providerRoutes[clientId]; ok {
				kills = append(kills, routes.kill)
			}
		}
		return kills
	}()
	for _, kill := range kills {
		kill()
	}
}

// The device loses its own route to the window client's provider: every route
// of the window client goes, which leaves its route set empty, as a platform
// connection that died.
func (self *testingFixedIpNetwork) cutWindowClient(windowClientId connect.Id) {
	routes := func() map[connect.Id]*testingFixedIpRoutes {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		routes := self.windowClientIdProviderRoutes[windowClientId]
		delete(self.windowClientIdProviderRoutes, windowClientId)
		return routes
	}()
	for _, route := range routes {
		route.unwire()
	}
}

func (self *testingFixedIpNetwork) requests() (namedClientIds []connect.Id, placeIds []connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.namedClientIds), slices.Clone(self.placeIds)
}

func (self *testingFixedIpNetwork) answerableWithLock(clientId connect.Id, excludeDestinations []connect.MultiHopId) bool {
	return self.listedClientIds[clientId] &&
		!self.excludedClientIds[clientId] &&
		!slices.Contains(excludeDestinations, connect.RequireMultiHopId(clientId))
}

// Implements connect.MultiClientGenerator: discovery of the destination.
func (self *testingFixedIpNetwork) NextDestinations(count int, excludeDestinations []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	time.Sleep(self.answerDelay)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	destinations := map[connect.MultiHopId]connect.DestinationStats{}
	for _, clientId := range self.discoveredClientIds {
		if self.answerableWithLock(clientId, excludeDestinations) {
			destinations[connect.RequireMultiHopId(clientId)] = connect.DestinationStats{}
		}
	}
	return destinations, nil
}

// Implements connect.MultiClientGeneratorWithClientId: a provider by name,
// answered while it is listed and not excluded.
func (self *testingFixedIpNetwork) NextDestinationsForClientId(clientId connect.Id, excludeDestinations []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	time.Sleep(self.answerDelay)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.namedClientIds = append(self.namedClientIds, clientId)
	destinations := map[connect.MultiHopId]connect.DestinationStats{}
	if self.answerableWithLock(clientId, excludeDestinations) {
		destinations[connect.RequireMultiHopId(clientId)] = connect.DestinationStats{}
	}
	return destinations, nil
}

// Implements connect.MultiClientGeneratorWithSpecs: the providers of a place
// or collection.
func (self *testingFixedIpNetwork) NextDestinationsForSpecs(specs []*connect.ProviderSpec, count int, excludeDestinations []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	destinations := map[connect.MultiHopId]connect.DestinationStats{}
	for _, spec := range specs {
		var placeId *connect.Id
		switch {
		case spec.LocationId != nil:
			placeId = spec.LocationId
		case spec.LocationGroupId != nil:
			placeId = spec.LocationGroupId
		}
		if placeId == nil {
			continue
		}
		self.placeIds = append(self.placeIds, *placeId)
		for _, clientId := range self.placeIdClientIds[*placeId] {
			if self.answerableWithLock(clientId, excludeDestinations) {
				destinations[connect.RequireMultiHopId(clientId)] = connect.DestinationStats{}
			}
		}
	}
	return destinations, nil
}

// Implements connect.MultiClientGeneratorExcluder, which the user's removal of
// a provider calls (RemoteUserNatMultiClient.RemoveProvider).
func (self *testingFixedIpNetwork) ExcludeClientId(clientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.excludedClientIds[clientId] = true
}

func (self *testingFixedIpNetwork) NewClientArgs() (*connect.MultiClientGeneratorClientArgs, error) {
	return &connect.MultiClientGeneratorClientArgs{
		ClientId: connect.NewId(),
	}, nil
}

func (self *testingFixedIpNetwork) RemoveClientArgs(args *connect.MultiClientGeneratorClientArgs) {
}

func (self *testingFixedIpNetwork) RemoveClientWithArgs(client *connect.Client, args *connect.MultiClientGeneratorClientArgs) {
	self.cutWindowClient(client.ClientId())
}

func (self *testingFixedIpNetwork) NewClientSettings() *connect.ClientSettings {
	settings := connect.DefaultClientSettings()
	settings.Log = connect.NewNoopLogger()
	return settings
}

// A discovered destination, not a chosen peer.
func (self *testingFixedIpNetwork) FixedDestinationSize() (int, bool) {
	return 0, false
}

// A window client with routes to every reachable provider. A send leaves only
// on the route of its destination.
func (self *testingFixedIpNetwork) NewClient(ctx context.Context, args *connect.MultiClientGeneratorClientArgs, clientSettings *connect.ClientSettings) (*connect.Client, error) {
	client := connect.NewClient(ctx, args.ClientId, connect.NewNoContractClientOob(), clientSettings)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	providerRoutes := map[connect.Id]*testingFixedIpRoutes{}
	for clientId, provider := range self.clientIdProviders {
		if self.reachableClientIds[clientId] {
			providerRoutes[clientId] = testingWireFixedIpProvider(self.ctx, client, provider)
		}
	}
	self.windowClientIdProviderRoutes[args.ClientId] = providerRoutes
	return client, nil
}

// Routes the window client and the provider to each other. ctx bounds the
// drop of a killed provider's route.
func testingWireFixedIpProvider(ctx context.Context, client *connect.Client, provider *testingFixedIpProvider) *testingFixedIpRoutes {
	toProvider := make(connect.Route)
	toClient := make(connect.Route)
	clientSend := connect.NewSendClientTransport(connect.DestinationId(provider.clientId))
	clientReceive := connect.NewReceiveGatewayTransport()
	client.RouteManager().UpdateTransport(clientSend, []connect.Route{toProvider})
	client.RouteManager().UpdateTransport(clientReceive, []connect.Route{toClient})
	client.ContractManager().AddNoContractPeer(provider.clientId)
	providerSend := connect.NewSendClientTransport(connect.DestinationId(client.ClientId()))
	providerReceive := connect.NewReceiveGatewayTransport()
	provider.client.RouteManager().UpdateTransport(providerReceive, []connect.Route{toProvider})
	provider.client.RouteManager().UpdateTransport(providerSend, []connect.Route{toClient})
	provider.client.ContractManager().AddNoContractPeer(client.ClientId())
	unwireProvider := func() {
		provider.client.RouteManager().RemoveTransport(providerReceive)
		provider.client.RouteManager().RemoveTransport(providerSend)
	}
	return &testingFixedIpRoutes{
		unwire: func() {
			client.RouteManager().RemoveTransport(clientSend)
			client.RouteManager().RemoveTransport(clientReceive)
			unwireProvider()
		},
		kill: func() {
			unwireProvider()
			go func() {
				for {
					select {
					case message := <-toProvider:
						connect.MessagePoolReturn(message)
					case <-ctx.Done():
						return
					}
				}
			}()
		},
	}
}

// Hears each change of what waitConnected reads, coalesced: the window's
// status and its connected providers. The status counts the providers and does
// not name them, so an exit replaced by another before the device reads its
// window again changes no status, only the providers.
type testingFixedIpWindowListener struct {
	changed chan struct{}
}

func (self *testingFixedIpWindowListener) notify() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

func (self *testingFixedIpWindowListener) WindowStatusChanged(windowStatus *WindowStatus) {
	self.notify()
}

func (self *testingFixedIpWindowListener) ConnectedProviderLocationsChanged() {
	self.notify()
}

// A connected device on the network, with the user's settings in a local
// state of its own.
type testingFixedIpDevice struct {
	network    *testingFixedIpNetwork
	localState *LocalState
	device     *DeviceLocal
	listener   *testingFixedIpWindowListener
	location   *ConnectLocation
}

// The window type every test connects in: Web, as the apps call it.
const testingFixedIpWindowType = WindowTypeQuality

// Must be called inside the test's bubble. The device has no profile and no
// connection yet.
func newTestingFixedIpDevice(t *testing.T, network *testingFixedIpNetwork) *testingFixedIpDevice {
	t.Helper()
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)

	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		return network
	}
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "fixed-ip-backup", "test", "0",
		fixture.instanceId, settings, connect.NewId(), false,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("device close: %v", err)
		}
	})
	// no dns interception: the connection's own windows only
	device.SetUpgradeMuxSettings(nil)
	listener := &testingFixedIpWindowListener{
		changed: make(chan struct{}, 1),
	}
	statusSub := device.AddWindowStatusChangeListener(listener)
	t.Cleanup(statusSub.Close)
	locationsSub := device.AddConnectedProviderLocationChangeListener(listener)
	t.Cleanup(locationsSub.Close)
	return &testingFixedIpDevice{
		network:    network,
		localState: localState,
		device:     device,
		listener:   listener,
		location: &ConnectLocation{
			ConnectLocationId: &ConnectLocationId{LocationId: NewId()},
			Name:              "destination-place",
		},
	}
}

// Sets the profile the apps build from the user's settings.
func (self *testingFixedIpDevice) applyProfile(windowType string, fixedIp bool) {
	self.device.SetPerformanceProfile(self.localState.BuildPerformanceProfile(windowType, fixedIp, false, false))
}

func (self *testingFixedIpDevice) connect(t *testing.T) {
	t.Helper()
	if err := self.device.SetConnectLocationChecked(self.location); err != nil {
		t.Fatal(err)
	}
}

// The providers the connection is connected to, as the provider list shows
// them.
func (self *testingFixedIpDevice) connectedClientIds() []connect.Id {
	clientIds := []connect.Id{}
	for _, location := range self.device.GetConnectedProviderLocations().getAll() {
		clientIds = append(clientIds, location.ClientId.toConnectId())
	}
	slices.SortFunc(clientIds, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	return clientIds
}

// The window clients the connection reaches the provider with.
func (self *testingFixedIpDevice) windowClientIds(clientId connect.Id) []connect.Id {
	_, providerEvents := self.device.windowMonitor().Events()
	windowClientIds := []connect.Id{}
	for windowClientId, providerEvent := range providerEvents {
		if providerEvent.EgressClientId == clientId && providerEvent.State == connect.ProviderStateAdded {
			windowClientIds = append(windowClientIds, windowClientId)
		}
	}
	return windowClientIds
}

// The provider leaves the platform and every window client of the
// connection that reaches it loses its routes, the ones in evaluation too: a
// candidate the window dialed while the provider was still reachable has a
// route to it. The bubble settles first, so every candidate dialed by then
// is in the window's events.
func (self *testingFixedIpDevice) loseProvider(clientId connect.Id) {
	self.network.setOffline(clientId)
	synctest.Wait()
	_, providerEvents := self.device.windowMonitor().Events()
	for windowClientId, providerEvent := range providerEvents {
		if providerEvent.EgressClientId != clientId {
			continue
		}
		switch providerEvent.State {
		case connect.ProviderStateAdded, connect.ProviderStateInEvaluation:
			self.network.cutWindowClient(windowClientId)
		}
	}
}

// The one window client the connection reaches the provider with.
func (self *testingFixedIpDevice) windowClientId(t *testing.T, clientId connect.Id) connect.Id {
	t.Helper()
	windowClientIds := self.windowClientIds(clientId)
	if len(windowClientIds) != 1 {
		t.Fatalf("the provider has %d window clients", len(windowClientIds))
	}
	return windowClientIds[0]
}

// The fixed exit goes offline as the connection's design expects it to: the
// device's own route to it is lost (an outage of ours, held for the whole
// migration grace), and the platform no longer answers it.
func (self *testingFixedIpDevice) loseFixedExit(t *testing.T, clientId connect.Id) {
	t.Helper()
	windowClientId := self.windowClientId(t, clientId)
	self.network.setOffline(clientId)
	self.network.cutWindowClient(windowClientId)
}

// How long a lost fixed exit may take to be replaced by its backup: the
// transport-down hold (MultiClientSettings.StatsWindowKeepUnhealthyDuration),
// then a discovery round and the backup's evaluation, each inside the window
// generator and ping timeouts.
func testingFixedIpFailoverBound() time.Duration {
	settings := connect.DefaultMultiClientSettings()
	return settings.StatsWindowKeepUnhealthyDuration + settings.WindowGeneratorTimeout + settings.PingTimeout
}

// How long the window may take to return to its fixed exit once it is back:
// one recheck (MultiClientSettings.StickyPrimaryRecheckInterval), then the
// re-dial's round and evaluation.
func testingFixedIpReturnBound() time.Duration {
	settings := connect.DefaultMultiClientSettings()
	return settings.StickyPrimaryRecheckInterval + settings.WindowGeneratorTimeout + settings.PingTimeout
}

// Runs a test body in a bubble with the network. The network ends after
// everything the body registered for cleanup, the device among them. The
// shared message pools start their workers outside the bubble.
func testingFixedIpBubble(t *testing.T, body func(t *testing.T, network *testingFixedIpNetwork)) {
	connect.MessagePoolReturn(connect.MessagePoolGet(1))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		network := newTestingFixedIpNetwork(ctx)
		t.Cleanup(func() {
			network.close(t)
			cancel()
		})
		body(t, network)
	})
}

func testingFixedIpExitBackup(clientId connect.Id) *ConnectLocation {
	return &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{ClientId: newId(clientId)},
		Name:              "backup-exit",
	}
}

// How long a dead fixed exit may take to be replaced by its backup: the idle
// cping's rest, then the send-ack lifetime of an app window client, which ends
// the cping the dead exit never acknowledged, then a discovery round and the
// backup's evaluation. The lifetime is the full one: the fixed exit is the
// window's only exit, so when it falls silent nothing else shows the device's
// link delivers, and the short bound does not apply
// (app_window_exit_timers.go).
func testingFixedIpDeadExitBound() time.Duration {
	settings := connect.DefaultMultiClientSettings()
	return settings.CPingRestTimeout + settings.AckTimeout + settings.WindowGeneratorTimeout + settings.PingTimeout
}

// How long a lost exit may take to be replaced in one round: the round and
// the replacement's evaluation.
func testingFixedIpReplaceBound() time.Duration {
	settings := connect.DefaultMultiClientSettings()
	return settings.WindowGeneratorTimeout + settings.PingTimeout
}

// A connected Fixed IP device on Web with an exit as its backup, and
// discovery's other provider listed from the moment it is connected.
type testingFixedIpConnected struct {
	*testingFixedIpDevice
	fixedExit connect.Id
	backup    connect.Id
	other     connect.Id
}

// How long a place backup may take to run out of tries: the failover, then
// for each try its round, its failed evaluation, and the resize pass and error
// backoff ahead of the next round.
func testingFixedIpPlaceTriesBound() time.Duration {
	settings := connect.DefaultMultiClientSettings()
	try := settings.WindowGeneratorTimeout + settings.PingTimeout + settings.WindowResizeTimeout + settings.WindowErrorBackoffMax
	return testingFixedIpFailoverBound() + time.Duration(settings.StickyBackupPlaceTryCount)*try
}

// A Fixed IP device on Web connected to its fixed exit, with a place of the
// given providers as its backup and discovery's other provider.
type testingFixedIpPlaceConnected struct {
	*testingFixedIpDevice
	fixedExit connect.Id
	other     connect.Id
}

// The place providers sorted by id, the order the connection tries them in.
func testingSortedClientIds(clientIds ...connect.Id) []connect.Id {
	sorted := slices.Clone(clientIds)
	slices.SortFunc(sorted, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	return sorted
}
