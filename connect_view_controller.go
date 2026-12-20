//go:build !ios_extension

package sdk

import (
	"context"
	"errors"
	"maps"

	// "fmt"
	"math"
	mathrand "math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

type ConnectionStatus = string

const (
	Disconnected   string = "DISCONNECTED"
	Connecting     string = "CONNECTING"
	DestinationSet string = "DESTINATION_SET"
	Connected      string = "CONNECTED"
	// ConnectFailed is the window honesty layer's terminal outcome: the
	// connect window hit its outcome deadline twice with zero providers Added
	// (WindowExpandEvent.Failed / WindowStatus.Failed). The app renders a
	// failure state with a Retry; the session itself is still standing, so a
	// provider that lands later flips this back to Connecting/Connected.
	ConnectFailed string = "CONNECT_FAILED"
)

// The values of LocationMatch.Match: whether the providers in use are in the
// selected location, or in its region or country because it has none. A
// fallback value is the LocationType of the location shown instead.
const (
	// The providers in use are in the selected location. Also every
	// connection while no provider is in use, every connection without a
	// location target (best available, a group, a peer), every connection to
	// a device process or server that predates the marker, and providers at a
	// level this build does not know.
	LocationMatchExact string = ""
	// The selected city has no provider: the providers in use are in its
	// region.
	LocationMatchRegion string = "region"
	// The selected city or region has no provider, nor does its region: the
	// providers in use are in its country. The platform never answers from
	// another country.
	LocationMatchCountry string = "country"
)

// Whether the connection shows the location the user selected, for the
// connect screen's notice: while Match is not exact, the apps say "No
// providers in <selected location>; showing <Name>". The platform answers a
// city or region with no provider from its region, then its country, and
// marks each provider found there; this is the window-level summary of the
// providers in use (connect location_match.go), so an app needs no
// per-provider logic. A provider is in use from the moment it is Added, which
// can be while the connection status is still CONNECTING: the notice shows as
// soon as a fallback provider is Added, because that is where the traffic
// exits. Immutable.
type LocationMatch struct {
	// LocationMatchExact, LocationMatchRegion or LocationMatchCountry: the
	// broadest level among the providers in use. A connection sends new flows
	// to any of them, so one provider outside the selected location is enough.
	Match string
	// True while some providers in use are in the selected location itself
	// and others are not, so "No providers in <city>" would be untrue; say
	// "Also showing <Name>" instead. It is a transition: the location's own
	// providers came back and the fallback ones have not rotated out yet.
	// False when Match is exact.
	Mixed bool
	// The name of the region or country shown instead, from the providers'
	// location. Empty when Match is exact, and when the server sent no
	// location; then name the selected location's own Region or Country.
	Name string
	// The id of that region or country location. nil when Match is exact or
	// the server did not send it.
	LocationId *Id
}

// Maps the window-level match to the exported form. A level this build does
// not know reads as exact, all of it.
func newLocationMatch(windowLocationMatch connect.WindowLocationMatch) *LocationMatch {
	windowLocationMatch = exactUnlessKnownLocationMatch(windowLocationMatch)
	locationMatch := &LocationMatch{
		Match: string(windowLocationMatch.Match),
		Mixed: windowLocationMatch.Mixed,
		Name:  windowLocationMatch.Name,
	}
	if windowLocationMatch.LocationId != (connect.Id{}) {
		locationMatch.LocationId = newId(windowLocationMatch.LocationId)
	}
	return locationMatch
}

// The zero (exact) match unless the level is a fallback this build can name,
// so a level a newer device process could send reports neither a change nor a
// name.
func exactUnlessKnownLocationMatch(windowLocationMatch connect.WindowLocationMatch) connect.WindowLocationMatch {
	if !windowLocationMatch.Match.IsFallback() {
		return connect.WindowLocationMatch{}
	}
	return windowLocationMatch
}

type SelectedLocationListener interface {
	SelectedLocationChanged(location *ConnectLocation)
}

type ConnectionStatusListener interface {
	ConnectionStatusChanged()
}

// fires on every change of `ConnectViewController.GetLocationMatch`. Signal
// only: re-read GetLocationMatch, which is always the latest value. Two writes
// that race can notify in either order, so a value carried by the call could
// arrive stale.
type LocationMatchListener interface {
	LocationMatchChanged()
}

// type ConnectGridListener interface {
// 	ConnectGridPointChanged(index int32)
// }

type GridListener interface {
	GridChanged()
}

type ConnectViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	stateLock sync.Mutex
	closeOnce sync.Once
	closed    bool

	connectLocationChangedSub Sub

	// this is set when the client is connected
	connected        bool
	connectionStatus ConnectionStatus
	// The connected grid's window-level location match, written with
	// connectionStatus under the same generation gate and reset to exact by
	// every gesture and grid change. Never a level this build does not know.
	locationMatch    connect.WindowLocationMatch
	selectedLocation *ConnectLocation
	grid             *ConnectGrid
	// Immutable test producer installed before any connected grid exists.
	// Production always observes the actual device window monitor.
	testingWindowMonitor windowMonitor
	// generation is the D2 gesture-generation gate. Bumped on every explicit
	// Connect and Disconnect BEFORE the device call, and stamped onto each
	// grid at creation: window-monitor events reaching a grid whose generation
	// is no longer current are dropped whole, so an outgoing session's late
	// events (the owner's grid flashed CONNECTED +424ms and +1.37s AFTER his
	// disconnect click — monitor events ride an async rpc worker and outlive
	// the gesture) can never recompute the rendered status. Guarded by
	// stateLock.
	generation uint64
	// providerGridPointList *ProviderGridPointList

	selectedLocationListeners *connect.CallbackList[SelectedLocationListener]
	connectionStatusListeners *connect.CallbackList[ConnectionStatusListener]
	locationMatchListeners    *connect.CallbackList[LocationMatchListener]
	// connectGridListeners       *connect.CallbackList[ConnectGridListener]
	gridListeners *connect.CallbackList[GridListener]

	// The device's notice that the selected location has no post-quantum
	// exits, mirrored (connect_view_controller_post_quantum.go): the last value
	// the device gave, whether a listener call has given one yet, the device's
	// post-quantum setting as known off, and the notice the listeners last
	// heard.
	devicePostQuantumUnavailable      *PostQuantumUnavailable
	devicePostQuantumUnavailableHeard bool
	postQuantumEncryptionOff          bool
	notifiedPostQuantumUnavailable    *PostQuantumUnavailable
	performanceProfileChangedSub      Sub
	postQuantumUnavailableChangedSub  Sub
	postQuantumUnavailableListeners   *connect.CallbackList[PostQuantumUnavailableListener]

	// The device's kill switch (route local off), mirrored for the kill
	// switch notice (connect_view_controller_kill_switch.go): the last value
	// the device gave, off until it gives one, so the zero value is the
	// default; whether a listener call has given one yet; and the notice the
	// listeners last heard.
	killSwitch                      bool
	routeLocalHeard                 bool
	notifiedKillSwitchNoticeVisible bool
	routeLocalChangedSub            Sub
	killSwitchNoticeListeners       *connect.CallbackList[KillSwitchNoticeListener]

	// The app's system stop (vpn_system_stop.go), for the system stop notice
	// (connect_view_controller_system_stop.go), which also hides the kill
	// switch notice: the value the app last set, and the notice the listeners
	// last heard.
	systemStopped                   bool
	notifiedSystemStopNoticeVisible bool
	systemStopNoticeListeners       *connect.CallbackList[SystemStopNoticeListener]

	// The connect screen's snapshot (connect_view_controller_snapshot.go):
	// the tunables, the degrade hold's clock (time.Now, a manual clock in
	// tests), the active providers of the last status write, the degrade
	// hold of the current connection and the end of its running hold (zero
	// with none), and the snapshot as last computed with the count of its
	// changes, which the goroutine delivers once each.
	settings            *connectViewControllerSettings
	nowFunc             func() time.Time
	activeProviderCount int
	degradeHold         connectDegradeHold
	holdEndTime         time.Time
	snapshotState       connectSnapshotState
	snapshotVersion     uint64
	snapshotMonitor     *connect.Monitor
	snapshotListeners   *connect.CallbackList[ConnectSnapshotListener]

	// The network space's start gate (connect_start_gate.go), shared by every
	// controller of the space, nil for a device with no space; its state as it
	// last told this controller, with that state's count; the count of this
	// controller's reports of providers attached; and, once closed, that its
	// reports are no longer taken (the gate reads it with no lock of this
	// controller's).
	startGate              *ConnectStartGate
	startGateSub           Sub
	startGateState         connectStartGateState
	startGateStateVersion  uint64
	startGateReportVersion uint64
	startGateDetached      atomic.Bool
}

