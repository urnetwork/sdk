//go:build !ios_extension && !js && !sidecar_http

// SidecarDaemon: a desktop app's hold on this computer's `ur daemon` for one sign-in (§18.4's desktop rows, §5.8, §5.9).
// It looks for the daemon, says by id why there is none and what helps, starts one as the person where `ur` is here and
// none answers, and hands out the Sidecar of the signed-in network once the daemon holds it.
//
//	look       a control session of its own at each look: the hello's version check, status, then the enrollment. Only a
//	           daemon of this build's version that hosts the signed-in network, online or offline, for this member of it
//	           is attached. No check is loosened here: what is not attached is named
//	person     a team is one network of several people. The enrollment names the member whose sidecar it is, which must be
//	           the sign-in's own: another member's daemon is other_sign_in, whatever its state, with nothing of it shown
//	           and no pairing offered, since a pairing would take that person's mail and sessions along. A daemon that
//	           names nobody is not attached either. A sign-in that changes ends the hold at once (sidecar_person.go)
//	hold       one Sidecar while the daemon holds the same sidecar_id. A daemon that ends or restarts leaves it open and
//	           reconnecting, so the controllers on it read on. One that answers as another version, locked, or without
//	           this network ends it. The same person signed in again, under a new client, keeps it
//	again      while unavailable, after LookMinInterval doubling to LookMaxInterval, and at once at Retry, after an action,
//	           or when the daemon goes. Attached, only the daemon's own events wake it, once their session is up: a
//	           daemon that ends before that is found by the same timed looks, and the start of its network
//	           by time as well
//	quiet      a look that only time brings is none of the person's, and leaves a keychain that the daemon's idle time closed
//	           as it is (§5.9). The first one, and one after a press or another sign-in, opens it
//	start      through this app's own ur (`ur app-daemon`, sidecar_daemon_host.go), which starts the person's installed
//	           unit where there is one and never a second daemon. At most StartMaxCount times in a row for a daemon that
//	           does not stay up; then Retry. An app in a macOS sandbox starts none itself: SidecarDaemonStarter
//	in the app with InApp the app's own process runs the daemon where none does, and no ur is started or looked for
//	           (sidecar_in_app.go). It is attached to over the socket like any other, so no page sees a difference
//	actions    Restart, Pair and Unlock (sidecar_daemon_unlock.go) run only while the snapshot names them, one at a time
//	first      whether anybody has started the network, for the page that offers to, and the pairing that ends a start this
//	           computer made (sidecar_daemon_network_start.go)
//	background the person's switch over what starts the daemon at their sign-in (sidecar_daemon_background.go)
//
// Reasons, actions and errors are ids. The token a pairing mints goes to the daemon alone and into no snapshot.

package sdk

import (
	"context"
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
	// The daemon's keys are locked. PassNeeded says whether it takes a pass to open them.
	SidecarDaemonReasonLocked = "locked"
	// The daemon does not hold this network.
	SidecarDaemonReasonNotPaired = "not_paired"
	// The daemon holds this network for another member of it: this computer's ur is that person's. No action goes with it.
	SidecarDaemonReasonOtherSignIn = "other_sign_in"
	// The daemon's keys for this network are lost, so it cannot be paired as it is.
	SidecarDaemonReasonKeystoreLost = "keystore_lost"
	// This computer was removed from the network.
	SidecarDaemonReasonRevoked = "revoked"
	// The daemon did not answer in time, or not as this app reads it.
	SidecarDaemonReasonFailed = "failed"
)

// SidecarDaemonSnapshot.Action: the one thing the person can do, "" for none. The app has a call for retry, restart, pair
// and unlock; the others it only says. Busy names restart, pair, unlock, unlock_dialog, start, background or other.
const (
	SidecarDaemonActionRetry     = "retry"
	SidecarDaemonActionSignIn    = "sign_in"
	SidecarDaemonActionInstall   = "install"
	SidecarDaemonActionUpdateUr  = "update_ur"
	SidecarDaemonActionUpdateApp = "update_app"
	SidecarDaemonActionRestart   = "restart"
	SidecarDaemonActionPair      = "pair"
	SidecarDaemonActionUnlock    = "unlock"
	// Busy alone: the app starts the daemon itself.
	SidecarDaemonActionStart = "start"
	// Busy alone: what somebody pressed runs on, and another person is signed in now. They read no more than that this
	// computer is busy.
	SidecarDaemonBusyOther = "other"
)

