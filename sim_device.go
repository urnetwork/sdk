//go:build !sdk_mobile_bind && !sidecar_page

package sdk

// simulation surfaces for headless providers and clients.
//
// Keep this Go-embedder API out of gomobile bindings: even without bindable
// constructors, gobind exports its types and roots their methods in the mobile
// binary. The packet tunnel uses DeviceLocal, not these fleet simulators.
//
// These compose the same connect components the full `DeviceLocal` device
// uses — client, platform transport, `LocalUserNat`/`RemoteUserNatProvider`
// on the provider side, `ApiMultiClientGenerator`/`RemoteUserNatMultiClient`
// plus a gvisor `Tun` on the client side — without the mobile device
// scaffolding, so a single process can host large fleets of them. They are
// used by the sim-latency load/latency simulation (server/connect/sim-latency)
// and carry the simulation overrides that tool needs: per-identity extra
// headers (fake forwarded-for addresses), a custom dial context (network
// impairment injection), and disabled egress security rules (the simulated
// origin site is on a private address).
//
// Everything here is safe for concurrent use unless noted.

import (
	"context"
	"net"
	"net/http"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// SimProviderConfig configures a headless egress provider.
//
//gomobile:noexport
type SimProviderConfig struct {
	ApiUrl      string
	PlatformUrl string
	ByJwt       string
	ClientId    connect.Id
	InstanceId  connect.Id
	AppVersion  string
	// applied to every api request and platform ws dial from this provider
	// (e.g. `X-UR-Forwarded-For` to present a per-provider fake address)
	ExtraHeaders http.Header
	// wraps every plain-scheme (http/ws) connection from this provider.
	// nil uses the standard dialer. used to inject simulated network
	// impairment under the platform transport
	DialContext func(ctx context.Context, network string, addr string) (net.Conn, error)
	// allow egress to loopback/private destinations (the simulated origin
	// site is on a local address, which the default policy blocks)
	DisableSecurityPolicy bool
	// caps the egress NAT's concurrent flows (tcp and udp each), modeling a
	// device connection limit (ulimit). Over the cap the NAT admits the new
	// flow and lru-evicts the idle-most established flow (see the
	// `LocalUserNat` flow limits). 0 = unlimited.
	MaxConcurrentFlows int
	// nil uses `connect.DefaultClientSettings()`
	ClientSettings *connect.ClientSettings
	Log            connect.Logger
}

// SimProvider is a headless egress provider: a connect client providing
// public egress through a real `LocalUserNat`, connected to the platform
// over a websocket transport. `SetConnected(false)`/`SetConnected(true)`
// model provider churn: the transport is torn down and later re-established
// (a fresh connection, as a real provider reconnect would be) while the
// client and its provide state persist.
//
//gomobile:noexport
type SimProvider struct {
	ctx    context.Context
	cancel context.CancelFunc

	client         *connect.Client
	clientOob      *connect.ApiOutOfBandControl
	localUserNat   *connect.LocalUserNat
	remoteUserNat  *connect.RemoteUserNatProvider
	clientStrategy *connect.ClientStrategy

	platformUrl               string
	auth                      *connect.ClientAuth
	platformTransportSettings *connect.PlatformTransportSettings

	stateLock              sync.Mutex
	platformTransport      *connect.PlatformTransport
	wantPlatformConnection bool
	closed                 bool
	closeOnce              sync.Once
}

// NewSimProvider builds the provider and connects its transport.
//
//gomobile:noexport
func NewSimProvider(ctx context.Context, config *SimProviderConfig) *SimProvider {
	cancelCtx, cancel := context.WithCancel(ctx)

	log := config.Log
	if log == nil {
		log = connect.NewNoopLogger()
	}

	clientStrategySettings := connect.DefaultClientStrategySettings()
	clientStrategySettings.Log = log
	// only the direct dialer; the resilient dialers are unnecessary (and an
	// extra failure mode) against a local server
	clientStrategySettings.EnableNormal = true
	clientStrategySettings.EnableResilient = false
	clientStrategySettings.ExtraHeaders = config.ExtraHeaders
	if config.DialContext != nil {
		clientStrategySettings.ConnectSettings.DialContextSettings = &connect.DialContextSettings{
			DialContext: config.DialContext,
		}
	}
	clientStrategy := connect.NewClientStrategy(cancelCtx, clientStrategySettings)

	clientSettings := config.ClientSettings
	if clientSettings == nil {
		clientSettings = connect.DefaultClientSettings()
	}
	clientSettings.Log = log

	clientOob := connect.NewApiOutOfBandControl(cancelCtx, clientStrategy, config.ByJwt, config.ApiUrl)
	client := connect.NewClient(cancelCtx, config.ClientId, clientOob, clientSettings)

	// This NAT egresses untrusted remote traffic, so use the explicit
	// provider profile even though simulations normally have no device memory
	// budget installed.
	localUserNatSettings := connect.DefaultProviderLocalUserNatSettings()
	localUserNatSettings.Log = log
	if 0 < config.MaxConcurrentFlows {
		// the provider profile leaves flow counts unlimited when no device
		// memory budget is installed (the sim case); an explicit cap applies
		// regardless
		localUserNatSettings.TcpBufferSettings.GlobalLimit = config.MaxConcurrentFlows
		localUserNatSettings.UdpBufferSettings.GlobalLimit = config.MaxConcurrentFlows
	}
	localUserNat := connect.NewLocalUserNat(client.Ctx(), config.ClientId.String(), localUserNatSettings)

	remoteUserNatProviderSettings := connect.DefaultRemoteUserNatProviderSettings()
	if config.DisableSecurityPolicy {
		remoteUserNatProviderSettings.SecurityPolicyGenerator = connect.DisableSecurityPolicyWithStats
	}
	remoteUserNat := connect.NewRemoteUserNatProvider(client, localUserNat, remoteUserNatProviderSettings)

	client.ContractManager().SetProvideModesWithReturnTraffic(map[protocol.ProvideMode]bool{
		protocol.ProvideMode_Network: true,
		protocol.ProvideMode_Public:  true,
	})

	platformTransportSettings := newSimProviderPlatformTransportSettings(log)

	provider := &SimProvider{
		ctx:            cancelCtx,
		cancel:         cancel,
		client:         client,
		clientOob:      clientOob,
		localUserNat:   localUserNat,
		remoteUserNat:  remoteUserNat,
		clientStrategy: clientStrategy,
		platformUrl:    config.PlatformUrl,
		auth: &connect.ClientAuth{
			ByJwt:      config.ByJwt,
			InstanceId: config.InstanceId,
			AppVersion: config.AppVersion,
		},
		platformTransportSettings: platformTransportSettings,
	}
	provider.SetConnected(true)
	return provider
}

func (self *SimProvider) Client() *connect.Client {
	return self.client
}

func (self *SimProvider) LocalUserNat() *connect.LocalUserNat {
	return self.localUserNat
}

// Returns a concurrent snapshot of packets relayed for remote clients. The
// simulator uses the provider's remote-egress byte counter as an independent
// return-path accounting source; callers cannot mutate the provider counters
// through the returned value.
func (self *SimProvider) PacketStats() *connect.PacketStats {
	return self.remoteUserNat.PacketStats()
}

// IsConnected reports whether the platform transport exists and has routes
// registered (i.e. the provider is live on the platform)
func (self *SimProvider) IsConnected() bool {
	platformTransport := func() *connect.PlatformTransport {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.platformTransport
	}()
	return platformTransport != nil && platformTransport.IsConnected()
}

// SetConnected connects or disconnects the platform transport. Disconnect
// closes the transport entirely (no auto-reconnect), so the provider is
// offline until the next `SetConnected(true)`, which dials a fresh
// connection.
func (self *SimProvider) SetConnected(connected bool) {
	if connected {
		create := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return false
			}
			self.wantPlatformConnection = true
			return self.platformTransport == nil
		}()
		if !create {
			return
		}

		// The simulator platform is a local websocket, so only H1 is needed.
		platformTransport := connect.NewPlatformTransportWithTargetMode(
			self.client.Ctx(),
			self.clientStrategy,
			self.client.RouteManager(),
			self.platformUrl,
			self.auth,
			connect.TransportModeH1,
			self.platformTransportSettings,
		)
		installed := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed || !self.wantPlatformConnection || self.platformTransport != nil {
				return false
			}
			self.platformTransport = platformTransport
			return true
		}()
		if !installed {
			_ = platformTransport.CloseAndWait(context.Background())
		}
		return
	}

	platformTransport := func() *connect.PlatformTransport {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.wantPlatformConnection = false
		platformTransport := self.platformTransport
		self.platformTransport = nil
		return platformTransport
	}()
	if platformTransport != nil {
		_ = platformTransport.CloseAndWait(context.Background())
	}
}

