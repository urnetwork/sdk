//go:build !ios_extension && !sidecar_page

package sdk

// The connect screen's one snapshot (CODESTYLE "## SDK"; owner, 2026-12-08:
// "Fix now, through the SDK"). This first slice holds what the status row says
// of the connection and the main control, and the start gate's state
// (connect_start_gate.go). The notices and the tap queue join it as fields in
// later slices, so each app draws one value and listens to one listener. The
// per-field getters and listeners stay until the apps have moved.
//
// The display state is the connection status (gridConnectionStatus, count
// based) with the two desktop extras every app shows (owner, 2026-12-08:
// "Extras for all apps"):
//   - Finding providers: providers are active and the window has not reached
//     its minimum.
//   - The degrade hold: once the connection has been connected, a window that
//     drops below its minimum still shows Connected for the hold
//     (connectViewControllerSettings.DegradeHoldTimeout), and Connection
//     degraded after it, until the connection is connected again. Recovery is
//     immediate. A new connection starts over, through a gesture or to another
//     destination, so a location change builds up as Connecting, not as a
//     loss. The same destination arriving again (a remote device's sync)
//     keeps the hold.
//
// The hold ends on the clock rather than on an event, so the controller's
// goroutine wakes at its end and the snapshot listeners hear it. Everything
// here is guarded by the controller's stateLock.

import (
	"time"

	"github.com/urnetwork/connect"
)

// The values of ConnectSnapshot.DisplayState.
const (
	// no connection is asked for
	ConnectDisplayDisconnected string = "DISCONNECTED"
	// a connection is asked for and no provider is active yet
	ConnectDisplayConnecting string = "CONNECTING"
	// providers are active and the window has not reached its minimum
	ConnectDisplayFindingProviders string = "FINDING_PROVIDERS"
	// the window reached its minimum, or every provider of the location is
	// active (gridConnectionStatus); also while the degrade hold runs
	ConnectDisplayConnected string = "CONNECTED"
	// the connection was connected, and its window has been below its minimum
	// for longer than the hold. The sdk keeps reconnecting by itself.
	ConnectDisplayDegraded string = "DEGRADED"
	// the sdk's ConnectFailed for a connection that has not connected: no
	// provider was added past both outcome deadlines. The apps offer Retry.
	ConnectDisplayFailed string = "FAILED"
)

// The values of ConnectSnapshot.StatusNotice: what the status row says in
// place of the display state's words. Later slices add the other notices of
// the row here, in the order the sdk decides.
const (
	// none: the row says the display state's words
	ConnectStatusNoticeNone string = ""
	// a purchase is being confirmed (the poll after a checkout): the row says
	// "Processing subscription balance..." and the hero shows processing, over
	// the connection and the balance states, on every app (owner, 2026-12-08)
	ConnectStatusNoticeProcessing string = "PROCESSING"
)

// The values of ConnectSnapshot.DotTone: the status dot's tone, which each app
// draws in its own colour for it.
const (
	// nothing is asked for
	ConnectDotToneIdle string = "IDLE"
	// a connection is being made, providers are being found, or a purchase is
	// being confirmed
	ConnectDotToneConnecting string = "CONNECTING"
	// connected, the degrade hold included: the green of a provider added
	ConnectDotToneConnected string = "CONNECTED"
	// the connection degraded or failed: each app's failure colour
	ConnectDotToneFailure string = "FAILURE"
)

// The status row's notice in place of the display state's words (owner,
// 2026-12-08: every app shows the same line while a purchase is confirmed). A
// host that keeps no controller applies it to its own word on the poll.
func ConnectStatusNoticeFor(confirmingPurchase bool) string {
	if confirmingPurchase {
		return ConnectStatusNoticeProcessing
	}
	return ConnectStatusNoticeNone
}

