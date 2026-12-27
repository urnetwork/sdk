// Package hotspot shares a device's URnetwork tunnel with the devices on
// its hotspot or connection sharing, such as a laptop on a phone's wi-fi
// hotspot or usb or bluetooth tethering, or a phone on a computer's mobile
// hotspot or Internet Sharing, through an HTTP and a SOCKS5 proxy on the
// hotspot address. The proxy servers are the proxy repo's
// (github.com/urnetwork/proxy), the same HTTP and SOCKS components the hosted
// proxies run; this package adds where they listen, the credentials and the
// tunnel-only dial. It is a child of the sdk that only the bindings of a
// process that runs a device carry (sdk/build: the android binding and the
// apple packet tunnel extension's; the desktop c abi), so the apps' own
// processes on apple, which reach the device through the device rpc, do not
// link the proxy repo.
//
// The proxy runs in the process that runs the device and attaches itself to
// the device (sdk.DeviceLocal.SetHotspotProxy), so every app reaches it
// through the device api (sdk/hotspot_proxy.go), across the device rpc where
// the app runs in another process.
//
// Where the hotspot is comes from the platform, as facts:
//   - android reports its tethering downstreams itself (SetInterfaces, from
//     TETHER_STATE_CHANGED);
//   - apple, windows and linux start the proxy with StartHotspotProxy, which
//     reads the system's interfaces while the proxy is on and finds the
//     hotspot by each system's rules (interfaces_system.go): Internet Sharing
//     and Personal Hotspot bridges, the windows connection sharing address,
//     NetworkManager's shared connections.
//
// Safety, in the order a request meets it:
//   - Off until the owner turns it on, which is the space's stored choice
//     (sdk.HotspotProxyPreferences). Nothing listens while it is off.
//   - Listens only on the private IPv4 address of an interface the platform
//     reports as a tethering downstream and not as one of the device's own
//     networks: never the wildcard, loopback, or a cellular, wi-fi, ethernet or
//     vpn network's address (hotspotProxyBindAddresses).
//   - Admits a connection only from that address's subnet, and at most
//     maxConnectionCount at once (hotspotProxyScreeningListener).
//   - Requires the generated user name and password on every request. A
//     request without them is refused before anything is dialed.
//   - Dials only through the tunnel (sdk.DeviceLocal.DialTunnelOnlyContext):
//     a device that is not connected refuses the request, and nothing ever
//     falls back to the device's own network.
//
// A stream dial waits for a route first (waitForRoute): while the device's
// window holds no provider, still forming or refilling after it lost every
// provider, the dial waits for the first one within its budget and opens no
// tunnel connection meanwhile, as the hosted proxies' dials do. The empty
// window refuses a dial's first SYN and its DoH lookup and does not offer
// them again when a provider joins, so a dial opened into it waits for the
// stack's SYN retransmits and can miss a provider that joins late in its
// budget.
//
// On ios the proxy runs in the packet tunnel extension, which keeps running
// while the vpn is on, rather than in the app, which ios suspends shortly
// after it leaves the foreground. The extension's memory limit is tight, so
// the proxy serves fewer connections there (applyLowMemoryHotspotProxySettings).
//
// A HotspotProxy is safe for concurrent use. Its status listeners are called
// on the goroutine of the change, outside its locks.
package hotspot

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/proxy/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// Tunables of a HotspotProxy.
type hotspotProxySettings struct {
	// The HTTP proxy's port on each hotspot address: the usual HTTP proxy port,
	// fixed so a shared device's settings stay valid from one session to the
	// next. Zero picks a free port.
	httpPort int
	// The SOCKS5 proxy's port on each hotspot address: the SOCKS port. Zero
	// picks a free port.
	socksPort int
	// The most connections served at once over every listener. Each holds a
	// tunnel connection and relay buffers on the device. A connection over the
	// cap is closed as it is accepted. Non-positive is no cap.
	maxConnectionCount int
	// The random characters of a generated user name, after its prefix.
	usernameLength int
	// The characters of a generated password: 20 of 62 is about 119 bits.
	passwordLength int
	// Binds one listener at exactly the address. Tests bind a loopback
	// listener in its place.
	listen func(ctx context.Context, address netip.AddrPort) (net.Listener, error)
	// How long a relayed connection may sit idle before it is closed, for
	// the http and the socks proxy. Longer than the hosted proxies' 30 s: a
	// shared laptop keeps idle sessions (chat, ssh) whose heartbeats are
	// further apart, and maxConnectionCount bounds what idle ones hold.
	proxyReadTimeout time.Duration
	// Bounds one dial of a CONNECT, a plain http request or a SOCKS CONNECT:
	// its wait for a route and its tunnel dial together. The http proxy's
	// CONNECT budget, so a SOCKS CONNECT waits out a window refill as long as
	// an http one; that budget also bounds a CONNECT's retries. Non-positive
	// leaves the bound to the request's own context.
	connectBudget time.Duration
	// The proxy repo's server settings. proxyReadTimeout replaces their read
	// timeout.
	httpProxySettings  *proxy.HttpProxySettings
	socksProxySettings *proxy.SocksProxySettings
	// Reads this system's interfaces with the hotspot found by its rules
	// (interfaces_system.go), for a platform that does not report them itself.
	// Nil is a platform that reports them (SetInterfaces), as android does.
	systemInterfaces func() []hotspotProxyInterface
	// How often the system's interfaces are read while the proxy is on: a
	// hotspot or connection sharing turned on later is found within this. Off,
	// the proxy reads none. Non-positive reads them only when the proxy is
	// turned on.
	systemInterfacePollInterval time.Duration

	// The devices (devices.go, sdk PROXY-DEVICES.md).

	// The most devices tracked at once. A connection from another address is
	// closed as it is accepted, as one over maxConnectionCount is. A device
	// holds a connection while it is new, so the connection cap bounds the
	// devices with open connections, and this bounds the ones waiting out the
	// idle timeout; a phone's hotspot serves 5 to 10 devices. Non-positive is
	// no limit.
	maxDeviceCount int
	// How long a joined device with no open connection stays before it
	// leaves: the proxy's read timeout, which also closes a connection a
	// device leaves idle, so a device that only paused is not told as leaving
	// and joining again. Non-positive leaves at the next sample.
	deviceIdleTimeout time.Duration
	// How often the devices' counters are read for their rate and activity,
	// and idle devices leave, while there are devices: the rate's window.
	deviceSampleInterval time.Duration
	// The most blocked addresses kept; a block past it drops the oldest.
	// Non-positive is no limit.
	maxBlockedDeviceCount int
	// The most labels kept; a label past it drops the least recently set.
	// Non-positive is no limit.
	maxDeviceLabelCount int
	// The most characters of a label. Non-positive is no limit.
	maxDeviceLabelLength int
	// The most events waiting for the listeners, which must not block; past
	// it the oldest are dropped. Non-positive is no limit.
	maxPendingDeviceEventCount int
	// How long after the proxy starts, or makes new credentials, a device that
	// was joined when it last stopped joins again as a rejoin, which notifies
	// no one: the devices of a hotspot reconnect within seconds of a restart,
	// and a slow one within a few minutes. Non-positive makes every join new.
	rejoinWindow time.Duration
	// The host names the hotspot's dhcp leases give, by address
	// (hostnames.go), read as a device joins. Nil knows none.
	hostNames func() map[netip.Addr]string
	// The devices' clock and their wait for the next sample. Tests drive
	// both.
	now               func() time.Time
	deviceSampleAfter func(delay time.Duration) <-chan time.Time
}

