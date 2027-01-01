//go:build !ios_extension && !js && !sidecar_http

// SidecarDesktopHost: a desktop app's one host of its Sidecar for as long as the app runs (DESIGN.md §18.4), what
// SidecarAppHost is for the phones and the Mac's own app. Windows' and Linux's apps use it, and a Mac's app over ur. The app
// passes in what only it knows, in any order and from any thread, and each call returns at once; it draws GetSnapshot, and
// signs its person out when the snapshot says so. It decides nothing else about the Sidecar.
//
//	space     SetNetworkSpace. The host follows its sign-in, opens its shell (GetShell) and, while the shell is open for
//	          somebody signed in, the hold on ur's daemon (SidecarDaemon). Another space, a sign-out and a shell that closes
//	          end the hold at once
//	Sidecar   GetSidecar(SessionId). As it comes it is told the person's language, the opener of sign-in pages, the device
//	          that forwards and the foreground, before any page has it; the shell reads its badges from it. It has another
//	          SessionId once its enrollment is another one: what was opened before is to be opened again
//	stands    StateId and ReasonId in one rule for every desktop: what keeps the app from ur first, then the Sidecar's own
//	          state, then where this computer stands in its network
//	return    SetForeground(true) asks the server again whether the network has the sidecar and, where there is no Sidecar,
//	          looks again. A Team that wasn't paid for is tried again then, once in UnpaidTeamRest: each try makes a client
//	          for this computer and removes it again. It is also tried once as soon as the Team's plan page reads that the
//	          plan is on, since a payment may land after the person came back
//	unpaired  once ur says that this computer isn't paired, the server is asked whether the sign-in stands, once until ur says
//	          something else or the person comes back: where another device ended it, nothing else might ask for long
//	deleted   the end of an account or a Team, confirmed here or elsewhere: sidecar_desktop_host_deleted.go
//	sign-out  what ends a sign-in, in one place: sidecar_desktop_host_sign_out.go
//	account   which pages ask for the account's own sign-in, which such an app keeps for the session alone:
//	          sidecar_account_sign_in_pages.go

package sdk

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// How a desktop app starts its host.
type SidecarDesktopHostSettings struct {
	// how it reaches ur's daemon, nil for one in the app's own process
	Daemon *SidecarDaemonSettings `json:"daemon,omitempty"`
	// SidecarShellViewController.SetBuild's
	DeveloperSwitchAllowed bool `json:"developer_switch_allowed,omitempty"`
}

// The defaults: the services run in the app's own process.
func DefaultSidecarDesktopHostSettings() *SidecarDesktopHostSettings {
	daemon := DefaultSidecarDaemonSettings()
	daemon.InApp = true
	return &SidecarDesktopHostSettings{Daemon: daemon}
}

// Told that the snapshot changed, on a Go thread, bursts told once.
type SidecarDesktopHostListener interface {
	DesktopHostChanged()
}

// Where the host stands. Immutable.
type SidecarDesktopHostSnapshot struct {
	Version int64 `json:"version"`
	// somebody is signed in: their network, and who they are in it
	SignedIn  bool   `json:"signed_in"`
	NetworkId string `json:"network_id"`
	MemberId  string `json:"member_id"`
	// the shell is open for them (GetShell)
	Open bool `json:"open"`
	// where the Sidecar stands: a SidecarAppHost* state, as on a phone, and why. The reasons of SidecarAppHostUnavailable are
	// SidecarDaemonReason*'s, those of the others the core's
	StateId  string `json:"state_id"`
	ReasonId string `json:"reason_id"`
	// what helps, what is being done about it, and why that failed: Daemon's Action, Busy and ActionError
	ActionId      string `json:"action_id"`
	BusyId        string `json:"busy_id"`
	ActionErrorId string `json:"action_error_id"`
	// the hold on ur's daemon with all it says, nil while none is open
	Daemon *SidecarDaemonSnapshot `json:"daemon"`
	// names the Sidecar for GetSidecar; another one has another number, and the pages on the one before close. 0 for none
	SessionId int64 `json:"session_id"`
	// the account's own sign-in isn't here: a page for which SidecarPageAsksAccountSignIn is true asks for it in its place
	NeedsAccountSignIn bool `json:"needs_account_sign_in"`
	// the server ended the account's own sign-in and this computer stays signed in: a SidecarAccountNotice* value, until
	// DismissAccountNotice or the next sign-in. "" for nothing to say
	AccountNoticeId string `json:"account_notice_id"`
	// this computer is being cleared of a network that the person just had deleted. The sign-out follows by itself
	Erasing bool `json:"erasing"`
	// the network that they had deleted here, for what the app itself keeps by network, until the next sign-in; "" for none
	DeletedNetworkId string `json:"deleted_network_id"`
	// the app signs its person out now, without a question, and calls SignedOut: 0 for no
	SignOutId int64 `json:"sign_out_id"`
	// what the sign-in page says of the last sign-out, a SidecarSignOutNotice* value, and the name that goes with it, until
	// the next sign-in or NoticeSeen
	SignOutNoticeId   string `json:"sign_out_notice_id"`
	SignOutNoticeName string `json:"sign_out_notice_name"`
}