// The status dot's tone for a display state and the row's notice (owner,
// 2026-12-08: degraded takes the failure colour on every app, as failed does).
// A host applies it to the display state it shows: a tap's, while one is
// pending, or the platform's own word on a state this vocabulary shares. A
// display state this build does not know is idle.
func ConnectDotToneFor(displayState string, statusNotice string) string {
	if statusNotice == ConnectStatusNoticeProcessing {
		return ConnectDotToneConnecting
	}
	switch displayState {
	case ConnectDisplayConnected:
		return ConnectDotToneConnected
	case ConnectDisplayConnecting, ConnectDisplayFindingProviders:
		return ConnectDotToneConnecting
	case ConnectDisplayDegraded, ConnectDisplayFailed:
		return ConnectDotToneFailure
	default:
		return ConnectDotToneIdle
	}
}

// The values of ConnectMainControl.Action.
const (
	ConnectMainActionConnect    string = "CONNECT"
	ConnectMainActionDisconnect string = "DISCONNECT"
	// connects again to the selection; a failed connection still stands, so
	// the press stops it first
	ConnectMainActionRetry string = "RETRY"
	// out of balance with nothing connected: the press opens the app's upgrade
	// or top-up path in place of a connect, under the words "Insufficient
	// balance" (owner, 2026-12-08: every app, never a disabled Connect)
	ConnectMainActionUpgrade string = "UPGRADE"
)

// The connect screen's main control: what a press does and whether a press is
// taken. Immutable.
type ConnectMainControl struct {
	// a ConnectMainAction* value
	Action string
	// false draws the control disabled
	Enabled bool
	// a second control beside Retry that only disconnects, always taken
	DisconnectBeside bool
}

// The main control for one reading of the connect screen (owner, 2026-12-08:
// the rule moves into the sdk, and every app's main control follows it).
//   - failed: the connection's connect failed (ConnectDisplayFailed, or the
//     platform's own failure to bring the tunnel up).
//   - sessionUp: there is a session for a disconnect to stop.
//   - disconnectRequested: a disconnect the user asked for is still running.
//   - outOfBalance: the account is out of balance, or its last balance read
//     has nothing left (ConnectStartGate.GetOutOfBalance and
//     GetBalanceExhausted).
//   - confirmingPurchase: a purchase is being confirmed (the poll after a
//     checkout).
//
// A failure offers Retry, with a Disconnect beside it while there is a
// session, since Retry alone would hold the traffic in the tunnel again. Out
// of balance a failure offers no Retry: a retry cannot succeed there.
// Otherwise the control disconnects while there is a session or a disconnect
// is running. With neither, out of balance it is the upgrade in place of a
// connect (owner, 2026-12-08: the upgrade action, never a disabled Connect),
// and it connects otherwise.
//
// A press that disconnects is always taken, except while a disconnect the
// user asked for is still running, so a second press cannot start a tunnel
// out of the first. The upgrade is always taken. A press that connects, Retry
// included, is refused while a purchase is being confirmed: the purchase's
// processing, over the upgrade too. Nothing else holds a press: a connection
// still being made can be disconnected at once.
func ConnectMainControlFor(
	failed bool,
	sessionUp bool,
	disconnectRequested bool,
	outOfBalance bool,
	confirmingPurchase bool,
) *ConnectMainControl {
	control := &ConnectMainControl{}
	switch {
	case failed && !outOfBalance && !disconnectRequested:
		control.Action = ConnectMainActionRetry
		control.DisconnectBeside = sessionUp
	case sessionUp || disconnectRequested:
		control.Action = ConnectMainActionDisconnect
	case outOfBalance && !confirmingPurchase:
		control.Action = ConnectMainActionUpgrade
	default:
		control.Action = ConnectMainActionConnect
	}
	switch control.Action {
	case ConnectMainActionDisconnect:
		control.Enabled = !disconnectRequested
	case ConnectMainActionUpgrade:
		control.Enabled = true
	default:
		control.Enabled = !confirmingPurchase
	}
	return control
}

