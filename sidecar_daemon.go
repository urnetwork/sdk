//go:build !ios_extension && !js && !sidecar_http

// SidecarDaemon: a desktop app's hold on this computer's `ur daemon` for one sign-in (§18.4's desktop rows, §5.8, §5.9).
// It looks for the daemon, says by id why there is none and what helps, starts one as the person where `ur` is here and
// none answers, and hands out the Sidecar of the signed-in network once the daemon holds it.
//
//	look       a control session of its own at each look: the hello's version check, status, then the enrollment. Only a
//	           daemon of this build's version that hosts the signed-in network, online or offline, under this sign-in's
//	           client or none, is attached. No check is loosened here: what is not attached is named
//	hold       one Sidecar while the daemon holds the same sidecar_id. A daemon that ends or restarts leaves it open and
//	           reconnecting, so the controllers on it read on. One that answers as another version, locked, or without
//	           this network ends it
//	again      while unavailable, after LookMinInterval doubling to LookMaxInterval, and at once at Retry, after an action,
//	           or when the daemon goes. Attached, only the daemon's own events wake it
//	start      through this app's own ur (`ur app-daemon`, sidecar_daemon_host.go), which starts the person's installed
//	           unit where there is one and never a second daemon. At most StartMaxCount times in a row for a daemon that
//	           does not stay up; then Retry. An app in a macOS sandbox starts none itself: SidecarDaemonStarter
//	actions    Restart and Pair run only while the snapshot names them, one at a time. A locked daemon is opened by
//	           `ur unlock` at the person's own terminal: a remote app takes no pass for it (§18.5's Unlock)
//
// Reasons, actions and errors are ids. The token a pairing mints goes to the daemon alone and into no snapshot.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// SidecarDaemonSnapshot.State.
const (
	// The first look has not answered, or a daemon is starting.
	SidecarDaemonStateStarting = "starting"
	// Attached: GetSidecar answers it.
	SidecarDaemonStateReady = "ready"
	// Attached before, and the daemon does not answer now. The Sidecar is the same.
	SidecarDaemonStateReconnecting = "reconnecting"
	// Not attached: Reason says why.
	SidecarDaemonStateUnavailable = "unavailable"
)

// SidecarDaemonSnapshot.Reason.
const (
	SidecarDaemonReasonSignedOut = "signed_out"
	// Signed in, with no client registered yet.
	SidecarDaemonReasonNoDevice = "no_device"
	// This platform or build reaches no daemon.
	SidecarDaemonReasonUnsupported = "unsupported"
	// No ur is on this computer.
	SidecarDaemonReasonNotInstalled = "not_installed"
	// ur is here and no daemon answers.
	SidecarDaemonReasonNoDaemon = "no_daemon"
	// A daemon was started and did not stay up.
	SidecarDaemonReasonStartFailed = "start_failed"
	// The daemon is another release than this app.
	SidecarDaemonReasonOtherVersion = "other_version"
	// What is at the socket is not this person's daemon, or may not be opened.
	SidecarDaemonReasonRefused = "refused"
	// The daemon runs and could open no sidecar.
	SidecarDaemonReasonNoSidecar = "no_sidecar"
	// A pass locks the daemon's keys.
	SidecarDaemonReasonLocked = "locked"
	// The daemon does not hold this network.
	SidecarDaemonReasonNotPaired = "not_paired"
	// The daemon holds this network under another sign-in's client.
	SidecarDaemonReasonOtherSignIn = "other_sign_in"
	// The daemon's keys for this network are lost, so it cannot be paired as it is.
	SidecarDaemonReasonKeystoreLost = "keystore_lost"
	// This computer was removed from the network.
	SidecarDaemonReasonRevoked = "revoked"
	// The daemon did not answer in time, or not as this app reads it.
	SidecarDaemonReasonFailed = "failed"
)

// SidecarDaemonSnapshot.Action: the one thing the person can do, "" for none. The app has a call for retry, restart and
// pair; the others it only says. Busy names restart, pair or start.
const (
	SidecarDaemonActionRetry     = "retry"
	SidecarDaemonActionSignIn    = "sign_in"
	SidecarDaemonActionInstall   = "install"
	SidecarDaemonActionUpdateUr  = "update_ur"
	SidecarDaemonActionUpdateApp = "update_app"
	SidecarDaemonActionRestart   = "restart"
	SidecarDaemonActionPair      = "pair"
	// `ur unlock` at the person's own terminal.
	SidecarDaemonActionUnlock = "unlock"
	// Busy alone: the app starts the daemon itself.
	SidecarDaemonActionStart = "start"
)