// The tunables of a SidecarDesktopHost.
type sidecarDesktopHostTuning struct {
	// the least time between two tries of a Team that wasn't paid for
	UnpaidTeamRest time.Duration
	// how long the sign-out after a deletion waits for the erase. ur answers sooner, also for one that isn't over
	EraseTimeout time.Duration
	// how long until an erase that nobody could be asked for is tried again, twice as long each time, up to RetryMaxWait
	RetryWait    time.Duration
	RetryMaxWait time.Duration
	// how often, and for how long, an erase that ur goes on with by itself is looked at
	PendingLook time.Duration
	PendingWait time.Duration
}

func defaultSidecarDesktopHostTuning() *sidecarDesktopHostTuning {
	return &sidecarDesktopHostTuning{
		UnpaidTeamRest: time.Minute, EraseTimeout: sidecarDeletedNetworkEraseTimeout,
		RetryWait: sidecarDeletionRetryWait, RetryMaxWait: sidecarDeletionRetryMaxWait,
		PendingLook: 5 * time.Second, PendingWait: 10 * time.Minute,
	}
}

// What the host asks of the sdk: a test's is a script.
type sidecarDesktopPlatform interface {
	// a hold that has not begun
	newDaemon(api *Api, localState *LocalState) *SidecarDaemon
	newShell(api *Api) *SidecarShellViewController
	setPromptWindow(handle int64)
	now() time.Time
}

// One sign-in of the app: a person in a network, and the client that this sign-in registered.
type sidecarDesktopSignIn struct {
	sidecarDaemonIdentity
	// as it was read: a secret, which goes into no log, error or file
	byJwt string
	// the network's name as the sign-in has it, and whether it is a Team's member's
	networkName string
	team        bool
}

// Whether both are the same sign-in. One that has registered no client on this computer yet is the one that does later.
func (self *sidecarDesktopSignIn) same(other *sidecarDesktopSignIn) bool {
	if self == nil || other == nil || self.sidecarPerson != other.sidecarPerson {
		return false
	}
	return self.clientId == other.clientId || self.clientId == (connect.Id{}) || other.clientId == (connect.Id{})
}