func defaultHotspotProxySettings() *hotspotProxySettings {
	httpProxySettings := proxy.DefaultHttpProxySettings()
	return &hotspotProxySettings{
		httpPort:                    8080,
		socksPort:                   1080,
		maxConnectionCount:          256,
		usernameLength:              8,
		passwordLength:              20,
		listen:                      listenTcp4,
		proxyReadTimeout:            5 * time.Minute,
		connectBudget:               httpProxySettings.ProxyConnectBudget,
		httpProxySettings:           httpProxySettings,
		socksProxySettings:          proxy.DefaultSocksProxySettings(),
		systemInterfaces:            nil,
		systemInterfacePollInterval: 5 * time.Second,
		maxDeviceCount:              64,
		deviceIdleTimeout:           5 * time.Minute,
		deviceSampleInterval:        time.Second,
		maxBlockedDeviceCount:       64,
		maxDeviceLabelCount:         64,
		maxDeviceLabelLength:        64,
		maxPendingDeviceEventCount:  256,
		rejoinWindow:                5 * time.Minute,
		hostNames:                   nil,
		now:                         time.Now,
		deviceSampleAfter:           time.After,
	}
}

// The settings of a device process whose memory limit is tight: an ios
// packet tunnel extension. Each connection holds a tunnel connection whose tcp
// windows grow with its traffic, and the extension shares its limit with the
// whole tunnel, so it serves a laptop's usual concurrent connections and closes
// the rest as they are accepted.
func applyLowMemoryHotspotProxySettings(settings *hotspotProxySettings) {
	settings.maxConnectionCount = 32
}

// The defaults for the system this runs on.
func defaultHotspotProxySettingsForPlatform(goos string) *hotspotProxySettings {
	settings := defaultHotspotProxySettings()
	if goos == "ios" {
		applyLowMemoryHotspotProxySettings(settings)
	}
	return settings
}

// Dials through the tunnel only.
type hotspotProxyDialFunc func(ctx context.Context, network string, address string) (net.Conn, error)

// The device's tunnel as a dial waits on it (sdk.DeviceLocal): whether it has
// a remote route, and its window, which may hold no provider while it forms or
// refills. Safe for concurrent use; a window status listener is called on the
// window's goroutine and must not block.
type hotspotProxyRoute interface {
	GetConnectEnabled() bool
	GetWindowStatus() *sdk.WindowStatus
	AddWindowStatusChangeListener(listener sdk.WindowStatusChangeListener) sdk.Sub
}

// A stream dial that got no provider in the device's window within its budget.
var errHotspotProxyNoRoute = errors.New("no provider in the tunnel's window")