// One reading of the connect screen. Immutable: each change is a new
// snapshot.
type ConnectSnapshot struct {
	// what the status row says of the connection: a ConnectDisplay* value
	DisplayState string
	// the providers in use, the window's active providers ("Connected to N
	// providers")
	ProviderCount int32
	// what the status row says in place of the display state's words: a
	// ConnectStatusNotice* value, from the space's start gate's word on a
	// purchase being confirmed (ConnectStatusNoticeFor)
	StatusNotice string
	// the status dot's tone: a ConnectDotTone* value (ConnectDotToneFor)
	DotTone string
	// The main control from the controller's own facts: its display state,
	// its connection, and the space's start gate (out of balance, the last
	// balance with nothing left, a purchase being confirmed). The platform's
	// own facts (the windows service's capture, the linux daemon's tunnel and
	// a disconnect in flight) are not the controller's, so a host that has
	// them applies ConnectMainControlFor with them. Never nil.
	MainControl *ConnectMainControl
	// The account is out of balance as the network space's start gate knows it
	// (ConnectStartGate.GetOutOfBalance, connect_start_gate.go): a connect
	// gesture is blocked with the upgrade prompt.
	OutOfBalance bool
	// A connect gesture waits on the account balance being read
	// (ConnectStartGate.GetStartWaiting): show connecting.
	StartWaiting bool
}

// Fires once for each change of `ConnectViewController.GetSnapshot`, on the
// controller's own goroutine and never with its lock held. Changes that come
// together may arrive as one; the snapshot given is the newest.
type ConnectSnapshotListener interface {
	ConnectSnapshotChanged(snapshot *ConnectSnapshot)
}

// Tunables of the connect view controller.
type connectViewControllerSettings struct {
	// How long the display state stays Connected after a connected
	// connection's window drops below its minimum, before it says degraded. A
	// provider migration or a probe cycle takes the window below its minimum
	// for a second or two routinely, and a status that flickered on each would
	// be noise nobody trusts; 7 s is the desktop apps' hold (owner,
	// 2026-12-08: "Extras for all apps"). Non-positive: no hold, a drop says
	// degraded at once.
	DegradeHoldTimeout time.Duration
}

func defaultConnectViewControllerSettings() *connectViewControllerSettings {
	return &connectViewControllerSettings{
		DegradeHoldTimeout: 7 * time.Second,
	}
}

// The degrade hold of one connection, folded over the statuses it reports.
// Not safe for concurrent use: the controller holds it under its stateLock.
type connectDegradeHold struct {
	// the connection has been connected
	proven bool
	// when it stopped being connected after it was; zero while it is, or
	// before it ever was
	lostTime time.Time
}

// Folds in a status the connection reported at `now`: Connected proves the
// connection, any other status after it starts the hold, and Disconnected
// ends the connection.
func (self *connectDegradeHold) report(status ConnectionStatus, now time.Time) {
	switch status {
	case Disconnected:
		self.reset()
	case Connected:
		self.proven = true
		self.lostTime = time.Time{}
	default:
		if self.proven && self.lostTime.IsZero() {
			self.lostTime = now
		}
	}
}

// A new connection: nothing proven, no hold.
func (self *connectDegradeHold) reset() {
	self.proven = false
	self.lostTime = time.Time{}
}

// The display state of a status at `now`, and the end of the running hold,
// zero with none. A status this build does not know reads as connecting.
func (self *connectDegradeHold) displayState(
	status ConnectionStatus,
	activeProviderCount int,
	now time.Time,
	holdTimeout time.Duration,
) (string, time.Time) {
	switch status {
	case Disconnected:
		return ConnectDisplayDisconnected, time.Time{}
	case Connected:
		return ConnectDisplayConnected, time.Time{}
	}
	if self.proven && !self.lostTime.IsZero() {
		// a connection that was connected and dropped is held, then
		// degraded, whatever it reports meanwhile: one that was working is not
		// one that never did
		holdEndTime := self.lostTime.Add(holdTimeout)
		if now.Before(holdEndTime) {
			return ConnectDisplayConnected, holdEndTime
		}
		return ConnectDisplayDegraded, time.Time{}
	}
	if status == ConnectFailed {
		return ConnectDisplayFailed, time.Time{}
	}
	if 0 < activeProviderCount {
		return ConnectDisplayFindingProviders, time.Time{}
	}
	return ConnectDisplayConnecting, time.Time{}
}