// See the file's comment. Safe for concurrent use. What each call changes is done in order on one goroutine, which lasts as
// long as there is any.
type SidecarDesktopHost struct {
	ctx       context.Context
	cancel    context.CancelFunc
	settings  SidecarDesktopHostSettings
	tuning    *sidecarDesktopHostTuning
	platform  sidecarDesktopPlatform
	listeners *connect.CallbackList[SidecarDesktopHostListener]

	stepLock sync.Mutex
	steps    []func()
	stepping bool

	stateLock sync.Mutex
	snapshot  *SidecarDesktopHostSnapshot
	// what GetShell, GetSidecar and GetDaemon hand out
	shell     *SidecarShellViewController
	daemon    *SidecarDaemon
	sessionId int64
	closed    bool

	// all below is the goroutine's own

	api        *Api
	localState *LocalState
	spaceSubs  []Sub
	spaceEnd   context.CancelFunc
	// a hold that never begins, for what is asked while nobody is signed in: the deleted networks and what is left here
	quiet *SidecarDaemon

	// who is signed in, nil for nobody, and the last one who was
	signIn     *sidecarDesktopSignIn
	lastSignIn *sidecarDesktopSignIn
	// the app has signed this one out, or is about to: closed until another sign-in
	left *sidecarDesktopSignIn

	daemonSub    Sub
	daemonSaid   *SidecarDaemonSnapshot
	owner        *Sidecar
	ownerSub     Sub
	sessionCount int64
	// the enrollment that what is open of the session stands on, zero for none yet
	enrollment sidecarViewEnrollment

	device       Device
	foreground   bool
	window       int64
	locale       string
	opener       SidecarPageOpener
	unpaidTeamAt time.Time
	teamPlan     sidecarDesktopTeamPlan
	// the server was asked whether the sign-in stands, since ur said that this computer isn't paired
	signInAsked bool

	signOut      sidecarDesktopSignOut
	signOutCount int64
	// deletions of this app whose answer was lost, and the holds on the sign-in of those that were answered
	unknownDeletions []*sidecarDesktopUnknownDeletion
	releases         []func()
	deletions        sidecarDesktopDeletions
}

// The host of this app's Sidecar, which holds nothing until SetNetworkSpace. nil settings are the defaults.
// presenceSigner is the app's presence key, nil for none. Never nil.
func NewSidecarDesktopHost(settings *SidecarDesktopHostSettings, presenceSigner SidecarPresenceSigner) *SidecarDesktopHost {
	if settings == nil {
		settings = DefaultSidecarDesktopHostSettings()
	}
	return newSidecarDesktopHost(settings, defaultSidecarDesktopHostTuning(), &sidecarDesktopSdk{settings: *settings, signer: presenceSigner})
}

func newSidecarDesktopHost(settings *SidecarDesktopHostSettings, tuning *sidecarDesktopHostTuning, platform sidecarDesktopPlatform) *SidecarDesktopHost {
	ctx, cancel := context.WithCancel(context.Background())
	return &SidecarDesktopHost{
		ctx: ctx, cancel: cancel, settings: *settings, tuning: tuning, platform: platform,
		listeners: connect.NewCallbackList[SidecarDesktopHostListener](),
		snapshot:  &SidecarDesktopHostSnapshot{Version: 1, StateId: SidecarAppHostNotSignedIn},
		deletions: newSidecarDesktopDeletions(),
	}
}

type sidecarDesktopSdk struct {
	settings SidecarDesktopHostSettings
	signer   SidecarPresenceSigner
}

// See sidecarDesktopPlatform.
func (self *sidecarDesktopSdk) newDaemon(api *Api, localState *LocalState) *SidecarDaemon {
	settings := self.settings.Daemon
	if settings == nil {
		settings = DefaultSidecarDesktopHostSettings().Daemon
	}
	return newSidecarDaemon(api, localState, self.signer, settings, defaultSidecarDaemonTuning(), newSidecarDaemonHost(), nil)
}

// See sidecarDesktopPlatform.
func (self *sidecarDesktopSdk) newShell(api *Api) *SidecarShellViewController {
	return api.OpenSidecarShellViewController()
}

// See sidecarDesktopPlatform.
func (self *sidecarDesktopSdk) setPromptWindow(handle int64) { SetSidecarInAppPromptWindow(handle) }

// See sidecarDesktopPlatform.
func (self *sidecarDesktopSdk) now() time.Time { return time.Now() }

// --- what the app draws ---

// Calls listener after each change of the snapshot, until the answer closes.
func (self *SidecarDesktopHost) AddListener(listener SidecarDesktopHostListener) Sub {
	if listener == nil {
		return newSub(func() {})
	}
	id := self.listeners.Add(listener)
	return newSub(func() { self.listeners.Remove(id) })
}

// Where the host stands now. Never nil.
func (self *SidecarDesktopHost) GetSnapshot() *SidecarDesktopHostSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshot
}