// SidecarDaemonSnapshot.ActionError.
const (
	// The network, or the daemon, refused the pairing.
	SidecarDaemonErrorPairRefused = "pair_refused"
	// The network has as many devices as its plan holds.
	SidecarDaemonErrorPairLimit = "pair_limit"
	// The network is a Team that isn't paid for yet. Pairing again works once the Team plan is bought.
	SidecarDaemonErrorPairTeamUnpaid = SidecarErrorTeamUnpaid
	// The network's server did not answer. Pairing again can mend it.
	SidecarDaemonErrorPairNoAnswer = SidecarErrorNoAnswer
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
	// The app runs the daemon in its own process where none runs, and starts no ur (sidecar_in_app.go). Only where this
	// build has the ur services in it, which Windows' and Linux's have; elsewhere it runs none.
	InApp bool `json:"in_app,omitempty"`
	// With InApp: the folder of what the app ships for its daemon, absolute: ur-engine, which runs local models, and
	// go-apps, which builds Go apps. Empty is the app's own program's. What is not there, this computer does without.
	HelperDirectory string `json:"helper_directory,omitempty"`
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
	// Why it is unavailable, or why a lost daemon is not back. Beside ready only locked: the idle lock stayed shut for what
	// the person asked for, and the Sidecar stays (sidecar_daemon_unlock.go).
	Reason string `json:"reason"`
	Action string `json:"action"`
	// With Reason revoked, or not_paired where our servers refuse this computer: it still keeps the network's storage. Show a row to Account >
	// Storage, whose page is OpenSignedOutStorageViewController's: the person can export it there, and nothing else.
	SignedOutStorage bool `json:"signed_out_storage"`
	// The action under way, "" for none.
	Busy string `json:"busy"`
	// Why the last action failed. Another action clears it.
	ActionError string `json:"action_error"`
	// With pair_limit: which limit, and what helps; nil where the network didn't say
	ActionLimit *SidecarLimitText `json:"action_limit"`
	// Another device of the person's is kept here beside the one in place and can come back: with its recovery code, with the
	// pass it had, and by their yes alone (OpenTakeBackViewController). In whatever State; as of the last look.
	TakeBackCode  bool `json:"take_back_code"`
	TakeBackPass  bool `json:"take_back_pass"`
	TakeBackOpens bool `json:"take_back_opens"`
	// Why none can come back now, whatever opens it: TAKE_BACK_SHARED, TAKE_BACK_MACHINES, TAKE_BACK_ADMITTED, or
	// TAKE_BACK_UNCHECKED where that can't be told. "" where nothing stands in the way.
	TakeBackRefusal string `json:"take_back_refusal"`
	// With Reason locked: which store holds ur's key, as ur status names it: key_file for a file of ur's own.
	KeyStore string `json:"key_store"`
	// With Reason locked: what keeps ur from that store, one of SidecarDaemonKeyStoreWait's, "" for nothing.
	KeyStoreWait string `json:"key_store_wait"`
	// With Reason locked: the key store could not open the keychain, and a pass would. The page asks for it, for Unlock.
	PassNeeded bool `json:"pass_needed"`
	// With PassNeeded: how many seconds no pass is taken, after too many wrong ones, as this snapshot was made. 0 for none.
	RetryAfterSeconds int64 `json:"retry_after_seconds"`
	// With a Sidecar: whether the person's network has been started, one of SidecarDaemonNetworkStart's, "" while the daemon
	// has not read it, as offline. A page offers to start it only at absent.
	NetworkStart string `json:"network_start"`
	// With a Sidecar: this computer isn't in the network yet, which is Sidecar.OpenWaitingViewController's page in place of
	// Burner, Bot and Storage, and who can let it in, one of SidecarWaitingBy's or SidecarWaitingRemoved, "" while that
	// isn't known. In the app's own services also while a restore from an export has begun here and isn't over:
	// SidecarWaitingRestore or SidecarWaitingRestoreWords, whose page is OpenStorageRestoreViewController's.
	Waiting   bool   `json:"waiting"`
	WaitingBy string `json:"waiting_by"`
	// With a Sidecar: ur hasn't read the network's log yet, as offline, so it can't tell either.
	LogUnread bool `json:"log_unread"`
	// Rises with every Sidecar handed out: controllers of the one before are to be opened again.
	Generation int64 `json:"generation"`
	// This build's release, and the daemon's as it last answered.
	AppVersion    string `json:"app_version"`
	DaemonVersion string `json:"daemon_version"`
	// The daemon is this app's own process, or would be, where none runs and while it starts: nothing of it goes on after
	// Quit, and no words of ur's fit. False for the person's own ur daemon.
	InApp bool `json:"in_app"`
	// "Keep running in the background": off, on or own_ur, "" for no such switch, as last read. SetBackground moves it, and
	// only while State is ready.
	Background string `json:"background"`
	// Why the last SetBackground did nothing. Another clears it.
	BackgroundError string `json:"background_error"`
	// The Reason that Support's form names to the URnetwork team: the one that keeps the person signed in now from
	// their sidecar, also while it starts again. "" with one, before the first is known, and while nobody is signed in.
	HelpReasonId string `json:"help_reason_id"`
	// With a Sidecar: what else on this computer keeps the account's sign-in where other programs read it, one row each in
	// every page's place for such news (sidecar_daemon_readable_sign_in.go). Empty for none; Retry looks again at once.
	ReadableSignIns *SidecarDaemonReadableSignInList `json:"readable_sign_ins"`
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
	// How long a sign-out waits for the services to say whose this computer is, with the start of the app's own.
	SignOutTimeout time.Duration
	// The bounds of the actions. A daemon reads that it is to restart within its WatchInterval, a minute.
	PairTimeout    time.Duration
	RestartTimeout time.Duration
	// Past the two minutes that the key store's own dialog waits for the person.
	UnlockTimeout time.Duration
	// The pairings that nobody pressed, after a network start, and the least time between two. Retry begins them again.
	ReturnMaxCount int
	ReturnInterval time.Duration
	// How often the daemon is asked again while a readable sign-in is shown, which nothing tells the end of.
	ReadableSignInInterval time.Duration
}