// SidecarDaemonSnapshot.ActionError.
const (
	// The network, or the daemon, refused the pairing.
	SidecarDaemonErrorPairRefused = "pair_refused"
	// The network has as many devices as its plan holds.
	SidecarDaemonErrorPairLimit = "pair_limit"
	// The daemon took the pairing, and its sidecar has not come up yet.
	SidecarDaemonErrorPairUnready = "pair_unready"
	// The restart could not be asked for.
	SidecarDaemonErrorRestartFailed = "restart_failed"
	// The daemon went away during the action.
	SidecarDaemonErrorDaemonLost = "daemon_lost"
	SidecarDaemonErrorFailed     = "failed"
)

// How an app reaches its daemon. json in the C ABI.
type SidecarDaemonSettings struct {
	// The instance (§5.9). Empty is the default's.
	Instance string `json:"instance,omitempty"`
	// A sandboxed macOS app's app-group container, absolute: SidecarSettings.DaemonSocketDir.
	DaemonSocketDir string `json:"daemon_socket_dir,omitempty"`
	// The ur this app came with, absolute, as in a macOS bundle or beside a Windows app. Empty looks where this
	// system's packages put it.
	UrPath string `json:"ur_path,omitempty"`
	// Look only: start no daemon.
	NoStart bool `json:"no_start,omitempty"`
}

// The defaults: the default instance, this system's ur, and a daemon started where none runs.
func DefaultSidecarDaemonSettings() *SidecarDaemonSettings {
	return &SidecarDaemonSettings{Instance: "default"}
}

// Where the app's hold on the daemon stands. json in the C ABI.
type SidecarDaemonSnapshot struct {
	// Rises with every change.
	Version int64 `json:"version"`
	// starting, ready, reconnecting or unavailable.
	State string `json:"state"`
	// Why it is unavailable, or why a lost daemon is not back.
	Reason string `json:"reason"`
	Action string `json:"action"`
	// The action under way, "" for none.
	Busy string `json:"busy"`
	// Why the last action failed. Another action clears it.
	ActionError string `json:"action_error"`
	// Rises with every Sidecar handed out: controllers of the one before are to be opened again.
	Generation int64 `json:"generation"`
	// This build's release, and the daemon's as it last answered.
	AppVersion    string `json:"app_version"`
	DaemonVersion string `json:"daemon_version"`
	// The Reason that Support's form names to the URnetwork team: the one that keeps the person signed in now from
	// their sidecar, also while it starts again. "" with one, before the first is known, and while nobody is signed in.
	HelpReasonId string `json:"help_reason_id"`
}

// Told that the snapshot changed, on a Go thread, bursts told once.
type SidecarDaemonListener interface {
	OnSidecarDaemonChanged()
}

// Starts ur for an app whose own children cannot be it: what a sandboxed macOS app starts runs in its sandbox, so the app
// opens the ur.app in its bundle through the system, and ur starts as `ur app-daemon start` does. gomobile only.
type SidecarDaemonStarter interface {
	// Asks the system to open the app's ur and returns whether it could be asked. On a Go thread.
	StartUr() bool
}

// The tunables of a SidecarDaemon.
type sidecarDaemonTuning struct {
	// The first wait before looking again, doubling to LookMaxInterval while nothing changes.
	LookMinInterval time.Duration
	LookMaxInterval time.Duration
	// The bound of one look.
	LookTimeout time.Duration
	// How long a daemon that answers may take to know its sidecar_id before that is a failure.
	IdentityTimeout time.Duration
	// The bound of `ur app-daemon start`, whose own wait for the daemon is shorter.
	StartTimeout time.Duration
	// The starts in a row, each within StartSettleTimeout of the one before, after which only Retry starts another.
	StartMaxCount      int
	StartSettleTimeout time.Duration
	// The bounds of the actions. A daemon reads that it is to restart within its WatchInterval, a minute.
	PairTimeout    time.Duration
	RestartTimeout time.Duration
}

func defaultSidecarDaemonTuning() *sidecarDaemonTuning {
	return &sidecarDaemonTuning{
		LookMinInterval:    time.Second,
		LookMaxInterval:    30 * time.Second,
		LookTimeout:        15 * time.Second,
		IdentityTimeout:    30 * time.Second,
		StartTimeout:       45 * time.Second,
		StartMaxCount:      3,
		StartSettleTimeout: time.Minute,
		PairTimeout:        2 * time.Minute,
		RestartTimeout:     3 * time.Minute,
	}
}

// `ur app-daemon`'s answer, one JSON object on stdout (sidecar's cli/cmd_app_daemon.go).
type sidecarDaemonUrAnswer struct {
	// One of the results below.
	Result string `json:"result"`
	// The release of the ur that answers.
	UrVersion string `json:"ur_version"`
	// The release of the daemon it found, or the newer one that last ran this instance.
	DaemonVersion string `json:"daemon_version,omitempty"`
	// A restart would bring up this ur's release.
	Restart bool `json:"restart,omitempty"`
}