// The Sidecar that sessionId names, nil once another one is there, or none, and at once when its person has left. The host's
// daemon closes it: the app does not.
func (self *SidecarDesktopHost) GetSidecar(sessionId int64) *Sidecar {
	daemon := func() *SidecarDaemon {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || sessionId == 0 || sessionId != self.sessionId {
			return nil
		}
		return self.daemon
	}()
	if daemon == nil {
		return nil
	}
	return daemon.GetSidecar()
}

// The shell of the space in use, for its tabs, badges, rows and links, nil before SetNetworkSpace. The host starts it, tells
// it the foreground and the Sidecar, and closes it with the space.
func (self *SidecarDesktopHost) GetShell() *SidecarShellViewController {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.shell
}

// The hold on ur's daemon, for the pages that open without a Sidecar: its lost keys, a device that comes back, the switch over
// the background. nil while none is open. The app calls its acts, and neither opens nor closes one.
func (self *SidecarDesktopHost) GetDaemon() *SidecarDaemon {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.daemon
}

// The page of the person's own sign-out, with what it takes and what it asks. nil while nothing is open: then a sign-out takes
// nothing of the Sidecar, and needs no question. It ends with the hold on the daemon.
func (self *SidecarDesktopHost) OpenSignOutViewController() *SidecarSignOutViewController {
	if daemon := self.GetDaemon(); daemon != nil {
		return daemon.OpenSignOutViewController()
	}
	return nil
}

// --- what the app says ---

// The space of the app's server, as the app starts and each time the person takes another; nil for none. The host reads its
// sign-in itself, now and at each change.
func (self *SidecarDesktopHost) SetNetworkSpace(networkSpace *NetworkSpace) {
	if networkSpace == nil {
		self.setSpace(nil, nil)
		return
	}
	var localState *LocalState
	if async := networkSpace.GetAsyncLocalState(); async != nil {
		localState = async.GetLocalState()
	}
	self.setSpace(networkSpace.GetApi(), localState)
}

func (self *SidecarDesktopHost) setSpace(api *Api, localState *LocalState) {
	self.do(func() {
		if self.api == api {
			return
		}
		self.leaveSpace()
		if api == nil {
			return
		}
		self.api, self.localState = api, localState
		ctx, cancel := context.WithCancel(self.ctx)
		self.spaceEnd = cancel
		self.quiet = self.platform.newDaemon(api, localState)
		self.spaceSubs = append(self.spaceSubs, self.followSignOuts(api)...)
		self.spaceSubs = append(self.spaceSubs, api.addTeamPlanListener(sidecarDesktopTeamPlanListener(func(networkId string, on bool) {
			self.do(func() {
				if self.api == api {
					self.teamPlanRead(networkId, on)
				}
			})
		})))
		shell := self.platform.newShell(api)
		self.setShell(shell)
		self.spaceSubs = append(self.spaceSubs, shell.AddListener(sidecarDesktopShellListener(func() { self.do(func() {}) })))
		shell.SetBuild(self.settings.DeveloperSwitchAllowed)
		shell.SetForeground(self.foreground)
		shell.Start()
		self.readSignIn()
		self.readDeletions()
		go connect.HandleError(func() { self.followSignIn(ctx, api) })
	})
}

// The device that this app runs or drives, which forwards for the Sidecar; nil for none now. Each time it is another.
func (self *SidecarDesktopHost) SetDevice(device Device) {
	self.do(func() {
		self.device = device
		if self.owner != nil && device != nil {
			self.owner.SetForwardingDevice(device)
		}
	})
}

// The app's window came to the front, or left it.
func (self *SidecarDesktopHost) SetForeground(on bool) {
	self.do(func() {
		returned := on && !self.foreground
		self.foreground = on
		self.tellPromptWindow()
		if self.shell == nil {
			return
		}
		self.shell.SetForeground(on)
		if self.owner != nil {
			self.owner.SetForeground(on)
		}
		if returned {
			self.signInAsked = false
			self.shell.RefreshAvailability()
			self.returned()
		}
	})
}

// What the host does when the person is back.
type sidecarDesktopReturnAct int

const (
	sidecarDesktopReturnRests sidecarDesktopReturnAct = iota
	// looks again for what is missing
	sidecarDesktopReturnLooks
	// sets this computer up again
	sidecarDesktopReturnPairs
)