func defaultSidecarDaemonTuning() *sidecarDaemonTuning {
	return &sidecarDaemonTuning{
		LookMinInterval:    time.Second,
		LookMaxInterval:    30 * time.Second,
		LookTimeout:        15 * time.Second,
		IdentityTimeout:    30 * time.Second,
		StartTimeout:       time.Minute,
		StartMaxCount:      3,
		StartSettleTimeout: time.Minute,
		SignOutTimeout:     15 * time.Second,
		PairTimeout:        2 * time.Minute,
		RestartTimeout:     3 * time.Minute,
		UnlockTimeout:      2*time.Minute + 30*time.Second,
		ReturnMaxCount:     3,
		ReturnInterval:     time.Minute,

		ReadableSignInInterval: 5 * time.Minute,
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
	// The error id of a daemon's refusal to unlock.
	unlockErrorOf(err error) string
	// Whether this app may start a program that outlives it, which a sandboxed one may not.
	canStart() bool
	// The ur this app starts, "" for none, and a stamp that changes when its file does.
	findUr(urPath string) (path string, stamp string)
	// Runs ur with args and decodes its answer.
	runUr(ctx context.Context, path string, args []string) (*sidecarDaemonUrAnswer, error)
	// Whether this build has the ur services in it, whether this process runs its daemon now, and running it. urPath
	// answers the ur installed on this computer, "" for none.
	hasInApp() bool
	isInApp() bool
	startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error
	// Ends that daemon and one that starts, waits for it within ctx, and leaves the process able to start another.
	stopInApp(ctx context.Context) bool
	// Whether this computer has anything of networkId for instance, asked without a daemon.
	keepsNetwork(instance string, networkId sidecar.Id) (bool, error)
	// What this computer has of every network for instance, and the erase of networkIds by the person's yes, none for a
	// state that can't be read, both while no daemon has it: errSidecarLeftDataInUse else.
	left(instance string) (sidecar.SidecarStateLeft, error)
	eraseLeft(ctx context.Context, instance string, networkIds []sidecar.Id) error
}

// Who the app is signed in as, and the client this sign-in registered.
type sidecarDaemonIdentity struct {
	sidecarPerson
	clientId connect.Id
}

// The Sidecar handed out, and whose it is.
type sidecarDaemonAttached struct {
	owner     *Sidecar
	backend   *sidecarRemoteBackend
	identity  sidecarDaemonIdentity
	sidecarId *Id
	// The events long-poll has answered, or a look since found no daemon: before that a session that does not is not a
	// lost one. Under the SidecarDaemon's stateLock.
	carried bool
	// where a restore from an export stands, nil for a daemon that isn't the app's own, where the app restores none
	restore *sidecarAppRestoreWatch
}

// Whose pairing was refused as another member's, and the daemon's enrollment it was refused for: once that is gone, as
// after ur logout, a pairing is offered again.
type sidecarDaemonRefusedPairing struct {
	identity   sidecarDaemonIdentity
	enrollment sidecar.SidecarEnrollment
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
	// a daemon of this release said how it stands
	answered      bool
	reason        string
	action        string
	daemonVersion string
	// what opens the old devices that the daemon keeps
	takeBackCode  bool
	takeBackPass  bool
	takeBackOpens bool
	// and why they can't come back now
	takeBackRefusal string
	// attached, with an empty reason
	attached *sidecarDaemonAttached
	// with the reason revoked or not_paired: this computer still keeps the network's storage, which the Sidecar opens for the export alone
	signedOut *sidecarDaemonAttached
	// the background switch, nil where the daemon did not say
	background *string
	// the daemon answers and does not know its sidecar_id yet
	pending bool
	// a daemon was just started: look at once
	again bool
	// how a locked keychain stands
	lock sidecarDaemonLock
	// with attached: whether the network has been started, and whether this computer waits to be let in
	networkStart string
	waiting      bool
	waitingBy    string
	logUnread    bool
	// with attached: status' rows of readable sign-ins
	readableSignIns *SidecarDaemonReadableSignInList
}

// Whether no process has the daemon, as far as the look could tell.
func (self *sidecarDaemonLook) noneRuns() bool {
	return self.reason == SidecarDaemonReasonNoDaemon || self.reason == SidecarDaemonReasonStartFailed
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
	// what SignedOutStorage is about, beside no attached one. The app gets its page alone (OpenSignedOutStorageViewController)
	signedOut *sidecarDaemonAttached
	// whose HelpReasonId the snapshot has
	helpIdentity sidecarDaemonIdentity
	closed       bool
	// Retry was pressed since the last look: a daemon that would not stay up is started again
	retried bool
	// the person did something since a daemon last answered, opening the app among it: the next look is not quiet
	touched bool
	starter SidecarDaemonStarter
	// whose sign-out was answered (sidecar_daemon_sign_out.go): no services are started for them until they sign in again
	leaving sidecarPerson
	// how many sign-outs were answered. Unlike leaving it outlasts the sign-in, so a slow start still sees its own
	leaveCount int

	// the limit that the last pairing met, nil for none
	pairLimit *sidecar.QuotaRefusal
	// who pressed the action that Busy or ActionError tells of
	actionPerson sidecarPerson
	// the pairing refused because the daemon's sidecar is another member's
	refusedPairing *sidecarDaemonRefusedPairing

	// the loop's own
	startCount int
	startTime  time.Time
	// kept while that ur stays as it is: asked at every look, it would show starting each time
	refusedStart *sidecarDaemonRefusedStart
	pendingTime  time.Time
	// when a look last found the network being started on this computer
	networkStartTime time.Time
	otherVersion     string
	otherUrStamp     string
	otherUrAnswer    *sidecarDaemonUrAnswer
	// the pairings after a network start, and whose
	returnCount  int
	returnTime   time.Time
	returnPerson sidecarPerson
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
		touched:        true,
		snapshot: SidecarDaemonSnapshot{
			Version:    1,
			State:      SidecarDaemonStateStarting,
			AppVersion: host.version(),

			ReadableSignIns: NewSidecarDaemonReadableSignInList(),
		},
	}
}

func (self *SidecarDaemon) start() {
	setSidecarSignOutAsker(self, true)
	go connect.HandleError(self.publish)
	go connect.HandleError(self.followSignIn)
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
	person := self.person()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.attached == nil || self.attached.identity.sidecarPerson != person {
		return nil
	}
	return self.attached.owner
}