// Whether the window can carry a new flow: it is ready, or holds at least one
// provider below its minimum. The rule of the hosted proxies' route wait.
func hotspotProxyWindowRoutable(windowStatus *sdk.WindowStatus) bool {
	return windowStatus != nil && (windowStatus.MinSatisfied || 0 < windowStatus.ProviderStateAdded)
}

// A window status listener that only signals the change.
type hotspotProxyWindowStatusListener struct {
	changed func()
}

func (self *hotspotProxyWindowStatusListener) WindowStatusChanged(windowStatus *sdk.WindowStatus) {
	self.changed()
}

// Where the proxy keeps the owner's choice and the credentials, and of its
// devices the notify on join setting, the labels and the blocked addresses.
type hotspotProxyStore interface {
	GetHotspotProxyPreferences() *sdk.HotspotProxyPreferences
	SetHotspotProxyPreferences(preferences *sdk.HotspotProxyPreferences) error
	GetHotspotProxyDevicePreferences() *sdk.HotspotProxyDevicePreferences
	SetHotspotProxyDevicePreferences(preferences *sdk.HotspotProxyDevicePreferences) error
}

// The store of a device without local state: the choice lasts for the device.
type memoryHotspotProxyStore struct {
	stateLock   sync.Mutex
	preferences sdk.HotspotProxyPreferences
	// as json, so a read never shares the lists of a write
	devicePreferencesJson []byte
}

func (self *memoryHotspotProxyStore) GetHotspotProxyPreferences() *sdk.HotspotProxyPreferences {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	preferences := self.preferences
	return &preferences
}

func (self *memoryHotspotProxyStore) SetHotspotProxyPreferences(preferences *sdk.HotspotProxyPreferences) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.preferences = *preferences
	return nil
}

func (self *memoryHotspotProxyStore) GetHotspotProxyDevicePreferences() *sdk.HotspotProxyDevicePreferences {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	preferences := sdk.NewHotspotProxyDevicePreferences()
	if self.devicePreferencesJson != nil {
		if err := json.Unmarshal(self.devicePreferencesJson, preferences); err != nil {
			return sdk.NewHotspotProxyDevicePreferences()
		}
	}
	return preferences
}

func (self *memoryHotspotProxyStore) SetHotspotProxyDevicePreferences(preferences *sdk.HotspotProxyDevicePreferences) error {
	preferencesJson, err := json.Marshal(preferences)
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.devicePreferencesJson = preferencesJson
	return nil
}

// The listeners of one hotspot address, served until stop.
type hotspotProxyBinding struct {
	bindAddress   hotspotProxyBindAddress
	cancel        context.CancelFunc
	httpAddrPort  netip.AddrPort
	socksAddrPort netip.AddrPort
	// a serve loop ended while its context was live
	failed  atomic.Bool
	workers sync.WaitGroup
}

// Ends the listeners and every connection they serve, and waits for them.
func (self *hotspotProxyBinding) stop() {
	self.cancel()
	self.workers.Wait()
}

type HotspotProxy struct {
	ctx    context.Context
	cancel context.CancelFunc

	settings *hotspotProxySettings
	log      connect.Logger
	dial     hotspotProxyDialFunc
	// nil dials at once (a proxy with no device)
	route hotspotProxyRoute
	store hotspotProxyStore

	httpProxy   *proxy.HttpProxy
	socksProxy  *proxy.SocksProxy
	connections *hotspotProxyConnectionBudget
	// connections the screen closed
	refusedCount atomic.Int64
	// the devices on the proxy and their usage (devices.go)
	devices *hotspotProxyDevices

	// Serializes every change: the store write, then the listeners. bindings
	// change only under it. A listen and a binding's teardown run under it,
	// never under stateLock.
	operationLock sync.Mutex
	bindings      map[hotspotProxyBindAddress]*hotspotProxyBinding

	stateLock   sync.Mutex
	preferences sdk.HotspotProxyPreferences
	interfaces  []hotspotProxyInterface
	status      *sdk.HotspotProxyStatus
	closed      bool

	statusChangeListeners *connect.CallbackList[sdk.HotspotProxyStatusChangeListener]

	// asks watchSystemInterfaces to read the interfaces now, when the choice
	// changes
	systemInterfacesUpdate chan struct{}

	runDone chan struct{}
	// What runs once run has ended, after runDone closes: a device's proxy
	// detaches itself (armAfterRun). Guarded by afterRunLock.
	afterRunLock sync.Mutex
	afterRun     func()
	runEnded     bool
}

// The hotspot proxy of a device, which lives as long as the device: closing
// the device closes its listeners and connections. Make one for each device;
// it attaches itself to the device, whose api then reaches it. It reads the
// owner's choice from the device's local state and does not listen until it
// is on and the platform reports a hotspot (SetInterfaces).
func NewHotspotProxyWithDefaults(device *sdk.DeviceLocal) *HotspotProxy {
	return newDeviceHotspotProxy(device, defaultHotspotProxySettingsForPlatform(runtime.GOOS))
}