// sidecarDaemonUrAnswer.Result.
const (
	// A daemon of this release answers.
	sidecarDaemonUrResultRunning = "running"
	// Another release answers, or this ur is another release than the app, and nothing was started.
	sidecarDaemonUrResultOtherVersion = "other_version"
	// A newer release last ran this instance, so nothing was started.
	sidecarDaemonUrResultNewerState = "newer_state"
)

// What this computer gives a SidecarDaemon, by platform (sidecar_daemon_host.go).
type sidecarDaemonHost interface {
	// The release this build attaches to.
	version() string
	// Why a dial or a call failed: a reason id, and the daemon's release where it named one.
	reasonOf(err error) (reason string, daemonVersion string)
	// Whether this app may start a program that outlives it, which a sandboxed one may not.
	canStart() bool
	// The ur this app starts, "" for none, and a stamp that changes when its file does.
	findUr(urPath string) (path string, stamp string)
	// Runs ur with args and decodes its answer.
	runUr(ctx context.Context, path string, args []string) (*sidecarDaemonUrAnswer, error)
}

// Who the app is signed in as: the network, and the client this sign-in registered.
type sidecarDaemonIdentity struct {
	networkId connect.Id
	clientId  connect.Id
}

// The Sidecar handed out, and whose it is.
type sidecarDaemonAttached struct {
	owner     *Sidecar
	backend   *sidecarRemoteBackend
	identity  sidecarDaemonIdentity
	sidecarId *Id
	// The events long-poll has answered: before that a session that does not is not a lost one. Under the
	// SidecarDaemon's stateLock.
	carried bool
}

// The ur that started nothing, because it or the instance's state is of another release, and what the hold says of it.
type sidecarDaemonRefusedStart struct {
	path          string
	stamp         string
	daemonVersion string
	action        string
}

// What one look found.
type sidecarDaemonLook struct {
	reason        string
	action        string
	daemonVersion string
	// attached, with an empty reason
	attached *sidecarDaemonAttached
	// the daemon answers and does not know its sidecar_id yet
	pending bool
	// a daemon was just started: look at once
	again bool
}

// See the file's comment. Safe for concurrent use; every method returns at once.
type SidecarDaemon struct {
	ctx            context.Context
	cancel         context.CancelFunc
	api            *Api
	localState     *LocalState
	presenceSigner SidecarPresenceSigner
	settings       SidecarDaemonSettings
	tuning         *sidecarDaemonTuning
	host           sidecarDaemonHost
	// a test's dial, nil for the instance's socket
	dial sidecarControlDial
	now  func() time.Time

	listeners *connect.CallbackList[SidecarDaemonListener]
	// one token each: the snapshot changed, and look now
	changed chan struct{}
	wake    chan struct{}
	// closed once run has returned
	done chan struct{}

	stateLock sync.Mutex
	snapshot  SidecarDaemonSnapshot
	attached  *sidecarDaemonAttached
	// whose HelpReasonId the snapshot has
	helpIdentity sidecarDaemonIdentity
	closed       bool
	// Retry was pressed since the last look: a daemon that would not stay up is started again
	retried bool
	starter SidecarDaemonStarter

	// the loop's own
	startCount int
	startTime  time.Time
	// kept while that ur stays as it is: asked at every look, it would show starting each time
	refusedStart  *sidecarDaemonRefusedStart
	pendingTime   time.Time
	otherVersion  string
	otherUrStamp  string
	otherUrAnswer *sidecarDaemonUrAnswer
}

// The app's hold on this computer's daemon for the signed-in device, until Close. presenceSigner is the app's presence
// key, nil for none (SidecarPresenceSigner). nil settings are the defaults. Never nil.
func (self *Api) OpenSidecarDaemon(localState *LocalState, presenceSigner SidecarPresenceSigner, settings *SidecarDaemonSettings) *SidecarDaemon {
	daemon := newSidecarDaemon(self, localState, presenceSigner, settings, defaultSidecarDaemonTuning(), newSidecarDaemonHost(), nil)
	daemon.start()
	return daemon
}

// A SidecarDaemon that has not begun, for a test's host and dial.
func newSidecarDaemon(api *Api, localState *LocalState, presenceSigner SidecarPresenceSigner, settings *SidecarDaemonSettings,
	tuning *sidecarDaemonTuning, host sidecarDaemonHost, dial sidecarControlDial) *SidecarDaemon {
	if settings == nil {
		settings = DefaultSidecarDaemonSettings()
	}
	ctx, cancel := context.WithCancel(api.ctx)
	return &SidecarDaemon{
		ctx:            ctx,
		cancel:         cancel,
		api:            api,
		localState:     localState,
		presenceSigner: presenceSigner,
		settings:       *settings,
		tuning:         tuning,
		host:           host,
		dial:           dial,
		now:            time.Now,
		listeners:      connect.NewCallbackList[SidecarDaemonListener](),
		changed:        make(chan struct{}, 1),
		wake:           make(chan struct{}, 1),
		done:           make(chan struct{}),
		snapshot: SidecarDaemonSnapshot{
			Version:    1,
			State:      SidecarDaemonStateStarting,
			AppVersion: host.version(),
		},
	}
}