func newConnectViewController(ctx context.Context, device Device) *ConnectViewController {
	return newConnectViewControllerWithSettings(ctx, device, defaultConnectViewControllerSettings(), time.Now)
}

func newConnectViewControllerWithSettings(
	ctx context.Context,
	device Device,
	settings *connectViewControllerSettings,
	nowFunc func() time.Time,
) *ConnectViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &ConnectViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		connected:        false,
		connectionStatus: Disconnected,
		selectedLocation: nil,
		grid:             nil,

		selectedLocationListeners: connect.NewCallbackList[SelectedLocationListener](),
		connectionStatusListeners: connect.NewCallbackList[ConnectionStatusListener](),
		locationMatchListeners:    connect.NewCallbackList[LocationMatchListener](),
		// connectGridListeners:       connect.NewCallbackList[ConnectGridListener](),
		// windowSizeListeners:   connect.NewCallbackList[WindowSizeListener](),
		gridListeners: connect.NewCallbackList[GridListener](),

		postQuantumUnavailableListeners: connect.NewCallbackList[PostQuantumUnavailableListener](),
		killSwitchNoticeListeners:       connect.NewCallbackList[KillSwitchNoticeListener](),
		systemStopNoticeListeners:       connect.NewCallbackList[SystemStopNoticeListener](),

		settings:          settings,
		nowFunc:           nowFunc,
		snapshotMonitor:   connect.NewMonitor(),
		snapshotListeners: connect.NewCallbackList[ConnectSnapshotListener](),
	}
	// if location := device.GetConnectLocation(); location != nil {
	// 	vc.setConnected(true)
	// 	vc.setSelectedLocation(location)
	// 	vc.setConnectionStatus(DestinationSet)
	// 	vc.setGrid()
	// }
	// the space's start gate, before the connection below reports to it
	vc.listenToStartGate()
	vc.connectLocationChangedSub = device.AddConnectLocationChangeListener(vc)
	// the device's notice that the selection has no post-quantum exits
	vc.listenToPostQuantumUnavailable()

	connectedLocation := device.GetConnectLocation()
	vc.ConnectLocationChanged(connectedLocation)

	if connectedLocation == nil {
		vc.setSelectedLocation(device.GetDefaultLocation())
	}
	// the kill switch notice, once the status above describes the device
	vc.listenToKillSwitch()

	// the snapshot's listeners, and the degrade hold's clock
	go connect.HandleError(vc.run, cancel)

	return vc
}

// ConnectLocationChangeListener
func (self *ConnectViewController) ConnectLocationChanged(location *ConnectLocation) {
	retainRemoteGrid := false
	selectedLocationChanged := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if location == nil {
			self.connected = false
			self.updateSnapshotWithLock()
			// keep the previous selected location
			return
		}

		// DeviceRemote keeps each registered logical window id across a local
		// destination-generation replacement; DeviceLocalRpc rebinds it and sends
		// a reset snapshot. Retain that grid when a sync merely replays the same
		// transport location. Recreating it changes the browser-state listener set,
		// which requests another sync and otherwise forms an endless resync loop.
		// A direct DeviceLocal has no rebind layer, so it must still replace its
		// grid on an explicit same-location reconnect. The generation match makes
		// the same distinction for an explicit reconnect through DeviceRemote.
		remote, isRemote := self.device.(*DeviceRemote)
		browserRemote := isRemote && remote != nil &&
			remote.settings != nil && remote.settings.BrowserStateOnly
		if browserRemote && self.connected && self.grid != nil && self.grid.generation == self.generation {
			retainRemoteGrid = connectLocationTransportEqual(self.selectedLocation, location)
		}
		// A connection to another destination is a new one, from whichever
		// surface it came: its window building up is no loss of the last
		// one's, so the degrade hold starts over. The same destination again
		// (a remote device's sync, or the echo of this controller's own
		// Connect, which reset it already) keeps it.
		if !self.connected || !connectLocationTransportEqual(self.selectedLocation, location) {
			self.degradeHold.reset()
		}
		self.connected = true
		self.selectedLocation = location
		selectedLocationChanged = true
		self.updateSnapshotWithLock()
	}()
	// before the device's contract status for the new destination reaches
	// the gate
	self.reportStartGate()

	if selectedLocationChanged {
		self.selectedLocationChanged(location)
	}
	if !retainRemoteGrid {
		self.setGrid()
	}
	self.postQuantumUnavailableUpdated()
}

func (self *ConnectViewController) Start() {}

func (self *ConnectViewController) Stop() {}