// What was mended meanwhile was mended while the window was away. An unpaid Team may have been paid for, in the person's
// browser or by somebody else, and is tried once in rest.
func sidecarDesktopReturnActOf(said *SidecarDaemonSnapshot, hasSidecar bool, triedAt time.Time, now time.Time, rest time.Duration) sidecarDesktopReturnAct {
	switch {
	case said.ActionError == SidecarDaemonErrorPairTeamUnpaid:
		if said.Busy == "" && (triedAt.IsZero() || rest <= now.Sub(triedAt)) {
			return sidecarDesktopReturnPairs
		}
	case !hasSidecar:
		return sidecarDesktopReturnLooks
	}
	return sidecarDesktopReturnRests
}

func (self *SidecarDesktopHost) returned() {
	if self.daemon == nil {
		return
	}
	now := self.platform.now()
	switch sidecarDesktopReturnActOf(self.daemon.GetSnapshot(), self.owner != nil, self.unpaidTeamAt, now, self.tuning.UnpaidTeamRest) {
	case sidecarDesktopReturnPairs:
		self.unpaidTeamAt = now
		self.daemon.Pair()
	case sidecarDesktopReturnLooks:
		self.daemon.Retry()
	}
}

// What the Team's plan page read last, and whether this computer was tried since.
type sidecarDesktopTeamPlan struct {
	on    bool
	tried bool
}

// Whether a Team that was unpaid as this computer was tried is tried again now, at its plan's word. Once for each time that the
// plan turns on: a server that says on here and unpaid there isn't asked over and over. A try that runs is waited for, which
// may have begun before the payment.
func (self sidecarDesktopTeamPlan) pairs(said *SidecarDaemonSnapshot) bool {
	return self.on && !self.tried && said.ActionError == SidecarDaemonErrorPairTeamUnpaid && said.Busy == ""
}

func (self *SidecarDesktopHost) teamPlanRead(networkId string, on bool) {
	if self.signIn != nil && self.signIn.networkId.String() == networkId && on != self.teamPlan.on {
		self.teamPlan = sidecarDesktopTeamPlan{on: on}
	}
}

func (self *SidecarDesktopHost) pairPaidTeam() {
	if self.daemon == nil || !self.isSignedIn() || !self.teamPlan.pairs(self.daemon.GetSnapshot()) {
		return
	}
	self.teamPlan.tried, self.unpaidTeamAt = true, self.platform.now()
	self.daemon.Pair()
}

// Asks the server for what only a sign-in that stands reads. The API ends one that the server refuses, which the host hears as
// for every other request (followSignOuts); any other answer, and none, changes nothing.
func (self *SidecarDesktopHost) askSignInStands() {
	switch {
	case self.daemon == nil || !self.isSignedIn() || self.daemonSaid.State == SidecarDaemonStateStarting:
		return
	case self.daemonSaid.Reason != SidecarDaemonReasonNotPaired:
		self.signInAsked = false
		return
	case self.signInAsked:
		return
	}
	self.signInAsked = true
	api := self.api
	go connect.HandleError(func() { _, _ = api.networkSessions(api.ctx) })
}

type sidecarDesktopTeamPlanListener func(networkId string, on bool)

func (self sidecarDesktopTeamPlanListener) teamPlanRead(networkId string, on bool) {
	self(networkId, on)
}

// The app's window, over which the system's password prompt opens while the app is in front: Windows' HWND, 0 for none.
func (self *SidecarDesktopHost) SetWindow(handle int64) {
	self.do(func() {
		self.window = handle
		self.tellPromptWindow()
	})
}

func (self *SidecarDesktopHost) tellPromptWindow() {
	if self.foreground {
		self.platform.setPromptWindow(self.window)
	} else {
		self.platform.setPromptWindow(0)
	}
}

// The app's own language, a BCP 47 tag: as the app starts and each time the person changes it.
func (self *SidecarDesktopHost) SetLocale(languageTag string) {
	self.do(func() {
		self.locale = languageTag
		if self.owner != nil {
			self.owner.SetDisclosureLocale(languageTag)
		}
	})
}