// Releases every transport, packet worker, client worker, and OOB request
// owned by the headless provider before returning.
func (self *SimProvider) Close() {
	self.closeOnce.Do(func() {
		platformTransport := func() *connect.PlatformTransport {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.closed = true
			self.wantPlatformConnection = false
			platformTransport := self.platformTransport
			self.platformTransport = nil
			return platformTransport
		}()
		if platformTransport != nil {
			_ = platformTransport.CloseAndWait(context.Background())
		}
		self.cancel()
		self.remoteUserNat.Close()
		_ = self.localUserNat.CloseAndWait(context.Background())
		_ = self.client.CloseAndWait(context.Background())
		_ = self.clientOob.CloseAndWait(context.Background())
		self.clientStrategy.Close()
	})
}

// SimClientConfig configures a headless client.
//
//gomobile:noexport
type SimClientConfig struct {
	ApiUrl      string
	PlatformUrl string
	// a network-level client jwt. the multi client derives per-window
	// clients from it via the api (`AuthNetworkClient`)
	ByJwt             string
	ClientId          connect.Id
	AppVersion        string
	DeviceDescription string
	DeviceSpec        string
	// the provider specs to egress through (e.g. the sim country location)
	Specs []*connect.ProviderSpec
	// applied to every api request and platform ws dial from this client
	ExtraHeaders http.Header
	// wraps every plain-scheme (http/ws) connection from this client
	DialContext func(ctx context.Context, network string, addr string) (net.Conn, error)
	// disable local egress inspection (the simulated origin site is on a
	// private address)
	DisableSecurityPolicy bool
	// nil uses `connect.DefaultTunSettings()`
	TunSettings *connect.TunSettings
	// nil uses `connect.DefaultMultiClientSettings()`. A non-nil value is
	// cloned before use so a simulator can give every warm client the same
	// frozen window policy without introducing shared mutable state.
	MultiClientSettings *connect.MultiClientSettings
	Log                 connect.Logger
}