func (self *ConnectViewController) Close() {
	self.closeOnce.Do(func() {
		deviceLog(self.device).Info("[cvc]close")
		self.cancel()

		var grid *ConnectGrid
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()

			self.closed = true
			grid = self.grid
			self.grid = nil
		}()
		self.connectLocationChangedSub.Close()
		self.performanceProfileChangedSub.Close()
		self.postQuantumUnavailableChangedSub.Close()
		self.routeLocalChangedSub.Close()
		self.stopListeningToStartGate()
		if grid != nil {
			grid.close()
		}
	})
}

func (self *ConnectViewController) GetConnected() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connected
}

func (self *ConnectViewController) GetConnectionStatus() ConnectionStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connectionStatus
}

func (self *ConnectViewController) setConnectionStatus(status ConnectionStatus) {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.connectionStatus != status {
			self.connectionStatus = status
			changed = true
		}
		self.degradeHold.report(status, self.nowFunc())
		self.updateSnapshotWithLock()
	}()
	self.reportStartGate()
	if changed {
		self.connectionStatusChanged()
		self.postQuantumUnavailableUpdated()
	}
}

// Every change of connectionStatus calls this once the change is made, so the
// kill switch and system stop notices follow each one.
func (self *ConnectViewController) connectionStatusChanged() {
	for _, listener := range self.connectionStatusListeners.Get() {
		connect.HandleError(func() {
			listener.ConnectionStatusChanged()
		})
	}
	self.killSwitchNoticeUpdated()
	self.systemStopNoticeUpdated()
}

func (self *ConnectViewController) AddConnectionStatusListener(listener ConnectionStatusListener) Sub {
	callbackId := self.connectionStatusListeners.Add(listener)
	return newSub(func() {
		self.connectionStatusListeners.Remove(callbackId)
	})
}

// Whether the connection shows the selected location (see LocationMatch).
// Never nil. Exact while disconnected, from each gesture until a provider of
// the new connection is Added, and with a device process or server that
// predates the marker. It can be a fallback while GetConnectionStatus is still
// CONNECTING: it follows the Added providers, which carry traffic before the
// connection reaches its minimum. It changes with them, on the same window
// events and generation gate as GetConnectionStatus.
func (self *ConnectViewController) GetLocationMatch() *LocationMatch {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return newLocationMatch(self.locationMatch)
}

func (self *ConnectViewController) AddLocationMatchListener(listener LocationMatchListener) Sub {
	callbackId := self.locationMatchListeners.Add(listener)
	return newSub(func() {
		self.locationMatchListeners.Remove(callbackId)
	})
}

func (self *ConnectViewController) locationMatchChanged() {
	for _, listener := range self.locationMatchListeners.Get() {
		connect.HandleError(func() {
			listener.LocationMatchChanged()
		})
	}
}

func (self *ConnectViewController) AddSelectedLocationListener(listener SelectedLocationListener) Sub {
	callbackId := self.selectedLocationListeners.Add(listener)
	return newSub(func() {
		self.selectedLocationListeners.Remove(callbackId)
	})
}

func (self *ConnectViewController) setSelectedLocation(location *ConnectLocation) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.selectedLocation = location
	}()
	self.selectedLocationChanged(location)
	self.postQuantumUnavailableUpdated()
}

func (self *ConnectViewController) GetSelectedLocation() *ConnectLocation {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.selectedLocation
}

func (self *ConnectViewController) selectedLocationChanged(location *ConnectLocation) {
	for _, listener := range self.selectedLocationListeners.Get() {
		connect.HandleError(func() {
			listener.SelectedLocationChanged(location)
		})
	}
}

func (self *ConnectViewController) AddGridListener(listener GridListener) Sub {
	callbackId := self.gridListeners.Add(listener)
	return newSub(func() {
		self.gridListeners.Remove(callbackId)
	})
}

func (self *ConnectViewController) gridChanged() {
	for _, listener := range self.gridListeners.Get() {
		connect.HandleError(func() {
			listener.GridChanged()
		})
	}
}

// func (self *ConnectViewController) AddConnectGridListener(listener ConnectGridListener) Sub {
// 	callbackId := self.connectGridListeners.Add(listener)
// 	return newSub(func() {
// 		self.connectGridListeners.Remove(callbackId)
// 	})
// }

// func (self *ConnectViewController) connectGridPointChanged(index int32) {
// 	for _, listener := range self.connectGridListeners.Get() {
// 		connect.HandleError(func() {
// 			listener.ConnectGridPointChanged(index)
// 		})
// 	}
// }

// func (self *ConnectViewController) AddWindowSizeListener(listener WindowSizeListener) Sub {
// 	callbackId := self.windowSizeListeners.Add(listener)
// 	return newSub(func() {
// 		self.windowSizeListeners.Remove(callbackId)
// 	})
// }

// func (self *ConnectViewController) windowSizeChanged() {
// 	for _, listener := range self.windowSizeListeners.Get() {
// 		connect.HandleError(func() {
// 			listener.WindowSizeChanged()
// 		})
// 	}
// }

func (self *ConnectViewController) setConnected(connected bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.connected = connected
}

// beginGeneration marks a new user gesture and publishes its non-terminal
// status in the same critical section. Leaving Connected behind until the
// asynchronous device callback arrives lets observers combine the outgoing
// status with the newly selected destination and mistake a switch for a live
// connection. The location match returns to exact for the same reason: the
// outgoing connection's fallback must not read as the new selection's, and so
// does the degrade hold: the gesture's connection is a new one, whose window
// building up is no loss.
func (self *ConnectViewController) beginGeneration(status ConnectionStatus) {
	changed := false
	locationMatchChanged := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.generation += 1
		if self.connectionStatus != status {
			self.connectionStatus = status
			changed = true
		}
		if self.locationMatch != (connect.WindowLocationMatch{}) {
			self.locationMatch = connect.WindowLocationMatch{}
			locationMatchChanged = true
		}
		self.degradeHold.reset()
		self.activeProviderCount = 0
		self.updateSnapshotWithLock()
	}()
	// before the gesture's device call clears the contract status
	self.reportStartGate()
	if changed {
		self.connectionStatusChanged()
		self.postQuantumUnavailableUpdated()
	}
	if locationMatchChanged {
		self.locationMatchChanged()
	}
}

// generationCurrent reports whether a grid stamped with `generation` may still
// drive the rendered status.
func (self *ConnectViewController) generationCurrent(generation uint64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.generation == generation
}

// setConnectionStatusForGeneration is setConnectionStatus with the D2 gate
// closed all the way: the generation check and the status write happen under
// the SAME stateLock that beginGeneration takes, so a Disconnect that lands
// after a monitor event passed the entry gate — but before the event finished
// computing the grid and reached its status write — can never be overwritten
// by that event's stale status. The entry gate alone leaves exactly that seam
// open, and the seam is the original defect in miniature. A status written
// without a window (a grid set or cleared, a disconnect) carries an exact
// location match and no active provider.
func (self *ConnectViewController) setConnectionStatusForGeneration(status ConnectionStatus, generation uint64) {
	self.setConnectionForGeneration(status, 0, connect.WindowLocationMatch{}, generation)
}