// Opens a sign-in's page in the person's browser: as the app starts, before SetNetworkSpace.
func (self *SidecarDesktopHost) SetPageOpener(opener SidecarPageOpener) {
	self.do(func() {
		self.opener = opener
		if self.owner != nil {
			self.owner.SetPageOpener(opener)
		}
	})
}

// "Try again", wherever the snapshot offers it: also whether the network has the sidecar at all.
func (self *SidecarDesktopHost) Retry() {
	self.do(func() {
		if self.shell != nil {
			self.shell.RefreshAvailability()
		}
		if self.daemon != nil {
			self.daemon.Retry()
		}
	})
}

// The app ends: the hold and the shell close, and nothing is asked of either any more. What runs in the app's own process
// ends with CloseSidecarInApp. callback hears once all of it was told, and may be nil.
func (self *SidecarDesktopHost) Close(callback SidecarResultCallback) {
	if callback != nil {
		// a host that is closed does no step any more, and answers all the same
		context.AfterFunc(self.ctx, func() {
			connect.HandleError(func() { callback.Result(&SidecarResult{Ok: true}, nil) })
		})
	}
	self.do(func() {
		self.leaveSpace()
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.closed = true
		}()
		self.cancel()
	})
}

// --- its goroutine ---

// Does step after those before it, and then takes and publishes where everything stands.
func (self *SidecarDesktopHost) do(step func()) {
	start := func() bool {
		self.stepLock.Lock()
		defer self.stepLock.Unlock()
		self.steps = append(self.steps, step)
		if self.stepping {
			return false
		}
		self.stepping = true
		return true
	}()
	if start {
		go self.run()
	}
}

func (self *SidecarDesktopHost) run() {
	next := func() func() {
		self.stepLock.Lock()
		defer self.stepLock.Unlock()
		if len(self.steps) == 0 {
			self.stepping = false
			return nil
		}
		step := self.steps[0]
		self.steps = self.steps[1:]
		return step
	}
	for step := next(); step != nil; step = next() {
		if self.ctx.Err() != nil {
			continue
		}
		trace(step)
		if self.ctx.Err() == nil {
			trace(self.reconcile)
		}
	}
}

func (self *SidecarDesktopHost) setShell(shell *SidecarShellViewController) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.shell = shell
}

func (self *SidecarDesktopHost) leaveSpace() {
	if self.api == nil {
		return
	}
	self.closeDaemon()
	self.spaceEnd()
	for _, sub := range self.spaceSubs {
		sub.Close()
	}
	self.leaveDeletions()
	self.quiet.Close()
	self.shell.Close()
	self.setShell(nil)
	self.api, self.localState, self.quiet, self.spaceSubs = nil, nil, nil, nil
	self.signIn, self.lastSignIn, self.left = nil, nil, nil
	self.signOut, self.unknownDeletions = sidecarDesktopSignOut{}, nil
}