// The hotspot proxy of a device on a platform that does not report its
// interfaces itself: apple, windows and linux. While the proxy is on it reads
// the system's interfaces and finds the hotspot by the system's rules
// (interfaces_system.go). Otherwise as NewHotspotProxyWithDefaults; the
// process that runs the device makes one right after the device.
func StartHotspotProxy(device *sdk.DeviceLocal) *HotspotProxy {
	settings := defaultHotspotProxySettingsForPlatform(runtime.GOOS)
	settings.systemInterfaces = systemHotspotInterfaces
	settings.hostNames = systemHotspotHostNames
	return newDeviceHotspotProxy(device, settings)
}

// A device's proxy, attached to the device until the proxy closes.
func newDeviceHotspotProxy(device *sdk.DeviceLocal, settings *hotspotProxySettings) *HotspotProxy {
	if device == nil {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return newHotspotProxy(ctx, settings, notConnectedDial, nil, &memoryHotspotProxyStore{}, connect.DefaultLogger())
	}
	var store hotspotProxyStore = &memoryHotspotProxyStore{}
	if networkSpace := device.GetNetworkSpace(); networkSpace != nil {
		if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
			if localState := asyncLocalState.GetLocalState(); localState != nil {
				store = localState
			}
		}
	}
	hotspotProxy := newHotspotProxy(device.Ctx(), settings, device.DialTunnelOnlyContext, device, store, connect.DefaultLogger())
	device.SetHotspotProxy(hotspotProxy)
	hotspotProxy.armAfterRun(func() {
		device.RemoveHotspotProxy(hotspotProxy)
	})
	return hotspotProxy
}

// Runs afterRun once run has ended: on run's goroutine, after runDone closes,
// rather than on a goroutine that waits for runDone for the proxy's life. When
// run has already ended, on a goroutine of its own, as the waiting goroutine
// would have run it, so it never runs on the caller's.
func (self *HotspotProxy) armAfterRun(afterRun func()) {
	self.afterRunLock.Lock()
	defer self.afterRunLock.Unlock()
	if self.runEnded {
		go connect.HandleError(afterRun)
		return
	}
	self.afterRun = afterRun
}

func notConnectedDial(ctx context.Context, network string, address string) (net.Conn, error) {
	return nil, sdk.ErrTunnelNotConnected
}

// Starts the proxy, closed with ctx. Nothing listens until the stored choice
// is on and SetInterfaces reports a hotspot. A stream dial waits on route, if
// not nil, before it dials.
func newHotspotProxy(
	ctx context.Context,
	settings *hotspotProxySettings,
	dial hotspotProxyDialFunc,
	route hotspotProxyRoute,
	store hotspotProxyStore,
	log connect.Logger,
) *HotspotProxy {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &HotspotProxy{
		ctx:                    cancelCtx,
		cancel:                 cancel,
		settings:               settings,
		log:                    log,
		dial:                   dial,
		route:                  route,
		store:                  store,
		connections:            newHotspotProxyConnectionBudget(settings.maxConnectionCount),
		bindings:               map[hotspotProxyBindAddress]*hotspotProxyBinding{},
		statusChangeListeners:  connect.NewCallbackList[sdk.HotspotProxyStatusChangeListener](),
		systemInterfacesUpdate: make(chan struct{}, 1),
		runDone:                make(chan struct{}),
	}
	if preferences := store.GetHotspotProxyPreferences(); preferences != nil {
		self.preferences = *preferences
	}
	self.devices = newHotspotProxyDevices(cancelCtx, settings, store, log)
	self.devices.setEnabled(self.preferences.Enabled)

	httpSettings := *settings.httpProxySettings
	httpSettings.Log = log
	httpSettings.ProxyReadTimeout = settings.proxyReadTimeout
	self.httpProxy = proxy.NewHttpProxy(&httpSettings)
	self.httpProxy.ConnectDialContextWithRequest = self.dialHttp

	socksSettings := *settings.socksProxySettings
	socksSettings.Log = log
	socksSettings.ProxyReadTimeout = settings.proxyReadTimeout
	self.socksProxy = proxy.NewSocksProxy(&socksSettings)
	self.socksProxy.ValidUser = self.validSocksUser
	self.socksProxy.ConnectDialWithRequest = self.dialSocks

	self.publishStatus()
	// run starts when the context ends, rather than a goroutine parked on the
	// context for the proxy's life
	context.AfterFunc(cancelCtx, func() {
		connect.HandleError(self.run)
	})
	if settings.systemInterfaces != nil {
		go connect.HandleError(self.watchSystemInterfaces)
	}
	return self
}

// Closes every listener once the device or Close has ended the context, and
// waits for the devices to tell that every device left. Then runDone closes,
// and what was armed to run after it runs (armAfterRun).
func (self *HotspotProxy) run() {
	defer func() {
		close(self.runDone)
		afterRun := func() func() {
			self.afterRunLock.Lock()
			defer self.afterRunLock.Unlock()
			self.runEnded = true
			return self.afterRun
		}()
		if afterRun != nil {
			connect.HandleError(afterRun)
		}
	}()
	func() {
		self.operationLock.Lock()
		defer self.operationLock.Unlock()
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.closed = true
		}()
		self.reconcileBindingsWithLock(nil, false)
		self.publishStatus()
	}()
	self.notifyStatusChanged()
	<-self.devices.runDone
}