func (self *SidecarDaemon) start() {
	go connect.HandleError(self.publish)
	go connect.HandleError(self.run)
}

// Where the hold stands now. Never nil.
func (self *SidecarDaemon) GetSnapshot() *SidecarDaemonSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	snapshot := self.snapshot
	return &snapshot
}

// The attached Sidecar, the same one until Generation moves; nil while there is none. This closes it: the app does not.
func (self *SidecarDaemon) GetSidecar() *Sidecar {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.attached == nil {
		return nil
	}
	return self.attached.owner
}

func (self *SidecarDaemon) AddListener(listener SidecarDaemonListener) Sub {
	if listener == nil {
		return newSub(func() {})
	}
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Looks now, and starts a daemon again where one would not stay up.
func (self *SidecarDaemon) Retry() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.retried = true
	}()
	self.lookNow()
}

// Gives the way to start ur of an app that may not start it itself, nil for none. Ignored where the app may.
func (self *SidecarDaemon) SetStarter(starter SidecarDaemonStarter) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.starter = starter
	}()
	self.lookNow()
}

// Restarts the daemon on the release that is installed, ending what it has open. Only while Action is restart.
func (self *SidecarDaemon) Restart() {
	self.act(SidecarDaemonActionRestart, self.tuning.RestartTimeout, func(ctx context.Context) string {
		path, _ := self.host.findUr(self.settings.UrPath)
		if path == "" {
			return SidecarDaemonErrorRestartFailed
		}
		answer, err := self.host.runUr(ctx, path, self.urArgs("restart"))
		if err != nil || answer.Result != sidecarDaemonUrResultRunning {
			return SidecarDaemonErrorRestartFailed
		}
		return ""
	})
}

// Sets this computer up for the signed-in network (§5.8's pairing): mints the daemon's child client under this
// sign-in's client and gives it to the daemon. No tunnel or device session is needed. Only while Action is pair.
func (self *SidecarDaemon) Pair() {
	self.act(SidecarDaemonActionPair, self.tuning.PairTimeout, func(ctx context.Context) string {
		identity, reason := self.identity()
		deviceJwt := self.clientJwt()
		if reason != "" || deviceJwt == "" {
			return SidecarDaemonErrorPairRefused
		}
		owner, backend, err := self.open(identity)
		if err != nil {
			return SidecarDaemonErrorFailed
		}
		defer owner.Close()
		_, err = owner.pairWithDeviceJwt(ctx, backend, self.api, deviceJwt)
		return sidecarDaemonPairErrorOf(err)
	})
}

// Ends the hold and closes its Sidecar. The daemon runs on. Safe to call again.
func (self *SidecarDaemon) Close() {
	self.cancel()
	attached := func() *sidecarDaemonAttached {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		attached := self.attached
		self.attached = nil
		return attached
	}()
	if attached != nil {
		attached.owner.Close()
	}
}

// The error id of a pairing, "" for none.
func sidecarDaemonPairErrorOf(err error) string {
	var minted *sidecarChildMintRefusal
	var refusal *sidecarControlError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &minted):
		if minted.code == "upgrade_required" || minted.code == "client_limit_exceeded" {
			return SidecarDaemonErrorPairLimit
		}
		return SidecarDaemonErrorPairRefused
	case errors.Is(err, errSidecarRemotePairNotReady):
		return SidecarDaemonErrorPairUnready
	case errors.Is(err, errSidecarRemotePairRefused), errors.Is(err, errSidecarRemoteChildMarks), errors.As(err, &refusal):
		return SidecarDaemonErrorPairRefused
	case errors.Is(err, errSidecarRemoteOffline), errors.Is(err, errSidecarRemoteClosed):
		return SidecarDaemonErrorDaemonLost
	}
	return SidecarDaemonErrorFailed
}

// Runs an action the snapshot names, alone, and looks again after it. f answers an error id.
func (self *SidecarDaemon) act(action string, timeout time.Duration, f func(ctx context.Context) string) {
	begun := self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if snapshot.Action != action || snapshot.Busy != "" {
			return false
		}
		snapshot.Busy, snapshot.ActionError = action, ""
		return true
	})
	if !begun {
		return
	}
	go func() {
		errorId, err := traceWithReturn(func() string {
			ctx, cancel := context.WithTimeout(self.ctx, timeout)
			defer cancel()
			return f(ctx)
		})
		if err != nil {
			errorId = SidecarDaemonErrorFailed
		}
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			snapshot.Busy, snapshot.ActionError = "", errorId
			return true
		})
		self.lookNow()
	}()
}