func (self *SidecarDesktopHost) followSignIn(ctx context.Context, api *Api) {
	for {
		changed := api.byJwtChanged()
		self.do(func() {
			if self.api == api {
				// whether the network has the sidecar is asked anew for each sign-in, and nobody else says that there is one
				self.shell.RefreshAvailability()
				self.readSignIn()
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// Who the space's api is signed in as now, nil for nobody and for a sign-in that names nobody.
func sidecarDesktopSignInOf(api *Api, localState *LocalState) *sidecarDesktopSignIn {
	return sidecarDesktopSignInFrom(api.GetByJwt(), localState)
}

func sidecarDesktopSignInFrom(byJwt string, localState *LocalState) *sidecarDesktopSignIn {
	person, ok := sidecarPersonOf(byJwt)
	if !ok {
		return nil
	}
	claims, _ := unverifiedCredentialClaims(byJwt)
	signIn := &sidecarDesktopSignIn{byJwt: byJwt}
	signIn.sidecarPerson = person
	signIn.clientId, _ = desktopClientId(byJwt, localState)
	signIn.networkName, _ = claims["network_name"].(string)
	_, signIn.team = claims["member_id"]
	return signIn
}

func (self *SidecarDesktopHost) readSignIn() {
	signIn := sidecarDesktopSignInOf(self.api, self.localState)
	if !self.left.same(signIn) {
		// their sign-out is done, or somebody else is here
		self.left = nil
	}
	if signIn == nil && self.signIn != nil {
		self.nobodySignedIn()
	}
	last := self.signIn
	self.signIn = signIn
	if signIn != nil && self.left == nil {
		if !signIn.same(last) {
			self.signedIn(signIn)
		}
		self.lastSignIn = signIn
	}
}

// Somebody signed in, or another person did, or the same one again under a new client.
func (self *SidecarDesktopHost) signedIn(signIn *sidecarDesktopSignIn) {
	self.unpaidTeamAt, self.teamPlan, self.signInAsked = time.Time{}, sidecarDesktopTeamPlan{}, false
	self.signOut, self.unknownDeletions = sidecarDesktopSignOut{}, nil
	self.networkStands(signIn.networkId)
}

func (self *SidecarDesktopHost) isSignedIn() bool { return self.signIn != nil && self.left == nil }

// Opens or closes the hold, takes the Sidecar it has, and publishes.
func (self *SidecarDesktopHost) reconcile() {
	open := self.shell != nil && self.isSignedIn() && self.shell.IsOpen()
	switch {
	case open && self.daemon == nil:
		daemon := self.platform.newDaemon(self.api, self.localState)
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.daemon = daemon
		}()
		self.daemonSub = daemon.AddListener(sidecarDesktopDaemonListener(func() { self.do(func() {}) }))
		daemon.start()
	case !open && self.daemon != nil:
		self.closeDaemon()
	}
	self.takeSidecar()
	self.askSignInStands()
	self.pairPaidTeam()
	self.publish(open)
}

func (self *SidecarDesktopHost) closeDaemon() {
	if self.daemon == nil {
		return
	}
	self.letSidecarGo()
	self.daemonSub.Close()
	self.daemon.Close()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.daemon = nil
	self.daemonSub, self.daemonSaid = nil, nil
}

// Hands the hold's Sidecar to the shell and gives it what the app said, where it is another than before.
func (self *SidecarDesktopHost) takeSidecar() {
	if self.daemon == nil {
		return
	}
	if said := self.daemon.GetSnapshot(); self.daemonSaid == nil || self.daemonSaid.Version != said.Version {
		self.daemonSaid = said
	}
	owner := self.daemon.GetSidecar()
	if owner == self.owner {
		self.openAnew()
		return
	}
	self.letSidecarGo()
	if owner == nil {
		return
	}
	// before any page asks whether a sign-in can begin, or for a notice
	if self.opener != nil {
		owner.SetPageOpener(self.opener)
	}
	if self.locale != "" {
		owner.SetDisclosureLocale(self.locale)
	}
	if self.device != nil {
		owner.SetForwardingDevice(self.device)
	}
	owner.SetForeground(self.foreground)
	self.owner = owner
	self.ownerSub = owner.AddEventListener(sidecarDeletedNetworkEvents(func() { self.do(func() {}) }))
	owner.setUps.listen(func() { self.do(func() {}) })
	self.enrollment, _ = sidecarViewEnrollmentOf(owner)
	self.shell.AttachSidecar(owner)
	self.numberSession()
}

func (self *SidecarDesktopHost) numberSession() {
	self.sessionCount += 1
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sessionId = self.sessionCount
}

// What was opened under another enrollment, or under none, may not use this one, for good: a first set-up starts the
// network on a client of the account's before the device's own takes over. The same Sidecar has another number then, but
// not while a page still sets the network up or restores it, whose person has words to write down.
func (self *SidecarDesktopHost) openAnew() {
	if self.owner == nil || self.daemonSaid.Waiting || self.owner.setUps.some() {
		return
	}
	enrollment, ok := sidecarViewEnrollmentOf(self.owner)
	if !ok {
		return
	}
	same := self.enrollment.is(&enrollment)
	self.enrollment = enrollment
	if !same {
		self.numberSession()
	}
}

func (self *SidecarDesktopHost) letSidecarGo() {
	if self.owner == nil {
		return
	}
	self.shell.AttachSidecar(nil)
	self.ownerSub.Close()
	self.owner.setUps.listen(nil)
	self.owner, self.ownerSub, self.enrollment = nil, nil, sidecarViewEnrollment{}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sessionId = 0
}

func (self *SidecarDesktopHost) publish(open bool) {
	next := SidecarDesktopHostSnapshot{Open: open, StateId: SidecarAppHostNotSignedIn, Erasing: self.deletions.signOut != nil, DeletedNetworkId: self.deletions.deletedId}
	next.SignOutId, next.SignOutNoticeId, next.SignOutNoticeName = self.signOut.id, self.signOut.noticeId, self.signOut.name
	if self.isSignedIn() {
		next.SignedIn, next.NetworkId, next.MemberId = true, self.signIn.networkId.String(), self.signIn.memberId.String()
		next.NeedsAccountSignIn = !self.api.HasNetworkCredential()
		next.AccountNoticeId = self.accountNoticeId()
		next.StateId = SidecarAppHostOff
	}
	if self.daemon != nil {
		next.Daemon = self.daemonSaid
		next.ActionId, next.BusyId, next.ActionErrorId = next.Daemon.Action, next.Daemon.Busy, next.Daemon.ActionError
		next.StateId, next.ReasonId = sidecarDesktopStanding(next.Daemon, self.owner)
	}
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		next.SessionId, next.Version = self.sessionId, self.snapshot.Version
		if next == *self.snapshot {
			return false
		}
		next.Version += 1
		self.snapshot = &next
		return true
	}()
	if changed {
		for _, listener := range self.listeners.Get() {
			trace(listener.DesktopHostChanged)
		}
	}
}

// What a page says of the Sidecar: its state and why. owner is the Sidecar of said's hold, nil for none.
func sidecarDesktopStanding(said *SidecarDaemonSnapshot, owner *Sidecar) (stateId string, reasonId string) {
	if owner == nil {
		if said.State == SidecarDaemonStateUnavailable {
			return SidecarAppHostUnavailable, said.Reason
		}
		return SidecarAppHostStarting, ""
	}
	return sidecarDesktopStandingOf(said, owner.GetState(), owner.GetStateReason())
}

// The same for a Sidecar that says state and reason of itself. A short gap in the way to ur says nothing: the hold gives a
// reason only once looking for it didn't help.
func sidecarDesktopStandingOf(said *SidecarDaemonSnapshot, state string, reason string) (stateId string, reasonId string) {
	switch {
	case said.State == SidecarDaemonStateReconnecting && said.Reason != "" && said.Busy == "":
		return SidecarAppHostUnavailable, said.Reason
	case said.Reason == SidecarDaemonReasonLocked && said.Action == SidecarDaemonActionUnlock:
		// the Sidecar itself says that it is offline, and the pages keep what they hold
		return SidecarAppHostLocked, said.Reason
	}
	switch state {
	case SidecarAppHostOnline, SidecarAppHostOffline, SidecarAppHostStarting:
	default:
		// what stands in the way of the Sidecar itself comes first
		return state, reason
	}
	switch {
	case said.Waiting && (said.WaitingBy == SidecarWaitingRestore || said.WaitingBy == SidecarWaitingRestoreWords):
		// in the set-up's place, so also while nobody has started the network
		return SidecarAppHostWaiting, said.WaitingBy
	case said.NetworkStart == SidecarDaemonNetworkStartAbsent:
		return SidecarAppHostSetUp, ""
	case said.NetworkStart == SidecarDaemonNetworkStartAsked, said.NetworkStart == SidecarDaemonNetworkStartReturn:
		return SidecarAppHostSetUp, SidecarNetworkStartAsked
	case said.Waiting:
		return SidecarAppHostWaiting, said.WaitingBy
	}
	return state, reason
}

type sidecarDesktopShellListener func()

func (self sidecarDesktopShellListener) ShellChanged() { self() }

type sidecarDesktopDaemonListener func()

func (self sidecarDesktopDaemonListener) OnSidecarDaemonChanged() { self() }