// Turns the proxy on or off and stores the choice. The first time it is turned
// on it generates the credentials, which stay for later sessions. Off closes
// every listener and every connection, every device leaves, and the usage is
// cleared.
func (self *HotspotProxy) SetEnabled(enabled bool) {
	changed := func() bool {
		self.operationLock.Lock()
		defer self.operationLock.Unlock()
		preferences, closed := func() (sdk.HotspotProxyPreferences, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			// a context that ended is closing, before run marks it closed
			return self.preferences, self.closed || self.ctx.Err() != nil
		}()
		if closed {
			return false
		}
		next := preferences
		next.Enabled = enabled
		if enabled && (next.Username == "" || next.Password == "") {
			username, password, err := newHotspotProxyCredentials(self.settings)
			if err != nil {
				// never on without credentials
				self.log.Warningf("[hotspot-proxy] credentials could not be generated, staying off: %v", err)
				return false
			}
			next.Username, next.Password = username, password
		}
		if next == preferences {
			return false
		}
		self.storePreferencesWithLock(next)
		if next.Enabled {
			// admitting before the listeners start
			self.devices.setEnabled(true)
		}
		self.reconcileWithLock(false)
		if !next.Enabled {
			// once the listeners and their connections are closed
			self.devices.setEnabled(false)
		}
		return true
	}()
	if changed {
		self.updateSystemInterfaces()
		self.notifyStatusChanged()
	}
}

func (self *HotspotProxy) GetEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.preferences.Enabled
}

// Replaces the credentials with new ones. Every connection signed in with the
// old ones is closed: the listeners restart, and only the new credentials
// sign in. Every device leaves, and joins again at its first request with the
// new ones; the usage since the proxy was turned on stays.
func (self *HotspotProxy) RegenerateCredentials() {
	changed := func() bool {
		self.operationLock.Lock()
		defer self.operationLock.Unlock()
		preferences, closed := func() (sdk.HotspotProxyPreferences, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			// a context that ended is closing, before run marks it closed
			return self.preferences, self.closed || self.ctx.Err() != nil
		}()
		if closed {
			return false
		}
		username, password, err := newHotspotProxyCredentials(self.settings)
		if err != nil {
			self.log.Warningf("[hotspot-proxy] credentials could not be generated: %v", err)
			return false
		}
		next := preferences
		next.Username, next.Password = username, password
		self.storePreferencesWithLock(next)
		self.reconcileWithLock(true)
		self.devices.leaveAll()
		return true
	}()
	if changed {
		self.notifyStatusChanged()
	}
}

// Takes the platform's report of its interfaces, all of them or only the
// tethering downstreams; the proxy chooses its addresses from it. Call on
// every change of the hotspot or tethering state.
func (self *HotspotProxy) SetInterfaces(interfaces *HotspotInterfaceList) {
	self.setInterfaces(copyHotspotInterfaces(interfaces))
}

func (self *HotspotProxy) setInterfaces(interfaceCopies []hotspotProxyInterface) {
	changed := func() bool {
		self.operationLock.Lock()
		defer self.operationLock.Unlock()
		closed := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.interfaces = interfaceCopies
			return self.closed || self.ctx.Err() != nil
		}()
		if closed {
			return false
		}
		return self.reconcileWithLock(false)
	}()
	if changed {
		self.notifyStatusChanged()
	}
}

// A copy of the current status.
func (self *HotspotProxy) GetStatus() *sdk.HotspotProxyStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return copyHotspotProxyStatus(self.status)
}

func (self *HotspotProxy) AddStatusChangeListener(listener sdk.HotspotProxyStatusChangeListener) sdk.Sub {
	callbackId := self.statusChangeListeners.Add(listener)
	return &hotspotProxySub{
		close: func() {
			self.statusChangeListeners.Remove(callbackId)
		},
	}
}

// The devices on the proxy: the connected ones with their usage since they
// joined, the usage since the proxy was turned on, the blocked addresses and
// the notify on join setting. A new copy, read without waiting on the data
// path.
func (self *HotspotProxy) GetDevices() *sdk.HotspotProxyDevices {
	return self.devices.getDevices()
}

// Called on each change of the devices, with the listener's own copy: a
// join, a leave, a block, a label, the setting, and the usage about once a
// second while a device moves data. Called on the devices' goroutine, after
// the events of the same change.
func (self *HotspotProxy) AddDevicesChangeListener(listener sdk.HotspotProxyDevicesChangeListener) sdk.Sub {
	return self.devices.addDevicesChangeListener(listener)
}

// Called for each join and leave, in order, on the devices' goroutine. A join
// carries the notify on join setting as it was then.
func (self *HotspotProxy) AddDeviceEventListener(listener sdk.HotspotProxyDeviceEventListener) sdk.Sub {
	return self.devices.addDeviceEventListener(listener)
}