// Changes the snapshot under the lock and tells the listeners, where f says it changed and nothing closed.
func (self *SidecarDaemon) change(f func(snapshot *SidecarDaemonSnapshot) bool) bool {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return false
		}
		next := self.snapshot
		if !f(&next) || next == self.snapshot {
			return false
		}
		next.Version = self.snapshot.Version + 1
		self.snapshot = next
		return true
	}()
	if changed {
		select {
		case self.changed <- struct{}{}:
		default:
		}
	}
	return changed
}

// Tells the listeners of each change, one call for a burst.
func (self *SidecarDaemon) publish() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.changed:
		}
		for _, listener := range self.listeners.Get() {
			if self.ctx.Err() != nil {
				return
			}
			trace(listener.OnSidecarDaemonChanged)
		}
	}
}

func (self *SidecarDaemon) lookNow() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Looks until Close.
func (self *SidecarDaemon) run() {
	defer close(self.done)
	wait := time.Duration(0)
	previous := ""
	for self.ctx.Err() == nil {
		look := self.look()
		self.apply(look)
		if look.again {
			continue
		}
		if look.attached != nil {
			previous, wait = "", 0
			if !self.lost() {
				select {
				case <-self.ctx.Done():
				case <-self.wake:
				}
				continue
			}
			// the daemon is back, and the Sidecar's own sessions are about to be
		} else if look.pending || look.reason != previous || wait == 0 {
			previous, wait = look.reason, self.tuning.LookMinInterval
		} else {
			wait = min(2*wait, self.tuning.LookMaxInterval)
		}
		timer := time.NewTimer(max(wait, self.tuning.LookMinInterval))
		select {
		case <-self.ctx.Done():
		case <-self.wake:
			wait = 0
		case <-timer.C:
		}
		timer.Stop()
	}
}

// Whether an attached Sidecar waits for its daemon.
func (self *SidecarDaemon) lost() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.attached != nil && self.attached.state() == SidecarDaemonStateReconnecting
}

// The signed-in network and its client, or why there is none.
func (self *SidecarDaemon) identity() (sidecarDaemonIdentity, string) {
	jwt := self.api.GetByJwt()
	networkId, ok := credentialNetworkId(jwt)
	if !ok {
		return sidecarDaemonIdentity{}, SidecarDaemonReasonSignedOut
	}
	clientId, ok := desktopClientId(jwt, self.localState)
	if !ok {
		return sidecarDaemonIdentity{}, SidecarDaemonReasonNoDevice
	}
	return sidecarDaemonIdentity{networkId: networkId, clientId: clientId}, ""
}

// The token of the client desktopClientId names, which identity checked is of the same network.
func (self *SidecarDaemon) clientJwt() string {
	jwt := self.api.GetByJwt()
	if _, err := parseByJwtClientId(jwt); err == nil {
		return jwt
	}
	if self.localState == nil {
		return ""
	}
	return self.localState.GetByClientJwt()
}

// A Sidecar on the daemon's network of identity, which follows nothing until it is attached. The caller closes it.
func (self *SidecarDaemon) open(identity sidecarDaemonIdentity) (*Sidecar, *sidecarRemoteBackend, error) {
	settings := DefaultSidecarSettings()
	settings.Instance = self.instance()
	settings.DaemonSocketDir = self.settings.DaemonSocketDir
	owner, err := newSidecarRemote(self.ctx, self.presenceSigner, settings, &sidecarRemoteOptions{
		menuNetworkId: newId(identity.networkId),
		dial:          self.dial,
	})
	if err != nil {
		return nil, nil, err
	}
	_, remote := owner.backends()
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok {
		owner.Close()
		return nil, nil, errSidecarNotRemote
	}
	return owner, backend, nil
}

func (self *SidecarDaemon) instance() string {
	if self.settings.Instance == "" {
		return DefaultSidecarDaemonSettings().Instance
	}
	return self.settings.Instance
}

// One look: what answers now, starting a daemon where none does.
func (self *SidecarDaemon) look() *sidecarDaemonLook {
	identity, reason := self.identity()
	if reason != "" {
		action := ""
		if reason == SidecarDaemonReasonSignedOut {
			action = SidecarDaemonActionSignIn
		}
		return &sidecarDaemonLook{reason: reason, action: action}
	}
	retried := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		retried := self.retried
		self.retried = false
		return retried
	}()
	if retried {
		self.startCount = 0
		self.otherUrAnswer, self.refusedStart = nil, nil
	}
	look := self.lookAt(identity)
	if look.reason != SidecarDaemonReasonNoDaemon {
		// a daemon that ran meanwhile may have changed what the next start is told
		self.refusedStart = nil
	}
	switch look.reason {
	case SidecarDaemonReasonNoDaemon:
		return self.startUr(identity, look)
	case SidecarDaemonReasonOtherVersion:
		look.action = self.otherVersionAction(look.daemonVersion)
	}
	return look
}