// Account > Storage on a computer that is out of the network and still keeps its storage (SignedOutStorage): the
// person exports it there, and the page has nothing else. nil where there is none, or for anybody else's sign-in.
func (self *SidecarDaemon) OpenSignedOutStorageViewController(api *Api) *SidecarStorageViewController {
	person := self.person()
	owner := func() *Sidecar {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.signedOut == nil || self.signedOut.identity.sidecarPerson != person {
			return nil
		}
		return self.signedOut.owner
	}()
	if owner == nil {
		return nil
	}
	return owner.OpenStorageViewController(api)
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
		self.retried, self.touched = true, true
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

// Whether ur itself is installed on this computer, beside an app that runs without it. The programs of this computer that
// use ur's own commands need it: git and jj with a repository's address, and Claude Code and Codex, whose settings name
// it. A page that offers those says so where this is false. A sandboxed app can't see it and always hears false. It looks
// at the disk, so not for each frame.
func (self *SidecarDaemon) UrInstalled() bool {
	if !self.host.canStart() {
		return false
	}
	path, _ := self.host.findUr("")
	return path != ""
}

// Restarts the daemon on the release that is installed, ending what it has open. Only while Action is restart.
func (self *SidecarDaemon) Restart() {
	self.act(SidecarDaemonActionRestart, self.tuning.RestartTimeout, func(ctx context.Context, _ sidecarPerson) string {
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
	self.act(SidecarDaemonActionPair, self.tuning.PairTimeout, self.pair)
}

// Sets the daemon up for person, who pressed Pair, if nobody else is signed in by now. The answer is an ActionError.
func (self *SidecarDaemon) pair(ctx context.Context, person sidecarPerson) string {
	identity, reason := self.identity()
	deviceJwt := self.clientJwt()
	if reason != "" || deviceJwt == "" {
		return SidecarDaemonErrorPairRefused
	}
	if device, ok := sidecarPersonOf(deviceJwt); !ok || device != person || identity.sidecarPerson != person {
		// another person's page would set the computer up for them
		return SidecarDaemonErrorPairRefused
	}
	owner, backend, err := self.open(identity)
	if err != nil {
		return SidecarDaemonErrorFailed
	}
	defer owner.Close()
	_, err = owner.pairWithDeviceJwt(ctx, backend, self.api, deviceJwt)
	if errors.Is(err, errSidecarRemotePairOtherMember) {
		// the next look says whose it is, which no second try changes
		enrollment, _ := owner.readEnrollment()
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.refusedPairing = &sidecarDaemonRefusedPairing{identity: identity, enrollment: enrollment}
		return ""
	}
	if limited := (*sidecarChildMintRefusal)(nil); errors.As(err, &limited) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.pairLimit = limited.limit
	}
	return sidecarDaemonPairErrorOf(err)
}

// Ends the hold and closes its Sidecar. The daemon runs on, but for one that a sign-out stops. Safe to call again.
func (self *SidecarDaemon) Close() {
	self.cancel()
	setSidecarSignOutAsker(self, false)
	attached, signedOut := func() (*sidecarDaemonAttached, *sidecarDaemonAttached) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		attached, signedOut := self.attached, self.signedOut
		self.attached, self.signedOut = nil, nil
		return attached, signedOut
	}()
	for _, held := range []*sidecarDaemonAttached{attached, signedOut} {
		if held != nil {
			held.owner.Close()
		}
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
	case errors.Is(err, errSidecarRemotePairTeamUnpaid):
		return SidecarDaemonErrorPairTeamUnpaid
	case errors.Is(err, errSidecarRemotePairNotReady):
		return SidecarDaemonErrorPairUnready
	case errors.Is(err, errSidecarRemotePairRefused), errors.Is(err, errSidecarRemoteChildMarks), errors.As(err, &refusal):
		return SidecarDaemonErrorPairRefused
	case errors.Is(err, errSidecarRemoteOffline), errors.Is(err, errSidecarRemoteClosed):
		return SidecarDaemonErrorDaemonLost
	case sidecarGotNoAnswer(err):
		return SidecarDaemonErrorPairNoAnswer
	}
	return SidecarDaemonErrorFailed
}

// Runs an action the snapshot names, alone, and looks again after it. f answers an error id.
func (self *SidecarDaemon) act(action string, timeout time.Duration, f func(ctx context.Context, person sidecarPerson) string) {
	self.actWhere(func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Action == action }, action, timeout, f)
}

// act where the snapshot is as asked instead. Answers whether the action began.
func (self *SidecarDaemon) actWhere(is func(snapshot *SidecarDaemonSnapshot) bool, action string, timeout time.Duration, f func(ctx context.Context, person sidecarPerson) string) bool {
	var person sidecarPerson
	begun := self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if !is(snapshot) || snapshot.Busy != "" {
			return false
		}
		person = self.person()
		self.actionPerson = person
		self.pairLimit = nil
		snapshot.Busy, snapshot.ActionError, snapshot.ActionLimit = action, "", nil
		return true
	})
	if !begun {
		return false
	}
	go func() {
		errorId, err := traceWithReturn(func() string {
			ctx, cancel := context.WithTimeout(self.ctx, timeout)
			defer cancel()
			return f(ctx, person)
		})
		if err != nil {
			errorId = SidecarDaemonErrorFailed
		}
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			if self.person() != person {
				// it ended on another person's page
				errorId = ""
			}
			snapshot.Busy, snapshot.ActionError, snapshot.ActionLimit = "", errorId, nil
			if errorId == SidecarDaemonErrorPairLimit {
				snapshot.ActionLimit = sidecarLimitTextOf(self.pairLimit, time.Now())
			}
			return true
		})
		self.touch()
		self.lookNow()
	}()
	return true
}

// The next look is the person's own.
func (self *SidecarDaemon) touch() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.touched = true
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

// Ends the hold as soon as the sign-in is no longer the person's it was attached for, before any look, and looks at once
// for whoever signed in.
func (self *SidecarDaemon) followSignIn() {
	last := self.person()
	for {
		changed := self.api.byJwtChanged()
		self.forgetOtherAction()
		if person := self.person(); person != last {
			// a renewed token alone is nobody's act
			last = person
			self.forgetLeaving(person)
			self.touch()
		}
		if self.detachOther() || self.GetSnapshot().State == SidecarDaemonStateUnavailable {
			self.lookNow()
		}
		select {
		case <-self.ctx.Done():
			return
		case <-changed:
		}
	}
}