// SimClient is a headless client: a `RemoteUserNatMultiClient` over
// api-discovered providers (the same generator the device uses), bridged to
// a gvisor `Tun` so tcp/udp flows can be driven at the socket level with
// `DialContext`.
//
//gomobile:noexport
type SimClient struct {
	ctx    context.Context
	cancel context.CancelFunc

	clientStrategy *connect.ClientStrategy
	generator      *connect.ApiMultiClientGenerator
	multiClient    *connect.RemoteUserNatMultiClient
	tun            *connect.Tun

	bridgeWg  sync.WaitGroup
	closeOnce sync.Once
}

// NewSimClient builds the client. The multi client begins discovering
// providers (via find-providers2) immediately.
//
//gomobile:noexport
func NewSimClient(ctx context.Context, config *SimClientConfig) (*SimClient, error) {
	cancelCtx, cancel := context.WithCancel(ctx)

	log := config.Log
	if log == nil {
		log = connect.NewNoopLogger()
	}

	clientStrategySettings := connect.DefaultClientStrategySettings()
	clientStrategySettings.Log = log
	clientStrategySettings.EnableNormal = true
	clientStrategySettings.EnableResilient = false
	clientStrategySettings.ExtraHeaders = config.ExtraHeaders
	if config.DialContext != nil {
		clientStrategySettings.ConnectSettings.DialContextSettings = &connect.DialContextSettings{
			DialContext: config.DialContext,
		}
	}
	clientStrategy := connect.NewClientStrategy(cancelCtx, clientStrategySettings)

	// the simulated device's own carrier budget, which its windows share
	platformBudget := newSimPlatformTransportBudget()

	generator := connect.NewApiMultiClientGenerator(
		cancelCtx,
		config.Specs,
		clientStrategy,
		// exclude self
		[]connect.Id{config.ClientId},
		config.ApiUrl,
		config.ByJwt,
		config.PlatformUrl,
		config.DeviceDescription,
		config.DeviceSpec,
		config.AppVersion,
		&config.ClientId,
		connect.DefaultClientSettings,
		newSimClientGeneratorSettingsWithBudget(platformBudget),
	)

	tunSettings := config.TunSettings
	if tunSettings == nil {
		tunSettings = connect.DefaultTunSettings()
	}
	tunSettings.Log = log
	tun, err := connect.CreateTun(cancelCtx, tunSettings)
	if err != nil {
		cancel()
		_ = generator.CloseAndWait(context.Background())
		clientStrategy.Close()
		return nil, err
	}

	multiClientSettings := cloneSimMultiClientSettings(config.MultiClientSettings)
	multiClientSettings.Log = log
	// the carriers the windows share, counted from the simulated device's
	// budget as a device counts its own (device_local_window_carriers.go),
	// unless the simulation sets its own
	if multiClientSettings.WindowCarrierCapacity <= 0 {
		multiClientSettings.WindowCarrierCapacity = simWindowCarrierCapacity(platformBudget)
	}
	if config.DisableSecurityPolicy {
		multiClientSettings.SecurityPolicyGenerator = connect.DisableSecurityPolicyWithStats
	}

	// multi client -> tun. Tun.Write copies into the gvisor stack, so the
	// packet is not retained past the callback
	receivePacket := func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		tun.Write(packet)
	}

	multiClient := connect.NewRemoteUserNatMultiClient(
		cancelCtx,
		generator,
		receivePacket,
		protocol.ProvideMode_Public,
		multiClientSettings,
	)

	simClient := &SimClient{
		ctx:            cancelCtx,
		cancel:         cancel,
		clientStrategy: clientStrategy,
		generator:      generator,
		multiClient:    multiClient,
		tun:            tun,
	}

	// tun -> multi client. SendPacket consumes the buffer on success (the send
	// path returns it once the frame is handed off) and leaves it to the caller
	// only on failure, so the bridge returns it exactly when the send fails —
	// mirroring DeviceLocal.SendPacket. Returning unconditionally double-frees
	// the pooled buffer on every successful send, corrupting the stream. A
	// blocking send (-1) keeps the source lossless, and unblocks when the
	// simulation context is canceled.
	source := connect.SourceId(config.ClientId)
	simClient.bridgeWg.Add(1)
	go connect.HandleError(func() {
		defer simClient.bridgeWg.Done()
		packets := make([][]byte, 64)
		for {
			n, err := tun.ReadBatch(packets)
			if err != nil {
				return
			}
			for _, packet := range packets[:n] {
				if !multiClient.SendPacket(source, protocol.ProvideMode_Network, packet, -1) {
					connect.MessagePoolReturn(packet)
				}
			}
		}
	})

	return simClient, nil
}