// Writes the status, the active providers and the location match of one
// window snapshot together, under the gate of
// setConnectionStatusForGeneration: a stale event changes none of them, and a
// listener of one never sees it from a newer snapshot than the others. The
// snapshot follows in the same critical section.
func (self *ConnectViewController) setConnectionForGeneration(
	status ConnectionStatus,
	activeProviderCount int,
	windowLocationMatch connect.WindowLocationMatch,
	generation uint64,
) {
	windowLocationMatch = exactUnlessKnownLocationMatch(windowLocationMatch)
	changed := false
	locationMatchChanged := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.generation != generation {
			return
		}
		if self.connectionStatus != status {
			self.connectionStatus = status
			changed = true
		}
		if self.locationMatch != windowLocationMatch {
			self.locationMatch = windowLocationMatch
			locationMatchChanged = true
		}
		self.activeProviderCount = activeProviderCount
		self.degradeHold.report(status, self.nowFunc())
		self.updateSnapshotWithLock()
	}()
	self.reportStartGate()
	if changed {
		self.connectionStatusChanged()
	}
	if locationMatchChanged {
		self.locationMatchChanged()
	}
	// a connected connection shows no post-quantum notice
	if changed {
		self.postQuantumUnavailableUpdated()
	}
}

func (self *ConnectViewController) Connect(location *ConnectLocation) {
	// the user's excluded exit locations as they stand now ride with the
	// connection (exit_location_exclusion.go), and are saved with it
	location = self.withExcludedExitLocations(location)

	if local, ok := self.device.(*DeviceLocal); ok && local.GetAutoSave() {
		generation, accepted := self.beginLocalPreferenceGesture()
		if !accepted {
			return
		}
		// The local owner commits current before a consumer is changed. Its
		// existing destination path derives Auto providing without persisting
		// a transient derived provide mode as an explicit user preference.
		if err := local.ReconnectChecked(location); err != nil {
			self.setGridForGeneration(&generation)
			return
		}
		if self.generationCurrent(generation) {
			// Default failure is explicit partial success: current is already
			// durably selected. Never roll it back or retry destructively.
			_ = local.SetDefaultLocationChecked(location)
		}
		return
	}
	// self.setConnected(true)

	// The sign-in this gesture belongs to, taken before any device call. Each
	// call below can hold in a device rpc for its full timeout; a sign-out
	// meanwhile drops this gesture's local-state writes instead of saving them
	// for the next sign-in (local_state_sign_in.go). The device calls still run.
	signIn := self.localStateSignIn()

	// D2: a new gesture starts a new generation, so any event still in flight
	// from the previous session's monitor is dropped by the grid gate
	self.beginGeneration(DestinationSet)

	if self.device.GetProvideControlMode() == ProvideControlModeAuto {
		// enable provider
		provideMode := ProvideModePublic
		signIn.setProvideMode(provideMode)
		self.device.SetProvideMode(provideMode)
	}

	// persist the connection location for automatic reconnect
	signIn.setConnectLocation(location)
	// Reconnect, not SetConnectLocation: this is the explicit "connect to
	// this" action, so choosing the location already connected rebuilds it —
	// a new multi client and a new set of peers — instead of doing nothing.
	self.device.Reconnect(location)

	// set location as default location
	// if user disconnects, we still want that location populated when they reload the app
	signIn.setDefaultLocation(location)

	// todo - is this needed?
	self.device.SetDefaultLocation(location)
}

func (self *ConnectViewController) ConnectBestAvailable() {
	self.Connect(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{
			BestAvailable: true,
		},
	})
}

func (self *ConnectViewController) Disconnect() {
	if local, ok := self.device.(*DeviceLocal); ok && local.GetAutoSave() {
		generation, accepted := self.beginLocalPreferenceGesture()
		if !accepted {
			return
		}
		if err := local.SetConnectLocationChecked(nil); err != nil {
			self.setGridForGeneration(&generation)
		} else {
			self.setConnectionStatusForGeneration(Disconnected, generation)
		}
		return
	}

	// As in Connect: a disconnect that lands after the next sign-in must not
	// clear that sign-in's location or provide mode.
	signIn := self.localStateSignIn()

	// D2: the disconnect gesture ends the current generation FIRST, before
	// any device call. From this instant the outgoing session's window-monitor
	// events must not recompute the grid status — the field capture shows them
	// arriving (and flipping the grid CONNECTED) hundreds of milliseconds
	// after the click, because teardown is exactly when the stalled control
	// plane suddenly completes.
	self.beginGeneration(Disconnected)

	if self.device.GetProvideControlMode() == ProvideControlModeAuto {
		// Auto stops providing publicly on disconnect but keeps Network
		// provide, the same mapping the device enforces for Auto without a
		// connect location. Setting None here briefly tore down the provider
		// and persisted a mode the device immediately overrode.
		provideMode := ProvideModeNetwork
		signIn.setProvideMode(provideMode)
		self.device.SetProvideMode(provideMode)
	}

	signIn.setConnectLocation(nil)
	self.device.SetConnectLocation(nil)
}

// ExcludedExitLocationsChanged applies a change of the user's excluded exit
// locations (LocalState.AddExcludedExitLocation, RemoveExcludedExitLocation)
// to the connection in place: a connection whose picks the change affects
// connects to its location again, now with the new list. Nothing while
// disconnected, or for a connection the change does not affect (a pinned
// exit, a pick inside the changed place): the next connect carries the list.
func (self *ConnectViewController) ExcludedExitLocationsChanged() {
	location := self.device.GetConnectLocation()
	if location == nil {
		return
	}
	updated := self.withExcludedExitLocations(location)
	if maps.Equal(destinationExcludedLocationIds(location), destinationExcludedLocationIds(updated)) {
		return
	}
	self.Connect(updated)
}

// The location with the user's excluded exit locations as they stand now; a
// device without a local state keeps the location as it is.
func (self *ConnectViewController) withExcludedExitLocations(location *ConnectLocation) *ConnectLocation {
	if location == nil {
		return nil
	}
	localState := self.localState()
	if localState == nil {
		return location
	}
	stamped := cloneConnectLocation(location)
	stamped.ExcludeLocationIds = localState.excludedExitLocationIds()
	return stamped
}

// The local state of the device's network space, nil when it has none.
func (self *ConnectViewController) localState() *LocalState {
	networkSpace := self.device.GetNetworkSpace()
	if networkSpace == nil {
		return nil
	}
	asyncLocalState := networkSpace.GetAsyncLocalState()
	if asyncLocalState == nil {
		return nil
	}
	return asyncLocalState.GetLocalState()
}