// What the daemon at the socket is to identity.
func (self *SidecarDaemon) lookAt(identity sidecarDaemonIdentity) *sidecarDaemonLook {
	ctx, cancel := context.WithTimeout(self.ctx, self.tuning.LookTimeout)
	defer cancel()
	owner, backend, err := self.open(identity)
	if err != nil {
		reason, _ := self.host.reasonOf(err)
		look := &sidecarDaemonLook{reason: reason}
		if reason != SidecarDaemonReasonUnsupported {
			look.action = SidecarDaemonActionRetry
		}
		return look
	}
	look := self.lookOver(ctx, owner, backend, identity)
	if look.attached == nil {
		owner.Close()
	}
	return look
}

// lookAt over an open Sidecar, attached in the answer where it is this sign-in's.
func (self *SidecarDaemon) lookOver(ctx context.Context, owner *Sidecar, backend *sidecarRemoteBackend, identity sidecarDaemonIdentity) *sidecarDaemonLook {
	status, err := backend.refreshStatus(ctx)
	if err != nil {
		reason, daemonVersion := self.host.reasonOf(err)
		return &sidecarDaemonLook{reason: reason, action: SidecarDaemonActionRetry, daemonVersion: daemonVersion}
	}
	look := &sidecarDaemonLook{daemonVersion: status.Version}
	look.reason, look.action = sidecarDaemonStatusReason(backend, status, newId(identity.networkId))
	if look.reason != "" {
		return look
	}
	var enrollment sidecar.SidecarEnrollment
	if backend.sidecarId() == nil || json.Unmarshal([]byte(owner.GetEnrollment()), &enrollment) != nil || !enrollment.Enrolled {
		return self.pendingLook(look)
	}
	self.pendingTime = time.Time{}
	if enrollment.ParentClientId != "" && enrollment.ParentClientId != identity.clientId.String() {
		// a pairing binds the next generation under this sign-in's client, its sidecar_id kept (§5.8)
		look.reason, look.action = SidecarDaemonReasonOtherSignIn, SidecarDaemonActionPair
		return look
	}
	if current, _ := self.identity(); current != identity {
		// signed out, or in as someone else, meanwhile
		look.reason, look.action = SidecarDaemonReasonFailed, SidecarDaemonActionRetry
		return look
	}
	look.attached = &sidecarDaemonAttached{owner: owner, backend: backend, identity: identity, sidecarId: backend.sidecarId()}
	return look
}

// A daemon that hosts the network and does not know its identity yet, as while it starts: looked at again soon, and a
// failure past IdentityTimeout.
func (self *SidecarDaemon) pendingLook(look *sidecarDaemonLook) *sidecarDaemonLook {
	now := self.now()
	if self.pendingTime.IsZero() {
		self.pendingTime = now
	}
	if now.Sub(self.pendingTime) < self.tuning.IdentityTimeout {
		look.pending = true
		return look
	}
	look.reason, look.action = SidecarDaemonReasonFailed, SidecarDaemonActionRetry
	return look
}

// Why a daemon that answered is not attached, "" where nothing in its status says so.
func sidecarDaemonStatusReason(backend *sidecarRemoteBackend, status *sidecarControlStatus, networkId *Id) (string, string) {
	if status.NoSidecar != "" {
		return SidecarDaemonReasonNoSidecar, SidecarDaemonActionRetry
	}
	row, hosted := backend.statusOf(status, networkId)
	state, reason := sidecarRemoteStateOf(row.state, row.reason)
	switch {
	case state == sidecarRemoteStateLocked, !hosted && status.State == sidecarRemoteStateLocked:
		return SidecarDaemonReasonLocked, SidecarDaemonActionUnlock
	case state == sidecarRemoteStateRevoked:
		return SidecarDaemonReasonRevoked, ""
	case state == sidecarRemoteStateUnenrolled && reason == string(sidecar.SidecarReasonKeystoreLost):
		return SidecarDaemonReasonKeystoreLost, ""
	case state == sidecarRemoteStateUnenrolled:
		return SidecarDaemonReasonNotPaired, SidecarDaemonActionPair
	}
	return "", ""
}

// The args of an app-daemon command for this app's instance and release.
func (self *SidecarDaemon) urArgs(command string) []string {
	return []string{"--instance=" + self.instance(), "app-daemon", command, "--app-version=" + self.host.version()}
}