// Builds the window-client policy for the synthetic exchange. Its advertised
// endpoints are local WebSockets, so production Auto probes to UDP ports 443
// and 53 are outside both the exchange shards and the simulated impairment.
func newSimClientGeneratorSettings() *connect.ApiMultiClientGeneratorSettings {
	return newSimClientGeneratorSettingsWithBudget(newSimPlatformTransportBudget())
}

// newSimClientGeneratorSettings over the simulated device's own budget.
func newSimClientGeneratorSettingsWithBudget(platformBudget *connect.PlatformTransportBudget) *connect.ApiMultiClientGeneratorSettings {
	settings := connect.DefaultApiMultiClientGeneratorSettings()
	settings.PlatformTransportMode = connect.TransportModeH1
	// One headless client represents one independent device. Preserve the
	// production budget within its window set without making every simulated
	// device in this process compete for the same global transport slots.
	if platformBudget != nil {
		settings.PlatformTransportSettingsGenerator = func() *connect.PlatformTransportSettings {
			platformSettings := connect.DefaultPlatformTransportSettings()
			platformSettings.PlatformTransportBudget = platformBudget
			return platformSettings
		}
	}
	return settings
}

// The carriers the simulated device's windows may hold: the h1 claims of its
// window transports (newSimClientGeneratorSettingsWithBudget) that its budget
// holds. Its provider has a budget of its own
// (newSimProviderPlatformTransportSettings), so no control carrier is beside
// them. 0 without a budget, which leaves the windows unbounded.
func simWindowCarrierCapacity(platformBudget *connect.PlatformTransportBudget) int {
	if platformBudget == nil {
		return 0
	}
	claim := connect.DefaultPlatformTransportSettings().H1MemoryReservationByteCount()
	return windowCarrierCapacityForBudget(platformBudget.Stats(), claim, 0, 0)
}