// The current sign-in of the device's network space, for this controller's own
// local-state writes. A device without a local state has nothing to write.
func (self *ConnectViewController) localStateSignIn() localStateSignIn {
	networkSpace := self.device.GetNetworkSpace()
	if networkSpace == nil {
		return localStateSignIn{}
	}
	asyncLocalState := networkSpace.GetAsyncLocalState()
	if asyncLocalState == nil {
		return localStateSignIn{}
	}
	return asyncLocalState.GetLocalState().currentSignIn()
}

// Retire outgoing gesture events without claiming a successful write. A failed
// mutation rebinds the retained live consumer to a new grid for this generation;
// it never changes an exposed grid's immutable generation or freezes its truth.
// The gesture's connection is a new one, so the degrade hold starts over; the
// status stays until the device answers, and the snapshot follows it then.
func (self *ConnectViewController) beginLocalPreferenceGesture() (uint64, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return 0, false
	}
	self.generation += 1
	self.degradeHold.reset()
	return self.generation, true
}

func (self *ConnectViewController) setGrid() {
	self.setGridForGeneration(nil)
}

// An expected generation keeps an old failed command from rebinding a newer
// gesture. All external notifications and monitor calls remain outside locks.
func (self *ConnectViewController) setGridForGeneration(expected *uint64) {
	var grid *ConnectGrid
	var previousGrid *ConnectGrid
	var generation uint64
	changed := false
	closed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed || (expected != nil && self.generation != *expected) {
			closed = true
			return
		}
		generation = self.generation

		if self.connected {
			previousGrid = self.grid
			grid = newConnectGridWithDefaults(self.ctx, self)
			// D2: stamp the grid with the generation it belongs to (under the
			// same lock that guards the counter). Events reaching a grid from
			// an older generation are dropped by windowMonitorEventCallback.
			grid.generation = self.generation
			self.grid = grid
			changed = true
		} else if self.grid != nil {
			previousGrid = self.grid
			self.grid = nil
			changed = true
		}
	}()

	if closed {
		return
	}

	if previousGrid != nil {
		previousGrid.close()
	}

	if grid != nil {
		self.setConnectionStatusForGeneration(DestinationSet, generation)
	} else {
		self.setConnectionStatusForGeneration(Disconnected, generation)
	}

	if changed {
		if grid != nil {
			windowMonitor := self.testingWindowMonitor
			if windowMonitor == nil {
				windowMonitor = self.device.(device).windowMonitor()
			}
			if windowMonitor != nil {
				grid.listenToWindow(windowMonitor)
			}
		}

		self.gridChanged()
	}
}

func (self *ConnectViewController) GetGrid() *ConnectGrid {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.grid
}

type ProviderState = string

const (
	ProviderStateInEvaluation     string = "InEvaluation"
	ProviderStateEvaluationFailed string = "EvaluationFailed"
	ProviderStateNotAdded         string = "NotAdded"
	ProviderStateAdded            string = "Added"
	ProviderStateRemoved          string = "Removed"
)

func parseProviderState(state connect.ProviderState) (ProviderState, error) {
	switch state {
	case connect.ProviderStateInEvaluation:
		return ProviderStateInEvaluation, nil
	case connect.ProviderStateEvaluationFailed:
		return ProviderStateEvaluationFailed, nil
	case connect.ProviderStateNotAdded:
		return ProviderStateNotAdded, nil
	case connect.ProviderStateAdded:
		return ProviderStateAdded, nil
	case connect.ProviderStateRemoved:
		return ProviderStateRemoved, nil
	default:
		return "", errors.New("invalid ProviderState")
	}
}

func providerStateIsTerminal(state ProviderState) bool {
	switch state {
	case ProviderStateEvaluationFailed, ProviderStateNotAdded, ProviderStateRemoved:
		return true
	default:
		return false
	}
}

func providerStateIsActive(state ProviderState) bool {
	switch state {
	case ProviderStateAdded:
		return true
	default:
		return false
	}
}

type ProviderGridPoint struct {
	// note gomobile does not support struct composition
	X        int32
	Y        int32
	ClientId *Id
	// EventTime *Time
	State ProviderState
	// the time when this point will be removed
	// the ui can transition out based on this value
	EndTime *Time
	// wether the point is active for routing
	Active bool
	// IpFamily is the provider's address-family category: IpFamilyDualstack,
	// IpFamilyV4Only or IpFamilyV6Only. A legacy provider reads as v4-only.
	IpFamily string
	// IpFamilyLabel is the short display form of IpFamily: IpFamilyLabelBoth,
	// IpFamilyLabelV4 or IpFamilyLabelV6. The drawer histogram stacks the dots
	// under these.
	IpFamilyLabel string
	// ExtenderIps are the extender addresses carrying this client's live
	// platform transports to the exit right now (EXTENDER.md K1), comma
	// separated in canonical form, because gomobile binds no string slice.
	// Empty over a direct or p2p route, which is the common case; one address
	// through an extender, and briefly two across a transport migration. They
	// are this client's extenders and never the provider's own.
	ExtenderIps string
	// ExtenderColorHexes are the colors of those addresses (K3), comma
	// separated in the SAME order, so an app pairs the two lists by index and
	// never recomputes a color itself. Six hex digits each, no leading `#`.
	ExtenderColorHexes string
}

type gridPointCoord struct {
	X int
	Y int
}
type gridPoint struct {
	gridPointCoord
	Plottable bool
	Occupied  bool
}

func defaultConnectGridSettings() *connectGridSettings {
	return &connectGridSettings{
		MinSideLength:    16,
		ExpandFraction:   1.5,
		RemoveTimeout:    8 * time.Second,
		ReconcileTimeout: 30 * time.Second,
	}
}

type connectGridSettings struct {
	MinSideLength  int
	ExpandFraction float32
	RemoveTimeout  time.Duration
	// ReconcileTimeout is the cadence for re-syncing the grid against the window
	// monitor's retained events (see ConnectGrid.reconcile). The monitor retains
	// exactly the live (non-terminal) providers, so the reconcile heals the grid
	// from any lost event — a missed add appears, and a missed terminal event is
	// reclaimed — bounding how long the grid can diverge from the window.
	ReconcileTimeout time.Duration
}

type ConnectGrid struct {
	ctx    context.Context
	cancel context.CancelFunc

	connectViewController *ConnectViewController
	settings              *connectGridSettings

	providerGridPointsMonitor *connect.Monitor

	stateLock sync.Mutex

	windowTargetSize  int
	windowCurrentSize int
	// the status the last window event computed, for the log
	loggedConnectionStatus ConnectionStatus

	windowSub func()
	// the monitor this grid listens to; the run loop periodically reconciles
	// the grid against its retained events (see reconcile)
	windowMonitor windowMonitor

	// generation is the view controller generation this grid was created
	// under (see ConnectViewController.generation). Written once, before the
	// grid is exposed; read by windowMonitorEventCallback's gate.
	generation uint64

	sideLength         int
	gridPoints         map[gridPointCoord]*gridPoint
	providerGridPoints map[connect.Id]*ProviderGridPoint
}