// What the snapshot is made of, compared to decide whether it changed.
type connectSnapshotState struct {
	displayState  string
	providerCount int
	connected     bool
	startGate     connectStartGateState
}

func (self *ConnectViewController) GetSnapshot() *ConnectSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshotWithLock()
}

func (self *ConnectViewController) AddSnapshotListener(listener ConnectSnapshotListener) Sub {
	callbackId := self.snapshotListeners.Add(listener)
	return newSub(func() {
		self.snapshotListeners.Remove(callbackId)
	})
}

func (self *ConnectViewController) snapshotWithLock() *ConnectSnapshot {
	state := self.snapshotState
	if state.displayState == "" {
		// before the first status write
		state.displayState = ConnectDisplayDisconnected
	}
	statusNotice := ConnectStatusNoticeFor(state.startGate.confirmingPurchase)
	return &ConnectSnapshot{
		DisplayState:  state.displayState,
		ProviderCount: int32(state.providerCount),
		StatusNotice:  statusNotice,
		DotTone:       ConnectDotToneFor(state.displayState, statusNotice),
		MainControl: ConnectMainControlFor(
			state.displayState == ConnectDisplayFailed,
			state.connected,
			false,
			state.startGate.outOfBalance || state.startGate.balanceExhausted,
			state.startGate.confirmingPurchase,
		),
		OutOfBalance: state.startGate.outOfBalance,
		StartWaiting: state.startGate.startWaiting,
	}
}

// Recomputes the snapshot from the connection as it stands, at the
// controller's clock, and wakes the goroutine when it changed. Called with the
// stateLock held after every change the snapshot reads: the status (after
// reporting it to the hold), the active providers, the connection, a reset of
// the hold, and the start gate's state.
func (self *ConnectViewController) updateSnapshotWithLock() {
	displayState, holdEndTime := self.degradeHold.displayState(
		self.connectionStatus,
		self.activeProviderCount,
		self.nowFunc(),
		self.settings.DegradeHoldTimeout,
	)
	self.holdEndTime = holdEndTime
	state := connectSnapshotState{
		displayState:  displayState,
		providerCount: self.activeProviderCount,
		connected:     self.connected,
		startGate:     self.startGateState,
	}
	if state == self.snapshotState {
		return
	}
	self.snapshotState = state
	self.snapshotVersion += 1
	self.snapshotMonitor.NotifyAll()
}

// The clock's half of updateSnapshotWithLock: the goroutine calls it when the
// running hold ends.
func (self *ConnectViewController) updateSnapshot() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.updateSnapshotWithLock()
}

// Delivers each change of the snapshot to its listeners, in order and
// coalesced, never with a lock held, and wakes when the running degrade hold
// ends. Ends with the controller.
func (self *ConnectViewController) run() {
	var deliveredVersion uint64
	for {
		var notify chan struct{}
		var snapshot *ConnectSnapshot
		var version uint64
		var holdEndTime time.Time
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			notify = self.snapshotMonitor.NotifyChannel()
			version = self.snapshotVersion
			if version != deliveredVersion {
				snapshot = self.snapshotWithLock()
			}
			holdEndTime = self.holdEndTime
		}()
		if snapshot != nil {
			deliveredVersion = version
			if self.ctx.Err() != nil {
				return
			}
			for _, listener := range self.snapshotListeners.Get() {
				connect.HandleError(func() {
					listener.ConnectSnapshotChanged(snapshot)
				})
			}
			continue
		}
		if holdEndTime.IsZero() {
			select {
			case <-self.ctx.Done():
				return
			case <-notify:
			}
			continue
		}
		// a running hold ends on the clock: re-read the snapshot then. Past
		// its end the read clears it, so this cannot spin.
		timeout := holdEndTime.Sub(self.nowFunc())
		if timeout <= 0 {
			self.updateSnapshot()
			continue
		}
		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		case <-time.After(timeout):
			self.updateSnapshot()
		}
	}
}