func newSimProviderPlatformTransportSettings(log connect.Logger) *connect.PlatformTransportSettings {
	settings := connect.DefaultPlatformTransportSettings()
	settings.Log = log
	settings.PlatformTransportBudget = newSimPlatformTransportBudget()
	return settings
}

func newSimPlatformTransportBudget() *connect.PlatformTransportBudget {
	defaultBudget := connect.DefaultPlatformTransportBudget()
	if defaultBudget == nil {
		return nil
	}
	budgetStats := defaultBudget.Stats()
	return connect.NewPlatformTransportBudget(
		budgetStats.TotalByteCount,
		budgetStats.MaxTransportCount,
	)
}

func cloneSimMultiClientSettings(settings *connect.MultiClientSettings) *connect.MultiClientSettings {
	if settings == nil {
		return connect.DefaultMultiClientSettings()
	}
	cloned := *settings
	cloned.WindowSizes = make(map[connect.WindowType]connect.WindowSizeSettings, len(settings.WindowSizes))
	for windowType, windowSize := range settings.WindowSizes {
		cloned.WindowSizes[windowType] = windowSize
	}
	return &cloned
}

// DialContext dials through the tunnel: the connection's bytes traverse
// client -> platform -> provider egress to the destination
func (self *SimClient) DialContext(ctx context.Context, network string, address string) (net.Conn, error) {
	return self.tun.DialContext(ctx, network, address)
}

func (self *SimClient) MultiClient() *connect.RemoteUserNatMultiClient {
	return self.multiClient
}

func (self *SimClient) Close() {
	self.closeOnce.Do(func() {
		closeSimClientBridge(
			func() {
				self.tun.Close()
			},
			self.cancel,
			self.bridgeWg.Wait,
		)
		_ = self.multiClient.CloseAndWait(context.Background())
		_ = self.generator.CloseAndWait(context.Background())
		self.clientStrategy.Close()
	})
}

// closeSimClientBridge stops both places where the tunnel bridge can block
// before joining it. Closing the tun releases ReadBatch, while canceling the
// shared context releases an in-flight blocking multi-client SendPacket.
func closeSimClientBridge(closeTun func(), cancel context.CancelFunc, waitBridge func()) {
	closeTun()
	cancel()
	waitBridge()
}