// Ends a hold that is not the signed-in person's, that of a removed computer's storage among them. True if it ended one.
func (self *SidecarDaemon) detachOther() bool {
	person := self.person()
	ended := []*Sidecar{}
	self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if self.signedOut != nil && self.signedOut.identity.sidecarPerson != person {
			ended = append(ended, self.signedOut.owner)
			self.signedOut, snapshot.SignedOutStorage = nil, false
		}
		if self.attached != nil && self.attached.identity.sidecarPerson != person {
			ended = append(ended, self.attached.owner)
			self.attached = nil
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateStarting, "", ""
			snapshot.forget()
		}
		return 0 < len(ended)
	})
	for _, owner := range ended {
		owner.Close()
	}
	return 0 < len(ended)
}

// Leaves nobody but who pressed an action to read which one it is and what became of it. One that still runs goes on: cut
// off, it would leave open what the daemon did of it. The next person sees Busy until then, as other.
func (self *SidecarDaemon) forgetOtherAction() {
	self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if self.actionPerson == self.person() {
			return false
		}
		snapshot.ActionError, snapshot.ActionLimit = "", nil
		switch snapshot.Busy {
		case "", SidecarDaemonActionStart:
			// nobody pressed anything
		default:
			snapshot.Busy = SidecarDaemonBusyOther
		}
		return true
	})
}

// Drops what the daemon said of the person whose it is.
func (self *SidecarDaemonSnapshot) forget() {
	self.Background, self.BackgroundError, self.ActionError, self.NetworkStart = SidecarDaemonBackgroundNone, "", "", ""
	self.ActionLimit = nil
	self.Waiting, self.WaitingBy, self.LogUnread = false, "", false
	self.showReadableSignIns(NewSidecarDaemonReadableSignInList())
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
			previous = ""
			lost, tells := self.lost()
			switch {
			case lost:
				// the daemon is back, and the Sidecar's own sessions are about to be
				wait = 0
			case tells:
				wait = 0
				limit := self.followNetworkStart(look)
				if retryAfter := time.Duration(look.lock.retryAfterSeconds) * time.Second; 0 < retryAfter && (limit <= 0 || retryAfter < limit) {
					// as below, for keys that the idle time locked
					limit = retryAfter
				}
				if again := self.tuning.ReadableSignInInterval; 0 < look.readableSignIns.Len() && (limit <= 0 || again < limit) {
					limit = again
				}
				self.rest(limit)
				continue
			default:
				// nothing would tell of the daemon's end yet
				wait = min(max(2*wait, self.tuning.LookMinInterval), self.tuning.LookMaxInterval)
			}
		} else if look.pending || look.reason != previous || wait == 0 {
			previous, wait = look.reason, self.tuning.LookMinInterval
		} else {
			wait = min(2*wait, self.tuning.LookMaxInterval)
		}
		next := max(wait, self.tuning.LookMinInterval)
		if retryAfter := time.Duration(look.lock.retryAfterSeconds) * time.Second; 0 < retryAfter {
			// the page's button comes back when a pass is taken again
			next = min(next, retryAfter)
		}
		timer := time.NewTimer(next)
		select {
		case <-self.ctx.Done():
		case <-self.wake:
			wait = 0
		case <-timer.C:
		}
		timer.Stop()
	}
}

// Waits for a wake, and no longer than limit where there is one.
func (self *SidecarDaemon) rest(limit time.Duration) {
	var later <-chan time.Time
	if 0 < limit {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		later = timer.C
	}
	select {
	case <-self.ctx.Done():
	case <-self.wake:
	case <-later:
	}
}

// Whether an attached Sidecar waits for its daemon, and whether its events session, which tells of the daemon's end, has
// come up since it attached.
func (self *SidecarDaemon) lost() (lost bool, tells bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.attached == nil {
		return false, true
	}
	lost = self.attached.state() == SidecarDaemonStateReconnecting
	return lost, self.attached.carried
}

// The signed-in person and their client, or why there is none.
func (self *SidecarDaemon) identity() (sidecarDaemonIdentity, string) {
	jwt := self.api.GetByJwt()
	if _, ok := credentialNetworkId(jwt); !ok {
		return sidecarDaemonIdentity{}, SidecarDaemonReasonSignedOut
	}
	person, ok := sidecarPersonOf(jwt)
	if !ok {
		return sidecarDaemonIdentity{}, SidecarDaemonReasonFailed
	}
	clientId, ok := desktopClientId(jwt, self.localState)
	if !ok {
		return sidecarDaemonIdentity{}, SidecarDaemonReasonNoDevice
	}
	return sidecarDaemonIdentity{sidecarPerson: person, clientId: clientId}, ""
}

// Who is signed in, the zero person where nobody is.
func (self *SidecarDaemon) person() sidecarPerson {
	person, _ := sidecarPersonOf(self.api.GetByJwt())
	return person
}

// The token of the client desktopClientId names, which identity checked is of the same person.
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
	return self.openIn(self.ctx, identity)
}