// Starts a daemon through this app's ur where the app starts one, or says why none runs.
func (self *SidecarDaemon) startUr(identity sidecarDaemonIdentity, look *sidecarDaemonLook) *sidecarDaemonLook {
	run := func(ctx context.Context) (*sidecarDaemonUrAnswer, error) {
		return self.startThroughApp(ctx, identity)
	}
	path, stamp := "", ""
	if self.host.canStart() {
		path, stamp = self.host.findUr(self.settings.UrPath)
		if path == "" {
			look.reason, look.action = SidecarDaemonReasonNotInstalled, SidecarDaemonActionInstall
			return look
		}
		run = func(ctx context.Context) (*sidecarDaemonUrAnswer, error) {
			return self.host.runUr(ctx, path, self.urArgs("start"))
		}
	} else if self.appStarter() == nil {
		// whether ur is here is not for a sandboxed app to see
		return look
	}
	if self.settings.NoStart {
		return look
	}
	if refused := self.refusedStart; refused != nil && refused.path == path && refused.stamp == stamp {
		look.reason, look.action, look.daemonVersion = SidecarDaemonReasonOtherVersion, refused.action, refused.daemonVersion
		return look
	}
	now := self.now()
	if self.tuning.StartSettleTimeout <= now.Sub(self.startTime) && self.startCount < self.tuning.StartMaxCount {
		self.startCount = 0
	}
	if self.tuning.StartMaxCount <= self.startCount {
		// until Retry: a daemon that does not stay up is not started in a slow loop either
		look.reason = SidecarDaemonReasonStartFailed
		return look
	}
	self.startCount++
	self.startTime = now
	busy := self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if snapshot.Busy != "" {
			return false
		}
		snapshot.Busy = SidecarDaemonActionStart
		if self.attached == nil {
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateStarting, "", ""
		}
		return true
	})
	answer, err := func() (*sidecarDaemonUrAnswer, error) {
		ctx, cancel := context.WithTimeout(self.ctx, self.tuning.StartTimeout)
		defer cancel()
		return run(ctx)
	}()
	if busy {
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			snapshot.Busy = ""
			return true
		})
	}
	switch {
	case err != nil:
		look.reason = SidecarDaemonReasonStartFailed
	case answer.Result == sidecarDaemonUrResultRunning:
		look.again = true
	case answer.Result == sidecarDaemonUrResultOtherVersion, answer.Result == sidecarDaemonUrResultNewerState:
		// nothing was started, so nothing failed to stay up
		self.startCount = 0
		look.reason = SidecarDaemonReasonOtherVersion
		look.daemonVersion = answer.DaemonVersion
		if look.daemonVersion == "" {
			look.daemonVersion = answer.UrVersion
		}
		look.action = sidecarDaemonUpdateAction(self.host.version(), look.daemonVersion)
		self.refusedStart = &sidecarDaemonRefusedStart{path: path, stamp: stamp, daemonVersion: look.daemonVersion, action: look.action}
	default:
		look.reason = SidecarDaemonReasonStartFailed
	}
	return look
}

func (self *SidecarDaemon) appStarter() SidecarDaemonStarter {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.starter
}

// Has the app open its ur, and waits for a daemon: a ur the system opened gives this app no answer. Whatever answers then
// is judged by the next look.
func (self *SidecarDaemon) startThroughApp(ctx context.Context, identity sidecarDaemonIdentity) (*sidecarDaemonUrAnswer, error) {
	starter := self.appStarter()
	if starter == nil {
		return nil, errors.New("the app starts no ur")
	}
	if asked, err := traceWithReturn(starter.StartUr); err != nil || !asked {
		return nil, errors.New("the app could not open its ur")
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(self.tuning.LookMinInterval):
		}
		if self.answers(ctx, identity) {
			return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning}, nil
		}
	}
}

// Whether any daemon is at the socket, of whatever release and state.
func (self *SidecarDaemon) answers(ctx context.Context, identity sidecarDaemonIdentity) bool {
	owner, backend, err := self.open(identity)
	if err != nil {
		return false
	}
	defer owner.Close()
	_, err = backend.refreshStatus(ctx)
	if err == nil {
		return true
	}
	reason, _ := self.host.reasonOf(err)
	return ctx.Err() == nil && reason != SidecarDaemonReasonNoDaemon
}

// What helps with a daemon of daemonVersion: a restart where this app's ur says one brings up the app's release, else an
// update of whichever is older. The answer is kept until the daemon or the installed ur changes.
func (self *SidecarDaemon) otherVersionAction(daemonVersion string) string {
	path, stamp := "", ""
	if self.host.canStart() {
		path, stamp = self.host.findUr(self.settings.UrPath)
	}
	if path != "" && (self.otherUrAnswer == nil || self.otherVersion != daemonVersion || self.otherUrStamp != stamp) {
		ctx, cancel := context.WithTimeout(self.ctx, self.tuning.LookTimeout)
		defer cancel()
		answer, err := self.host.runUr(ctx, path, self.urArgs("look"))
		if err != nil {
			answer = nil
		}
		self.otherVersion, self.otherUrStamp, self.otherUrAnswer = daemonVersion, stamp, answer
	}
	if path != "" && self.otherUrAnswer != nil && self.otherUrAnswer.Restart && self.otherUrAnswer.UrVersion == self.host.version() {
		return SidecarDaemonActionRestart
	}
	return sidecarDaemonUpdateAction(self.host.version(), daemonVersion)
}

// Which of the app and the daemon is to be updated: the older.
func sidecarDaemonUpdateAction(appVersion string, daemonVersion string) string {
	if sidecarDaemonVersionCompare(appVersion, daemonVersion) < 0 {
		return SidecarDaemonActionUpdateApp
	}
	return SidecarDaemonActionUpdateUr
}