func newConnectGridWithDefaults(ctx context.Context, connectViewController *ConnectViewController) *ConnectGrid {
	return newConnectGrid(ctx, connectViewController, defaultConnectGridSettings())
}

func newConnectGrid(ctx context.Context, connectViewController *ConnectViewController, settings *connectGridSettings) *ConnectGrid {
	cancelCtx, cancel := context.WithCancel(ctx)
	providerGrid := &ConnectGrid{
		ctx:                       cancelCtx,
		cancel:                    cancel,
		connectViewController:     connectViewController,
		settings:                  settings,
		providerGridPointsMonitor: connect.NewMonitor(),
		windowTargetSize:          0,
		windowCurrentSize:         0,
		windowSub:                 nil,
		sideLength:                0,
		gridPoints:                map[gridPointCoord]*gridPoint{},
		providerGridPoints:        map[connect.Id]*ProviderGridPoint{},
	}
	go connect.HandleError(providerGrid.run, cancel)
	return providerGrid
}

func (self *ConnectGrid) GetWidth() int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return int32(self.sideLength)
}

func (self *ConnectGrid) GetHeight() int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return int32(self.sideLength)
}

func (self *ConnectGrid) GetWindowTargetSize() int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return int32(self.windowTargetSize)
}

func (self *ConnectGrid) GetWindowCurrentSize() int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return int32(self.windowCurrentSize)
}

func (self *ConnectGrid) GetProviderGridPointByClientId(clientId *Id) *ProviderGridPoint {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// return a copy so the caller doesn't race the run loop's in-place field updates
	point := self.providerGridPoints[clientId.toConnectId()]
	if point == nil {
		return nil
	}
	copyPoint := *point
	return &copyPoint
}

// The points are a set, listed in client id order, so the same points always
// list the same: an app that compares two readings, or draws the points in the
// order listed, sees only what changed.
func (self *ConnectGrid) GetProviderGridPointList() *ProviderGridPointList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	providerGridPointList := NewProviderGridPointList()
	for _, providerGridPoint := range self.providerGridPoints {
		// make a copy
		copyProviderGridPoint := *providerGridPoint
		providerGridPointList.Add(&copyProviderGridPoint)
	}
	// in client id order, sorted in the list itself: the order allocates
	// nothing beside the list (a sorted copy of the map's keys made a keys
	// slice and its iterator on every call)
	slices.SortFunc(providerGridPointList.values, func(a *ProviderGridPoint, b *ProviderGridPoint) int {
		return a.ClientId.Cmp(b.ClientId)
	})
	return providerGridPointList
}

// *important* do not call this while holding the view controller state lock
// because this intialized with the current state, it will call back into the view controller
func (self *ConnectGrid) listenToWindow(windowMonitor windowMonitor) {
	done := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		select {
		case <-self.ctx.Done():
			done = true
			return
		default:
		}

		if self.windowSub != nil {
			self.windowSub()
		}
		self.windowMonitor = windowMonitor
		self.windowSub = windowMonitor.AddMonitorEventCallback(self.windowMonitorEventCallback)
	}()

	if done {
		return
	}

	// initialize with the current values
	windowExpandEvent, providerEvents := windowMonitor.Events()
	self.windowMonitorEventCallback(windowExpandEvent, providerEvents, true)
}

func (self *ConnectGrid) close() {
	self.cancel()

	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.windowSub != nil {
			self.windowSub()
			self.windowSub = nil
		}
		self.windowMonitor = nil
	}()
}

func (self *ConnectGrid) run() {
	defer self.cancel()

	lastReconcileTime := time.Now()
	for {
		providerGridPointChanged := false
		var notify chan struct{}
		var minEndPoint *ProviderGridPoint
		var reapTimeout time.Duration
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			notify = self.providerGridPointsMonitor.NotifyChannel()
			now := time.Now()
			removedCount := 0
			for clientId, point := range self.providerGridPoints {
				if point.EndTime != nil {
					if !now.Before(point.EndTime.toTime()) {
						// remove
						delete(self.providerGridPoints, clientId)
						gridPointCoord := gridPointCoord{X: int(point.X), Y: int(point.Y)}
						self.gridPoints[gridPointCoord].Occupied = false
						providerGridPointChanged = true
						removedCount += 1
					} else if minEndPoint == nil || point.EndTime.toTime().Before(minEndPoint.EndTime.toTime()) {
						minEndPoint = point
					}
				}
			}
			if minEndPoint != nil {
				reapTimeout = minEndPoint.EndTime.toTime().Sub(now)
			}

			if 0 < removedCount {
				deviceLog(self.connectViewController.device).Infof(
					"[grid]%d->%d points=%d(-%d)\n",
					self.windowCurrentSize,
					self.windowTargetSize,
					len(self.providerGridPoints),
					removedCount,
				)
			}
		}()

		if providerGridPointChanged {
			self.connectViewController.gridChanged()
		}

		// periodically re-sync against the monitor's retained events, healing the
		// grid from any lost event (see reconcile)
		if self.settings.ReconcileTimeout <= time.Now().Sub(lastReconcileTime) {
			lastReconcileTime = time.Now()
			self.reconcile()
			// recompute the reap deadlines with the reconciled points
			continue
		}

		// wake at the next reap deadline, the next reconcile, or an event
		timeout := lastReconcileTime.Add(self.settings.ReconcileTimeout).Sub(time.Now())
		if minEndPoint != nil && reapTimeout < timeout {
			timeout = reapTimeout
		}
		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		case <-time.After(timeout):
		}
	}
}