// Closes every connection of the device at once and blocks its address,
// kept in the store, until AllowDevice: a later connection from the address is
// closed as it is accepted. A device that comes back from another address is
// not blocked.
func (self *HotspotProxy) DisconnectDevice(deviceId string) {
	self.devices.disconnect(deviceId)
}

// Lets a blocked address connect again.
func (self *HotspotProxy) AllowDevice(deviceId string) {
	self.devices.allow(deviceId)
}

// Names the device at the address, kept in the store; an empty label removes
// the name.
func (self *HotspotProxy) SetDeviceLabel(deviceId string, label string) {
	self.devices.setLabel(deviceId, label)
}

// Turns the notify on join setting on or off, kept in the store. Default off.
func (self *HotspotProxy) SetNotifyOnJoin(notifyOnJoin bool) {
	self.devices.setNotifyOnJoin(notifyOnJoin)
}

// Closes every listener and connection and waits for them. The stored choice
// stays for the next device's proxy.
func (self *HotspotProxy) Close() {
	self.cancel()
	<-self.runDone
}

// Asks watchSystemInterfaces to read the interfaces now. Never blocks: a
// read already asked for covers this one.
func (self *HotspotProxy) updateSystemInterfaces() {
	select {
	case self.systemInterfacesUpdate <- struct{}{}:
	default:
	}
}