// Compares two releases, yyyy.m.d+code, number by number. A build with no version is older than any release.
func sidecarDaemonVersionCompare(a string, b string) int {
	partsOf := func(version string) [4]uint64 {
		parts := [4]uint64{}
		i := 0
		for _, c := range version {
			if '0' <= c && c <= '9' {
				parts[i] = parts[i]*10 + uint64(c-'0')
				continue
			}
			i += 1
			if len(parts) <= i {
				break
			}
		}
		return parts
	}
	aParts, bParts := partsOf(a), partsOf(b)
	for i := range aParts {
		if aParts[i] != bParts[i] {
			if aParts[i] < bParts[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Whether a daemon that does not answer for reason may be back with the same sidecar, so an attached one is kept.
func sidecarDaemonMayReturn(reason string) bool {
	switch reason {
	case SidecarDaemonReasonNoDaemon, SidecarDaemonReasonNotInstalled, SidecarDaemonReasonStartFailed, SidecarDaemonReasonFailed:
		return true
	}
	return false
}

// Whether attached stays for identity after look.
func (self *sidecarDaemonAttached) stays(identity sidecarDaemonIdentity, look *sidecarDaemonLook) bool {
	switch {
	case self.identity != identity:
		return false
	case look.attached != nil:
		return look.attached.identity == identity && sidecarControlSameId(self.sidecarId, look.attached.sidecarId)
	case look.again, look.pending:
		return true
	}
	return sidecarDaemonMayReturn(look.reason)
}

// The snapshot's HelpReasonId for the person of identity, zero for nobody.
func (self *SidecarDaemon) helpReasonWithLock(identity sidecarDaemonIdentity, snapshot *SidecarDaemonSnapshot) string {
	same := self.helpIdentity == identity
	self.helpIdentity = identity
	switch {
	case self.attached != nil || identity == sidecarDaemonIdentity{}:
		return ""
	case snapshot.State == SidecarDaemonStateUnavailable:
		return snapshot.Reason
	case same:
		return snapshot.HelpReasonId
	}
	return ""
}

// Takes a look's result: attaches, keeps or ends the Sidecar, and publishes.
func (self *SidecarDaemon) apply(look *sidecarDaemonLook) {
	identity, _ := self.identity()
	var ended *Sidecar
	taken := false
	self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if look.daemonVersion != "" {
			snapshot.DaemonVersion = look.daemonVersion
		}
		if self.attached != nil && !self.attached.stays(identity, look) {
			ended = self.attached.owner
			self.attached = nil
		}
		switch {
		case self.attached != nil:
			snapshot.State, snapshot.Reason, snapshot.Action = self.attached.state(), "", ""
			if snapshot.State == SidecarDaemonStateReconnecting {
				snapshot.Reason, snapshot.Action = look.reason, look.action
			}
		case look.attached != nil:
			self.attached = look.attached
			taken = true
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateReady, "", ""
			snapshot.Generation++
		case look.pending, look.again:
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateStarting, "", ""
		default:
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateUnavailable, look.reason, look.action
		}
		snapshot.HelpReasonId = self.helpReasonWithLock(identity, snapshot)
		return true
	})
	if ended != nil {
		ended.Close()
	}
	switch {
	case look.attached == nil:
	case taken:
		self.follow(look.attached)
	default:
		look.attached.owner.Close()
	}
}

// ready, or reconnecting once a session that answered is lost. Under the SidecarDaemon's stateLock.
func (self *sidecarDaemonAttached) state() string {
	carry := self.backend.eventsCarry()
	self.carried = self.carried || carry
	if self.carried && !carry {
		return SidecarDaemonStateReconnecting
	}
	return SidecarDaemonStateReady
}

// Follows the attached Sidecar: its session coming and going, and a state that ends the hold.
func (self *SidecarDaemon) follow(attached *sidecarDaemonAttached) {
	attached.backend.carryChanged = func() {
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			if self.attached != attached {
				return false
			}
			snapshot.State, snapshot.Reason, snapshot.Action = attached.state(), "", ""
			return true
		})
		// gone: look for it. back: the loop stops its timed looks
		self.lookNow()
	}
	attached.owner.AddEventListener(sidecarDaemonStateWatch(self.lookNow))
	attached.owner.followRemote(attached.backend)
}

// Wakes the look at a state in which the daemon no longer serves this sign-in.
type sidecarDaemonStateWatch func()

func (self sidecarDaemonStateWatch) SidecarEventReceived(event *SidecarEvent) {
	if event == nil || event.Kind != sidecarControlEventKindState {
		return
	}
	switch event.State {
	case sidecarRemoteStateLocked, sidecarRemoteStateUnenrolled, sidecarRemoteStateRevoked:
		self()
	}
}