// open, for a Sidecar that ends with ctx.
func (self *SidecarDaemon) openIn(ctx context.Context, identity sidecarDaemonIdentity) (*Sidecar, *sidecarRemoteBackend, error) {
	settings := DefaultSidecarSettings()
	settings.Instance = self.instance()
	settings.DaemonSocketDir = self.settings.DaemonSocketDir
	owner, err := newSidecarRemote(ctx, self.presenceSigner, settings, &sidecarRemoteOptions{
		menuNetworkId: newId(identity.networkId),
		dial:          self.dial,
		memberOf: func() sidecar.Id {
			memberId, _ := credentialMemberId(self.api.GetByJwt())
			return sidecar.Id(memberId)
		},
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
	leaveCount := self.leavesNow()
	identity, reason := self.identity()
	if reason != "" {
		action := ""
		switch reason {
		case SidecarDaemonReasonSignedOut:
			action = SidecarDaemonActionSignIn
		case SidecarDaemonReasonFailed:
			action = SidecarDaemonActionRetry
		}
		return &sidecarDaemonLook{reason: reason, action: action}
	}
	if self.isLeaving(identity.sidecarPerson) {
		// the app is about to sign them out
		return &sidecarDaemonLook{reason: SidecarDaemonReasonSignedOut, action: SidecarDaemonActionSignIn}
	}
	retried, touched := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		retried, touched := self.retried, self.touched
		self.retried, self.touched = false, false
		return retried, touched
	}()
	if retried {
		self.startCount, self.returnCount = 0, 0
		self.otherUrAnswer, self.refusedStart = nil, nil
	}
	look := self.lookAt(identity, touched)
	if touched && !look.answered {
		self.touch()
	}
	if look.reason != SidecarDaemonReasonNoDaemon {
		// a daemon that ran meanwhile may have changed what the next start is told
		self.refusedStart = nil
	}
	switch look.reason {
	case SidecarDaemonReasonNoDaemon:
		return self.startUr(identity, leaveCount, look)
	case SidecarDaemonReasonOtherVersion:
		look.action = self.otherVersionAction(look.daemonVersion)
	}
	return look
}

// What the daemon at the socket is to identity: a quiet look unless the person touched something.
func (self *SidecarDaemon) lookAt(identity sidecarDaemonIdentity, touched bool) *sidecarDaemonLook {
	ctx, cancel := context.WithTimeout(self.ctx, self.tuning.LookTimeout)
	defer cancel()
	if !touched {
		ctx = sidecarQuiet(ctx)
	}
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
	if look.attached == nil && look.signedOut == nil {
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
	look := &sidecarDaemonLook{answered: true, daemonVersion: status.Version}
	if row := status.networkOf(newId(identity.networkId).String()); row != nil {
		for _, device := range row.KeptDevices {
			look.takeBackCode = look.takeBackCode || device.CodeOpens
			look.takeBackPass = look.takeBackPass || device.PassOpens
			look.takeBackOpens = look.takeBackOpens || device.Opens
		}
		look.takeBackRefusal = sidecarDaemonTakeBackRefusal(row.TakeBackState)
	}
	look.reason, look.action = sidecarDaemonStatusReason(backend, status, newId(identity.networkId))
	if look.reason == SidecarDaemonReasonNoSidecar {
		return look
	}
	enrollment, read := owner.readEnrollmentIn(ctx)
	owned := identity.owns(&enrollment)
	networkStart := sidecarDaemonNetworkStartOf(status, newId(identity.networkId))
	if sidecarDaemonStartsNetwork(networkStart) {
		self.networkStartTime = self.now()
	}
	keepsSignedOut := func() {
		if sidecarId := backend.sidecarId(); owned && sidecarId != nil && self.keepsSignedOutStorage(ctx, backend, identity) {
			look.signedOut = &sidecarDaemonAttached{owner: owner, backend: backend, identity: identity, sidecarId: sidecarId}
		}
	}
	switch {
	case identity.other(&enrollment):
		// whatever its state, that is the other person's to know, and the old devices it keeps are theirs
		look.reason, look.action = SidecarDaemonReasonOtherSignIn, ""
		look.takeBackCode, look.takeBackPass, look.takeBackOpens, look.takeBackRefusal = false, false, false, ""
		return look
	case look.reason == SidecarDaemonReasonLocked:
		// one that names nobody while it is locked waits to be opened
		look.lock = sidecarDaemonLockOf(status)
		return look
	case (look.reason == SidecarDaemonReasonNotPaired || look.reason == SidecarDaemonReasonRevoked) && (owned || !enrollment.Enrolled) &&
		self.startReplacesClient(networkStart):
		// where the server refuses the old client before the new one runs, the daemon has no enrollment for that moment
		look.reason, look.action, look.pending = "", "", true
		return look
	case look.reason == SidecarDaemonReasonRevoked:
		keepsSignedOut()
		return look
	case look.reason == SidecarDaemonReasonKeystoreLost:
		return look
	case look.reason == SidecarDaemonReasonNotPaired && (owned || !enrollment.Enrolled && (read || !sidecarDaemonHosts(backend, status, identity))):
		if self.pairingRefused(identity, enrollment) {
			look.reason, look.action = SidecarDaemonReasonOtherSignIn, ""
			return look
		}
		keepsSignedOut()
		return look
	case !owned || backend.sidecarId() == nil:
		// it does not say whose it is, or not yet
		look.reason, look.action = "", ""
		return self.pendingLook(look)
	}
	self.pendingTime = time.Time{}
	if current, _ := self.identity(); current != identity {
		// signed out, or in as someone else, meanwhile
		look.reason, look.action = SidecarDaemonReasonFailed, SidecarDaemonActionRetry
		return look
	}
	look.background = self.lookBackground(ctx, backend)
	look.networkStart = networkStart
	if row := status.networkOf(newId(identity.networkId).String()); row != nil {
		look.waiting, look.waitingBy = row.waitsToBeLetIn()
		look.logUnread = row.LogUnread
	}
	look.readableSignIns = sidecarDaemonReadableSignInsOf(status.CredentialStores)
	look.attached = &sidecarDaemonAttached{owner: owner, backend: backend, identity: identity, sidecarId: backend.sidecarId()}
	if row, _ := backend.statusOf(status, newId(identity.networkId)); row.idleLocked && (backend.idleShutNow() != nil || self.attachedShut()) {
		look.lock = sidecarDaemonLockOf(status)
	}
	return look
}

// Whether the daemon's device, which is out of the network, still keeps its storage. Where the daemon doesn't say, it
// is as the look before found it, so an export goes on.
func (self *SidecarDaemon) keepsSignedOutStorage(ctx context.Context, backend *sidecarRemoteBackend, identity sidecarDaemonIdentity) bool {
	if status, err := (&sidecarStorageRemoteBackend{remote: backend}).status(ctx); err == nil && status != nil {
		return status.Apart == SidecarStorageApartSignedOut
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.signedOut != nil && self.signedOut.identity.sidecarPerson == identity.sidecarPerson
}

// Whether the daemon refused identity's pairing as another member's and still holds what it refused it for.
func (self *SidecarDaemon) pairingRefused(identity sidecarDaemonIdentity, enrollment sidecar.SidecarEnrollment) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.refusedPairing == nil {
		return false
	}
	if *self.refusedPairing != (sidecarDaemonRefusedPairing{identity: identity, enrollment: enrollment}) {
		self.refusedPairing = nil
		return false
	}
	return true
}

// A daemon that hosts the network and does not know its identity yet, as while it starts: looked at again soon, and a
// failure past IdentityTimeout.
func (self *SidecarDaemon) pendingLook(look *sidecarDaemonLook) *sidecarDaemonLook {
	if self.awaitsIdentity() {
		look.pending = true
		return look
	}
	look.reason, look.action = SidecarDaemonReasonFailed, SidecarDaemonActionRetry
	return look
}

// Whether the daemon has had less than IdentityTimeout since the first look that found no identity of its own there.
func (self *SidecarDaemon) awaitsIdentity() bool {
	now := self.now()
	if self.pendingTime.IsZero() {
		self.pendingTime = now
	}
	return now.Sub(self.pendingTime) < self.tuning.IdentityTimeout
}

// Whether the daemon this holds reads as not paired only because its network starts: the client that starts it takes the
// place of the daemon's own, and a client of this app that one's place afterwards (followNetworkStart). The page that
// started it still has to bind the person's code, so its Sidecar stays, for IdentityTimeout at most. The daemon tells the
// start's end as it takes the last pairing, and the server refuses the client before it only then: so also for as long
// after a look that found the start.
func (self *SidecarDaemon) startReplacesClient(networkStart string) bool {
	if self.GetSidecar() == nil {
		return false
	}
	started := !self.networkStartTime.IsZero() && self.now().Sub(self.networkStartTime) < self.tuning.IdentityTimeout
	if !started && !sidecarDaemonStartsNetwork(networkStart) && !sidecarDaemonStartsNetwork(self.GetSnapshot().NetworkStart) {
		return false
	}
	return self.awaitsIdentity()
}

// Whether the daemon's status lists a sidecar of identity's network.
func sidecarDaemonHosts(backend *sidecarRemoteBackend, status *sidecarControlStatus, identity sidecarDaemonIdentity) bool {
	_, hosted := backend.statusOf(status, newId(identity.networkId))
	return hosted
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

// Starts a daemon through this app's ur where the app starts one, or says why none runs. leaveCount is the look's: a
// sign-out answered since then starts nothing, and stops what started meanwhile.
func (self *SidecarDaemon) startUr(identity sidecarDaemonIdentity, leaveCount int, look *sidecarDaemonLook) *sidecarDaemonLook {
	run := func(ctx context.Context) (*sidecarDaemonUrAnswer, error) {
		return self.startThroughApp(ctx, identity)
	}
	path, stamp := "", ""
	if self.settings.InApp {
		if !self.host.hasInApp() {
			look.reason, look.action = SidecarDaemonReasonUnsupported, ""
			return look
		}
		run = func(ctx context.Context) (*sidecarDaemonUrAnswer, error) {
			answer, err := self.startInApp(ctx)
			if leaveCount != self.leavesNow() {
				// their sign-out was answered while it started, and they may be signed out by now
				self.stopInApp()
			}
			return answer, err
		}
	} else if self.host.canStart() {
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
	if leaveCount != self.leavesNow() {
		// the services stopped because they sign out, and this look found them gone
		look.reason, look.action = SidecarDaemonReasonSignedOut, SidecarDaemonActionSignIn
		return look
	}
	self.startCount++
	self.startTime = now
	busy := self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if snapshot.Busy != "" {
			return false
		}
		snapshot.Busy = SidecarDaemonActionStart
		snapshot.InApp = self.settings.InApp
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

// Has this process run the daemon, and answers as `ur app-daemon start` does. One that another process started meanwhile
// is looked at like any other.
func (self *SidecarDaemon) startInApp(ctx context.Context) (*sidecarDaemonUrAnswer, error) {
	err := self.host.startInApp(ctx, self.instance(), self.settings.HelperDirectory, func() string {
		path, _ := self.host.findUr("")
		return path
	})
	var newer *sidecar.InAppDaemonNewerState
	switch {
	case errors.As(err, &newer):
		return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultNewerState, UrVersion: self.host.version(), DaemonVersion: newer.Version}, nil
	case err != nil && !errors.Is(err, sidecar.ErrInAppDaemonOther):
		return nil, err
	}
	return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning, UrVersion: self.host.version()}, nil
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
	if !self.settings.InApp && self.host.canStart() {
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
	case self.identity.sidecarPerson != identity.sidecarPerson:
		return false
	case look.attached != nil:
		return look.attached.identity.sidecarPerson == identity.sidecarPerson && sidecarControlSameId(self.sidecarId, look.attached.sidecarId)
	case look.again, look.pending:
		return true
	}
	return sidecarDaemonMayReturn(look.reason)
}

// The removed computer's storage after look, for identity, and the Sidecar that is no longer needed for it. The one before
// goes on where it is the same device's, or where the daemon may be back with it, so an export goes on. Under the
// SidecarDaemon's stateLock.
func (self *SidecarDaemon) takeSignedOutWithLock(identity sidecarDaemonIdentity, look *sidecarDaemonLook) (ended *Sidecar) {
	held, found := self.signedOut, look.signedOut
	stays := held != nil && held.identity.sidecarPerson == identity.sidecarPerson && self.attached == nil
	if found != nil {
		stays = stays && sidecarControlSameId(held.sidecarId, found.sidecarId)
	} else {
		stays = stays && (look.again || look.pending || sidecarDaemonMayReturn(look.reason))
	}
	if stays {
		if found != nil {
			ended = found.owner
		}
		return ended
	}
	self.signedOut = found
	if held != nil {
		ended = held.owner
	}
	return ended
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
	var ended, signedOutEnded *Sidecar
	if look.signedOut != nil {
		// nothing takes it once this is closed
		signedOutEnded = look.signedOut.owner
	}
	taken := false
	self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if look.daemonVersion != "" {
			snapshot.DaemonVersion = look.daemonVersion
		}
		snapshot.InApp = self.settings.InApp && (self.host.isInApp() || look.noneRuns())
		snapshot.TakeBackCode, snapshot.TakeBackPass, snapshot.TakeBackOpens = look.takeBackCode, look.takeBackPass, look.takeBackOpens
		snapshot.TakeBackRefusal = look.takeBackRefusal
		if look.background != nil && snapshot.Busy != SidecarDaemonActionBackground {
			// one that crossed a change is read again: SetBackground looks once more after it
			snapshot.Background = *look.background
		}
		look.lock.show(snapshot)
		if self.attached != nil && !self.attached.stays(identity, look) {
			ended = self.attached.owner
			self.attached = nil
		}
		switch {
		case self.attached != nil:
			if look.attached == nil && !look.again && !look.pending {
				// the daemon ended before its events session came up
				self.attached.carried = true
			}
			snapshot.State, snapshot.Reason, snapshot.Action = self.attached.state(), "", ""
			if snapshot.State == SidecarDaemonStateReconnecting {
				snapshot.Reason, snapshot.Action = look.reason, look.action
			}
			self.attached.showShut(snapshot)
		case look.attached != nil:
			self.attached = look.attached
			taken = true
			if self.host.isInApp() {
				owner := look.attached.owner
				self.attached.restore = newSidecarAppRestoreWatchOf(
					owner.ctx, newSidecarStorageRestoreDaemonSource(owner, look.attached.backend, self.host.isInApp), self.lookNow)
			}
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateReady, "", ""
			self.attached.showShut(snapshot)
			snapshot.Generation++
		case look.pending, look.again:
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateStarting, "", ""
		default:
			snapshot.State, snapshot.Reason, snapshot.Action = SidecarDaemonStateUnavailable, look.reason, look.action
			switch look.reason {
			case SidecarDaemonReasonOtherSignIn, SidecarDaemonReasonSignedOut:
				snapshot.forget()
			}
		}
		switch {
		case self.attached == nil:
			snapshot.NetworkStart, snapshot.Waiting, snapshot.WaitingBy, snapshot.LogUnread = "", false, "", false
			snapshot.showReadableSignIns(NewSidecarDaemonReadableSignInList())
		case look.attached != nil:
			snapshot.NetworkStart, snapshot.LogUnread = look.networkStart, look.logUnread
			snapshot.Waiting, snapshot.WaitingBy = look.waiting, look.waitingBy
			snapshot.showReadableSignIns(look.readableSignIns)
			if waitId := self.attached.restore.waitId(); waitId != "" {
				snapshot.Waiting, snapshot.WaitingBy = true, waitId
			}
		}
		signedOutEnded = self.takeSignedOutWithLock(identity, look)
		snapshot.SignedOutStorage = self.signedOut != nil
		snapshot.HelpReasonId = self.helpReasonWithLock(identity, snapshot)
		return true
	})
	if ended != nil {
		ended.Close()
	}
	if signedOutEnded != nil {
		signedOutEnded.Close()
	}
	if look.signedOut != nil {
		// a sign-in that changed since identity was read, as below
		if self.detachOther() {
			self.lookNow()
		}
	}
	if taken && self.asksItsUr() {
		self.localState.setSidecarLeft(true)
	}
	switch {
	case look.attached == nil:
	case taken:
		self.follow(look.attached)
		// a sign-in that changed since identity was read told followSignIn before there was a hold to end
		if self.detachOther() {
			self.lookNow()
		}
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
			attached.showShut(snapshot)
			return true
		})
		// gone: look for it. back: the loop stops its timed looks
		self.lookNow()
	}
	attached.owner.AddEventListener(&sidecarDaemonWatch{state: self.stateTold, networkStart: self.lookNow})
	attached.owner.followRemote(attached.backend)
	go connect.HandleError(func() { self.followShut(attached) })
	if attached.restore != nil {
		// it ends with the owner
		attached.restore.start()
	}
}

// Looks at a state in which the daemon no longer serves this sign-in, and at every one until the network is started.
func (self *SidecarDaemon) stateTold(state string) {
	switch state {
	case sidecarRemoteStateLocked, sidecarRemoteStateUnenrolled, sidecarRemoteStateRevoked:
		self.lookNow()
		return
	}
	if self.GetSnapshot().NetworkStart != SidecarDaemonNetworkStartStarted {
		self.lookNow()
	}
}

// Hands on each state that the daemon tells, and that its network's start or this computer's place in it moved, or that
// it found a readable sign-in beside it.
type sidecarDaemonWatch struct {
	state        func(state string)
	networkStart func()
}

func (self *sidecarDaemonWatch) SidecarEventReceived(event *SidecarEvent) {
	switch {
	case event == nil:
	case event.Kind == sidecarControlEventKindState:
		self.state(event.State)
	case event.Kind == sidecarControlEventKindNetworkStart, event.Kind == string(sidecar.SidecarEventWaiting),
		event.Kind == string(sidecar.SidecarEventCredentialStore):
		self.networkStart()
	}
}