// Reads the system's interfaces while the proxy is on: at once when it is
// turned on, then every systemInterfacePollInterval, until the proxy closes.
// Off, it waits for the next change of the choice and reads nothing.
func (self *HotspotProxy) watchSystemInterfaces() {
	for {
		enabled := self.GetEnabled()
		if enabled {
			self.setInterfaces(self.settings.systemInterfaces())
		} else {
			// the next turn on binds the interfaces read then, never ones
			// read before the proxy was turned off
			self.setInterfaces(nil)
		}
		var poll <-chan time.Time
		if enabled && 0 < self.settings.systemInterfacePollInterval {
			poll = time.After(self.settings.systemInterfacePollInterval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.systemInterfacesUpdate:
		case <-poll:
		}
	}
}

type hotspotProxySub struct {
	close func()
}

func (self *hotspotProxySub) Close() {
	self.close()
}

// Stores the choice and adopts it. A failed write is logged, and the choice
// still applies to this device. Called with operationLock.
func (self *HotspotProxy) storePreferencesWithLock(preferences sdk.HotspotProxyPreferences) {
	stored := preferences
	if err := self.store.SetHotspotProxyPreferences(&stored); err != nil {
		self.log.Warningf("[hotspot-proxy] the choice could not be stored: %v", err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.preferences = preferences
}

// Moves the listeners to what the choice and the interfaces call for, then
// publishes the status. restart also restarts the listeners that stay, which
// closes their connections. Returns whether the status changed. Called with
// operationLock.
func (self *HotspotProxy) reconcileWithLock(restart bool) bool {
	bindAddresses := func() []hotspotProxyBindAddress {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || !self.preferences.Enabled ||
			self.preferences.Username == "" || self.preferences.Password == "" {
			return nil
		}
		return hotspotProxyBindAddresses(self.interfaces)
	}()
	self.reconcileBindingsWithLock(bindAddresses, restart)
	return self.publishStatus()
}

// Stops the bindings that are not wanted or have failed, and starts the
// wanted ones that are missing. A failed listen is logged and shows in the
// status. Called with operationLock.
func (self *HotspotProxy) reconcileBindingsWithLock(bindAddresses []hotspotProxyBindAddress, restart bool) {
	wanted := map[hotspotProxyBindAddress]bool{}
	for _, bindAddress := range bindAddresses {
		wanted[bindAddress] = true
	}
	for bindAddress, binding := range self.bindings {
		if restart || !wanted[bindAddress] || binding.failed.Load() {
			delete(self.bindings, bindAddress)
			binding.stop()
			if self.log.V(1).Enabled() {
				self.log.Infof("[hotspot-proxy] stopped on %s %s", bindAddress.interfaceName, bindAddress.prefix.Addr())
			}
		}
	}
	for _, bindAddress := range bindAddresses {
		if _, ok := self.bindings[bindAddress]; ok {
			continue
		}
		binding, err := self.startBinding(bindAddress)
		if err != nil {
			self.log.Warningf("[hotspot-proxy] could not listen on %s %s: %v", bindAddress.interfaceName, bindAddress.prefix.Addr(), err)
			self.bindings[bindAddress] = &hotspotProxyBinding{
				bindAddress: bindAddress,
				cancel:      func() {},
			}
			self.bindings[bindAddress].failed.Store(true)
			continue
		}
		self.bindings[bindAddress] = binding
		self.log.Infof("[hotspot-proxy] listening on %s http=%s socks=%s", bindAddress.interfaceName, binding.httpAddrPort, binding.socksAddrPort)
	}
}

// Listens for http and socks on the address and serves both until the
// binding stops or the proxy closes.
func (self *HotspotProxy) startBinding(bindAddress hotspotProxyBindAddress) (*hotspotProxyBinding, error) {
	ctx, cancel := context.WithCancel(self.ctx)
	addr := bindAddress.prefix.Addr()
	httpListener, err := self.settings.listen(ctx, netip.AddrPortFrom(addr, uint16(self.settings.httpPort)))
	if err != nil {
		cancel()
		return nil, err
	}
	socksListener, err := self.settings.listen(ctx, netip.AddrPortFrom(addr, uint16(self.settings.socksPort)))
	if err != nil {
		httpListener.Close()
		cancel()
		return nil, err
	}
	binding := &hotspotProxyBinding{
		bindAddress:   bindAddress,
		cancel:        cancel,
		httpAddrPort:  listenerAddrPort(httpListener),
		socksAddrPort: listenerAddrPort(socksListener),
	}
	sourcePrefix := bindAddress.prefix.Masked()
	serve := func(listener net.Listener, serveListener func(ctx context.Context, l net.Listener) error) {
		screened := &hotspotProxyScreeningListener{
			Listener:     listener,
			sourcePrefix: sourcePrefix,
			budget:       self.connections,
			devices:      self.devices,
			refusedCount: &self.refusedCount,
		}
		binding.workers.Add(1)
		go func() {
			defer binding.workers.Done()
			connect.HandleError(func() {
				err := serveListener(ctx, screened)
				if ctx.Err() == nil {
					// the listener failed under a live binding; the next
					// change replaces it
					binding.failed.Store(true)
					self.log.Warningf("[hotspot-proxy] stopped serving on %s: %v", bindAddress.interfaceName, err)
				}
			})
		}()
	}
	serve(httpListener, self.httpProxy.Serve)
	serve(socksListener, self.socksProxy.Serve)
	return binding, nil
}

func listenerAddrPort(listener net.Listener) netip.AddrPort {
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		return tcpAddr.AddrPort()
	}
	return netip.AddrPort{}
}

// Rebuilds the status from the choice and the bindings. Returns whether it
// changed. Called with operationLock, or from the constructor.
func (self *HotspotProxy) publishStatus() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	status := &sdk.HotspotProxyStatus{
		Available: true,
		Enabled:   self.preferences.Enabled,
		Username:  self.preferences.Username,
		Password:  self.preferences.Password,
		Endpoints: sdk.NewHotspotProxyEndpointList(),
	}
	failed := false
	running := []*hotspotProxyBinding{}
	for _, binding := range self.bindings {
		if binding.failed.Load() {
			failed = true
		} else {
			running = append(running, binding)
		}
	}
	// by interface name, then address, as hotspotProxyBindAddresses orders them
	slices.SortFunc(running, func(a *hotspotProxyBinding, b *hotspotProxyBinding) int {
		if c := cmp.Compare(a.bindAddress.interfaceName, b.bindAddress.interfaceName); c != 0 {
			return c
		}
		return a.bindAddress.prefix.Addr().Compare(b.bindAddress.prefix.Addr())
	})
	for _, binding := range running {
		bindAddress := binding.bindAddress
		host := bindAddress.prefix.Addr().String()
		status.Endpoints.Add(&sdk.HotspotProxyEndpoint{
			InterfaceName: bindAddress.interfaceName,
			Host:          host,
			HttpPort:      int(binding.httpAddrPort.Port()),
			SocksPort:     int(binding.socksAddrPort.Port()),
			HttpProxyUrl:  hotspotProxyUrl("http", self.preferences, host, binding.httpAddrPort.Port()),
			SocksProxyUrl: hotspotProxyUrl("socks5h", self.preferences, host, binding.socksAddrPort.Port()),
		})
	}
	status.Listening = 0 < status.Endpoints.Len()
	switch {
	case !status.Enabled:
	case self.closed:
		status.ErrorId = sdk.HotspotProxyErrorClosed
	case failed:
		status.ErrorId = sdk.HotspotProxyErrorListenFailed
	case !status.Listening:
		status.ErrorId = sdk.HotspotProxyErrorNoHotspot
	}
	changed := !hotspotProxyStatusEqual(self.status, status)
	self.status = status
	return changed
}

func hotspotProxyUrl(scheme string, preferences sdk.HotspotProxyPreferences, host string, port uint16) string {
	proxyUrl := &url.URL{
		Scheme: scheme,
		User:   url.UserPassword(preferences.Username, preferences.Password),
		Host:   net.JoinHostPort(host, strconv.Itoa(int(port))),
	}
	return proxyUrl.String()
}

func copyHotspotProxyStatus(status *sdk.HotspotProxyStatus) *sdk.HotspotProxyStatus {
	if status == nil {
		return &sdk.HotspotProxyStatus{Endpoints: sdk.NewHotspotProxyEndpointList()}
	}
	statusCopy := *status
	statusCopy.Endpoints = sdk.NewHotspotProxyEndpointList()
	if status.Endpoints != nil {
		for i := range status.Endpoints.Len() {
			endpointCopy := *status.Endpoints.Get(i)
			statusCopy.Endpoints.Add(&endpointCopy)
		}
	}
	return &statusCopy
}

func hotspotProxyStatusEqual(a *sdk.HotspotProxyStatus, b *sdk.HotspotProxyStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Available != b.Available || a.Enabled != b.Enabled || a.Listening != b.Listening ||
		a.ErrorId != b.ErrorId || a.Username != b.Username || a.Password != b.Password ||
		a.Endpoints.Len() != b.Endpoints.Len() {
		return false
	}
	for i := range a.Endpoints.Len() {
		if *a.Endpoints.Get(i) != *b.Endpoints.Get(i) {
			return false
		}
	}
	return true
}

func (self *HotspotProxy) notifyStatusChanged() {
	for _, listener := range self.statusChangeListeners.Get() {
		connect.HandleError(listener.HotspotProxyStatusChanged)
	}
}

// Whether the credentials are the proxy's.
func (self *HotspotProxy) credentialsMatch(username string, password string) bool {
	expectedUsername, expectedPassword := func() (string, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.preferences.Username, self.preferences.Password
	}()
	return hotspotProxyCredentialsMatch(username, password, expectedUsername, expectedPassword)
}

// The http proxy's dial: a request without the credentials is refused with
// 407, before anything is dialed, and a device that is not connected refuses
// with 502 rather than retrying. A device whose window holds no provider is
// waited on (dialRouted). A request with the credentials signs its device in,
// which joins it.
func (self *HotspotProxy) dialHttp(ctx context.Context, r *http.Request, network string, address string) (net.Conn, error) {
	username, password, _ := httpProxyRequestCredentials(r)
	if !self.credentialsMatch(username, password) {
		return nil, proxy.NewConnectRefusal(proxy.ConnectRefusalUnauthenticated, errHotspotProxyUnauthenticated)
	}
	if source, ok := parseHotspotProxySourceAddress(r.RemoteAddr); ok {
		self.devices.signedIn(source)
	}
	conn, err := self.dialRouted(ctx, network, address)
	if errors.Is(err, sdk.ErrTunnelNotConnected) {
		return nil, proxy.NewConnectRefusal(proxy.ConnectRefusalReset, err)
	}
	return conn, err
}

// The socks proxy's credential check. The proxy offers only the user/password
// method, so a client without credentials is refused at negotiation. A sign-in
// with the credentials joins the device.
func (self *HotspotProxy) validSocksUser(username string, password string, userAddr string) bool {
	if !self.credentialsMatch(username, password) {
		return false
	}
	if source, ok := parseHotspotProxySourceAddress(userAddr); ok {
		self.devices.signedIn(source)
	}
	return true
}

// The socks proxy's dial, for CONNECT and every UDP ASSOCIATE flow. A device
// that is not connected, or whose window gets no provider within the dial's
// budget, answers network unreachable. A UDP flow counts into its device; a
// CONNECT is counted on the device's connection to the proxy.
func (self *HotspotProxy) dialSocks(ctx context.Context, r proxy.SocksRequest, network string, address string) (net.Conn, error) {
	conn, err := self.dialRouted(ctx, network, address)
	if errors.Is(err, sdk.ErrTunnelNotConnected) || errors.Is(err, errHotspotProxyNoRoute) {
		return nil, fmt.Errorf("%w: %w", err, syscall.ENETUNREACH)
	}
	if err == nil && strings.HasPrefix(network, "udp") && r != nil && r.RemoteAddr != nil {
		if source, ok := parseHotspotProxySourceAddress(r.RemoteAddr.String()); ok {
			conn = self.devices.countFlow(source, conn)
		}
	}
	return conn, err
}

// Dials through the tunnel once it can carry the flow. A stream dial is
// bounded by connectBudget and waits for a route first (waitForRoute): while
// the window holds no provider it opens no tunnel connection, and it dials as
// soon as the first provider joins. A datagram flow dials at once: the socks
// relay opens every flow of an association on one goroutine, which a wait
// would stall, and its protocol retries a datagram the empty window drops.
// The budget bounds the dial only; the connection outlives it, as every
// device dial's does.
func (self *HotspotProxy) dialRouted(ctx context.Context, network string, address string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return self.dial(ctx, network, address)
	}
	if 0 < self.settings.connectBudget {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, self.settings.connectBudget)
		defer cancel()
	}
	if err := self.waitForRoute(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", errHotspotProxyNoRoute, err)
	}
	return self.dial(ctx, network, address)
}

// Waits until the tunnel can carry a new flow: its window holds a provider
// (hotspotProxyWindowRoutable), or the device has no remote route, whose dial
// refuses at once. The listener is added before the reads it wakes, so a
// provider that joins between a read and the wait ends the wait. Returns
// ctx's error when ctx ends first, and net.ErrClosed when the proxy closes.
func (self *HotspotProxy) waitForRoute(ctx context.Context) error {
	if self.route == nil {
		return nil
	}
	routable := func() bool {
		return !self.route.GetConnectEnabled() || hotspotProxyWindowRoutable(self.route.GetWindowStatus())
	}
	// the common case adds no listener
	if routable() {
		return nil
	}
	changed := make(chan struct{}, 1)
	sub := self.route.AddWindowStatusChangeListener(&hotspotProxyWindowStatusListener{
		changed: func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	defer sub.Close()
	for {
		if routable() {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-self.ctx.Done():
			return net.ErrClosed
		}
	}
}