// reconcile re-syncs the grid against the window monitor's retained events, so
// the grid self-heals from lost events. The monitor retains exactly the live
// (non-terminal) providers, so
//  1. retained entries the grid is missing or has stale (a lost add or state
//     update) are replayed through the normal event path, and
//  2. non-terminal grid points absent from the retained events must have missed
//     their terminal event; they are moved to Removed and scheduled to be
//     reclaimed after RemoveTimeout.
//
// Without this, a single lost event (an rpc gap to a remote device, a dropped
// callback) would leave a dot on the grid forever, and dots would accumulate
// without bound over a long session.
func (self *ConnectGrid) reconcile() {
	// snapshot the current non-terminal points, then pull the monitor's retained
	// events. the pull must happen outside the state lock: for a remote device it
	// is an rpc round trip, and the event dispatch that takes this lock must
	// never be blocked behind it
	var windowMonitor windowMonitor
	candidateClientIds := []connect.Id{}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		windowMonitor = self.windowMonitor
		for clientId, point := range self.providerGridPoints {
			if point.EndTime == nil {
				candidateClientIds = append(candidateClientIds, clientId)
			}
		}
	}()
	if windowMonitor == nil {
		return
	}
	select {
	case <-self.ctx.Done():
		return
	default:
	}

	var windowExpandEvent *connect.WindowExpandEvent
	var providerEvents map[connect.Id]*connect.ProviderEvent
	if m, ok := windowMonitor.(windowMonitorWithAvailability); ok {
		var available bool
		windowExpandEvent, providerEvents, available = m.EventsWithAvailability()
		if !available {
			// the monitor state is unreadable (e.g. the rpc to the remote device
			// is down). freeze rather than drain: keep the current dots and skip
			// this reconcile; the next readable reconcile (or the reset that
			// follows a reconnect sync) re-syncs them.
			return
		}
	} else {
		windowExpandEvent, providerEvents = windowMonitor.Events()
	}

	// 1. replay the retained events through the normal event path. this inserts
	// points the grid missed and corrects stale states. points that arrived after
	// the candidate snapshot are not candidates, so the replay cannot race them
	// into removal below.
	self.windowMonitorEventCallback(windowExpandEvent, providerEvents, false)

	// 2. candidates absent from the retained events missed their terminal event:
	// move them to Removed and schedule the removal
	reclaimedCount := 0
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for _, clientId := range candidateClientIds {
			if _, ok := providerEvents[clientId]; ok {
				continue
			}
			if point, ok := self.providerGridPoints[clientId]; ok && point.EndTime == nil {
				point.State = ProviderStateRemoved
				point.EndTime = newTime(time.Now().Add(self.settings.RemoveTimeout))
				point.Active = false
				reclaimedCount += 1
			}
		}
	}()
	if 0 < reclaimedCount {
		deviceLog(self.connectViewController.device).Infof(
			"[grid]reconcile reclaimed %d points missing terminal events\n",
			reclaimedCount,
		)
		self.providerGridPointsMonitor.NotifyAll()
		self.connectViewController.gridChanged()
	}
}

// must be called with the state lock
// create a new grid based on targetClientSize sets specific points as plottable or unplottable
func (self *ConnectGrid) resize() {
	targetClientSize := math.Ceil(math.Pow(float64(len(self.providerGridPoints)), float64(self.settings.ExpandFraction)))

	sideLength := max(
		self.settings.MinSideLength,
		// currently the size never contracts
		self.sideLength,
		int(math.Ceil(math.Sqrt(targetClientSize))),
	)

	if self.sideLength == sideLength {
		return
	}

	gridPoints := map[gridPointCoord]*gridPoint{}
	// merge the existing state
	for x := range sideLength {
		for y := range sideLength {
			c := gridPointCoord{X: x, Y: y}
			// shiftC := gridPointCoord{
			// 	X: x - (sideLength - self.sideLength) / 2,
			// 	Y: y - (sideLength - self.sideLength) / 2,
			// }
			point, ok := self.gridPoints[c]
			if ok {
				// reset the plottable state, which will be set below to the new shape
				point.Plottable = true
				// point = &gridPoint{
				// 	gridPointCoord: c,
				// 	Plottable:      true,
				// 	Occupied:       point.Occupied,
				// }
				gridPoints[c] = point
			} else {
				point = &gridPoint{
					gridPointCoord: c,
					Plottable:      true,
					Occupied:       false,
				}
				gridPoints[c] = point
			}
		}
	}

	// in a equal corner triangle, x+y<s
	// cut out 1/3 corner triangles
	for x := range sideLength / 3 {
		for y := range sideLength / 3 {
			// triangle is w*y+h*x<=w*h
			if x+y < sideLength/3 {
				gridPoints[gridPointCoord{X: x, Y: y}].Plottable = false

				// flip x
				gridPoints[gridPointCoord{X: sideLength - 1 - x, Y: y}].Plottable = false

				// flip y
				gridPoints[gridPointCoord{X: x, Y: sideLength - 1 - y}].Plottable = false

				// flip x and y
				gridPoints[gridPointCoord{X: sideLength - 1 - x, Y: sideLength - 1 - y}].Plottable = false
			}
		}
	}

	self.sideLength = sideLength
	self.gridPoints = gridPoints
}

// gridConnectionStatus is the status shown for a connected grid.
//
// A window is Connected when it reaches its minimum size. The minimum (4 for
// the mobile quality window, 2 for a quality or speed profile) is not capped by
// the number of providers the selected location has, so in a location with
// fewer providers than the minimum the window can never be satisfied, and the
// status stayed Connecting with every provider of the location already active.
// When the active providers cover the location's provider count, there is no
// provider left to connect to, and the status is Connected.
// A location without a provider count (best available, a group, a client id)
// relies on the window minimum alone.
func gridConnectionStatus(
	minSatisfied bool,
	failed bool,
	activeProviderCount int,
	locationProviderCount int32,
) ConnectionStatus {
	// the satisfied cases, the rule the device's post-quantum notice also
	// reads (connectionSatisfied)
	if connectionSatisfied(minSatisfied, activeProviderCount, locationProviderCount) {
		return Connected
	}
	if failed {
		// the window honesty layer's terminal outcome: zero Added past
		// both deadlines. Checked after the satisfied cases so a recovered
		// window's satisfied state always wins.
		return ConnectFailed
	}
	return Connecting
}

// connect.MonitorEventFunction
func (self *ConnectGrid) windowMonitorEventCallback(windowExpandEvent *connect.WindowExpandEvent, providerEvents map[connect.Id]*connect.ProviderEvent, reset bool) {
	// D2 generation gate: once the user has issued a disconnect (or a new
	// connect), this grid's generation is stale and the outgoing session's
	// monitor events must not recompute the grid or the rendered status. The
	// events are dropped WHOLE — the grid itself is about to be closed by the
	// location change that follows the gesture, so there is nothing worth
	// updating, and a partial update that skipped only the status write would
	// still flash dots. Checked before any lock: the gate takes the view
	// controller's stateLock, and the grid's own stateLock is taken below.
	if !self.connectViewController.generationCurrent(self.generation) {
		return
	}
	// read before the grid lock, like the generation gate above: the view
	// controller's stateLock is never taken under the grid's
	locationProviderCount := int32(0)
	if location := self.connectViewController.GetSelectedLocation(); location != nil {
		locationProviderCount = location.ProviderCount
	}
	done := false
	windowSizeChanged := false
	providerGridPointChanged := false
	var connectionStatus ConnectionStatus
	activeProviderCount := 0
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		select {
		case <-self.ctx.Done():
			done = true
			return
		default:
		}

		// eventTime := time.Now()

		if reset {
			for _, point := range self.providerGridPoints {
				c := gridPointCoord{
					X: int(point.X),
					Y: int(point.Y),
				}
				if gridPoint, ok := self.gridPoints[c]; ok {
					gridPoint.Occupied = false
				}
			}
			clear(self.providerGridPoints)
			providerGridPointChanged = true
		}

		for clientId, providerEvent := range providerEvents {
			providerState, err := parseProviderState(providerEvent.State)
			if err != nil {
				deviceLog(self.connectViewController.device).Errorf("[grid]could not parse provider event state: %s", string(providerEvent.State))
				continue
			}

			point, ok := self.providerGridPoints[clientId]

			if ok {
				if point.State != providerState {
					point.State = providerState
					var endTime *Time
					if providerEvent.State.IsTerminal() {
						// schedule the point to be removed
						// note this resets the end time if already set
						endTime = newTime(time.Now().Add(self.settings.RemoveTimeout))
					}
					point.EndTime = endTime
					point.Active = providerEvent.State.IsActive()
					providerGridPointChanged = true
				}
				// the category of a live point follows its event. Connect no
				// longer downgrades an exit's v6 locally (IPV6.md B5 retired by
				// server FP2-PROTOCOL.md D11.8), but an event may still re-label it
				if ipFamily := ipFamilyValue(providerEvent.IpFamily); point.IpFamily != ipFamily {
					point.IpFamily = ipFamily
					point.IpFamilyLabel = ipFamilyLabel(providerEvent.IpFamily)
					providerGridPointChanged = true
				}
				// the extenders of a live point change whenever a transport
				// migrates, connects or drops, which is the whole point of the
				// in-place update (K1)
				if extenderIps, extenderColorHexes := extenderIpsAndColorHexes(
					providerEvent.ExtenderIps,
				); point.ExtenderIps != extenderIps {
					point.ExtenderIps = extenderIps
					point.ExtenderColorHexes = extenderColorHexes
					providerGridPointChanged = true
				}
				// point.EventTime = newTime(eventTime)
			} else {
				// insert a new provider point

				findUnuccupiedGridPoint := func() *gridPoint {
					// try random sampling, then use an exhaustive search
					if self.sideLength == 0 {
						return nil
					}

					for range 8 {
						c := gridPointCoord{
							X: mathrand.IntN(self.sideLength),
							Y: mathrand.IntN(self.sideLength),
						}
						if gridPoint, ok := self.gridPoints[c]; ok && gridPoint.Plottable && !gridPoint.Occupied {
							return gridPoint
						}
					}

					unoccupiedGridPoints := []*gridPoint{}
					for _, gridPoint := range self.gridPoints {
						if gridPoint.Plottable && !gridPoint.Occupied {
							unoccupiedGridPoints = append(unoccupiedGridPoints, gridPoint)
						}
					}
					if len(unoccupiedGridPoints) == 0 {
						return nil
					}
					return unoccupiedGridPoints[mathrand.IntN(len(unoccupiedGridPoints))]
				}

				self.resize()
				unoccupiedGridPoint := findUnuccupiedGridPoint()
				if unoccupiedGridPoint == nil {
					self.resize()
					unoccupiedGridPoint = findUnuccupiedGridPoint()
				}
				if unoccupiedGridPoint == nil {
					// resize is broken
					// TODO log
					continue
				}

				unoccupiedGridPoint.Occupied = true
				var endTime *Time
				if providerEvent.State.IsTerminal() {
					// schedule the point to be removed
					endTime = newTime(time.Now().Add(self.settings.RemoveTimeout))
				}
				extenderIps, extenderColorHexes := extenderIpsAndColorHexes(providerEvent.ExtenderIps)
				point = &ProviderGridPoint{
					X:        int32(unoccupiedGridPoint.X),
					Y:        int32(unoccupiedGridPoint.Y),
					ClientId: newId(clientId),
					State:    providerState,
					// EventTime: newTime(eventTime),
					EndTime:            endTime,
					Active:             providerEvent.State.IsActive(),
					IpFamily:           ipFamilyValue(providerEvent.IpFamily),
					IpFamilyLabel:      ipFamilyLabel(providerEvent.IpFamily),
					ExtenderIps:        extenderIps,
					ExtenderColorHexes: extenderColorHexes,
				}
				self.providerGridPoints[clientId] = point
				providerGridPointChanged = true
			}
		}

		// compute the window size here from the number of added providers
		windowCurrentSize := 0
		for _, point := range self.providerGridPoints {
			if point.Active {
				windowCurrentSize += 1
			}
		}

		if self.windowCurrentSize != windowCurrentSize || self.windowTargetSize != windowExpandEvent.TargetSize {
			self.windowCurrentSize = windowCurrentSize
			self.windowTargetSize = windowExpandEvent.TargetSize
			windowSizeChanged = true
		}
		activeProviderCount = windowCurrentSize

		// note the callback is only active while the device is connected
		connectionStatus = gridConnectionStatus(
			windowExpandEvent.MinSatisfied,
			windowExpandEvent.Failed,
			windowCurrentSize,
			locationProviderCount,
		)

		// A window moves a point for every candidate it tries, so only the
		// window's size and the status are logged by default.
		connectionStatusChanged := self.loggedConnectionStatus != connectionStatus
		self.loggedConnectionStatus = connectionStatus
		if log := deviceLog(self.connectViewController.device); windowSizeChanged || connectionStatusChanged || log.V(1).Enabled() {
			log.Infof(
				"[grid]%d->%d(%t) points=%d %s (w=%t, p=%t)\n",
				self.windowCurrentSize,
				self.windowTargetSize,
				windowExpandEvent.MinSatisfied,
				len(self.providerGridPoints),
				connectionStatus,
				windowSizeChanged,
				providerGridPointChanged,
			)
		}
	}()

	if done {
		return
	}

	// D2, second look: the entry gate was checked before the grid work above,
	// and a disconnect can land while that work runs. The dot/grid dispatches
	// get a best-effort recheck (they only make listeners re-read a grid that
	// is about to close); the STATUS write is the one that must be airtight,
	// so it re-checks the generation atomically with the write.
	if !self.connectViewController.generationCurrent(self.generation) {
		return
	}
	if providerGridPointChanged {
		self.providerGridPointsMonitor.NotifyAll()
	}
	if windowSizeChanged || providerGridPointChanged {
		self.connectViewController.gridChanged()
	}
	// the expand event carries the window-level location match, merged across
	// the windows, so the grid keeps no per-provider copy of it
	self.connectViewController.setConnectionForGeneration(
		connectionStatus,
		activeProviderCount,
		windowExpandEvent.LocationMatch,
		self.generation,
	)
}
