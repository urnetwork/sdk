//go:build !ios_extension && !js

// An app's host of its Sidecar (DESIGN.md §18.4, owner decision 197): the one object of the app's process that opens the
// signed-in network's Sidecar, pauses it while the person is away for a moment, and closes it. Android, iOS and the
// Mac's apps share it, the Mac's with KeepRunning: a Mac app's sandbox keeps it from ur's folder and lock, so its Sidecar
// is a device of its own (owner decisions 1227 and 1231). Windows' and Linux's apps run the ur services in their process
// instead (sidecar_in_app.go).
//
// The app reports what only it knows, in any order and from any thread, and each report returns at once: the shell
// (SetShell), the signed-in device (SetDevice), its foreground, the phone's first unlock, whether the phone has a
// network, a window the OS granted, a change of the clock and a shortage of memory. The host decides, and each app draws
// GetSnapshot.
//
//	open      the shell is open, a network is signed in, the phone was unlocked since it started and the app is in
//	          front. Each person of a network has their own instance and state directory, for a team is one network of
//	          several people, and one opens only once whatever used the directory before has answered that it finished.
//	          A sign-in that names nobody opens none.
//	paused    the person left for a moment: the Sidecar takes on no work and keeps its keys, so the screens are as they
//	          were on the way back. It closes after PauseKeepMillis, well inside the 10 minutes after which a keychain
//	          that nobody uses locks (§5.9, owner decision 284), and at once when memory is short, the shell closes, or
//	          the person signs out. Locking the screen alone doesn't end it: §5.9 and §18.7 ask for the phone's first
//	          unlock, which the key store holds to.
//	signed    a sign-in that signed out opens and enrolls nothing more: sidecar_app_host_sign_out.go
//	out
//	deleted   an account or a team that was deleted is never opened again: sidecar_app_host_deleted.go
//	window    in the background the OS may grant a moment for a fill, a search or a wake, to a device this sign-in has
//	          set up. A paused Sidecar runs the first and the last under a grant of its own; a search, which may take
//	          minutes, has a small Sidecar without the listeners.
//	sending   the proof of a mail outside the network is made on this phone (owner decision 1214), and a send that is cut
//	          starts over the next time. LeaveForeground tells an app that leaves the front meanwhile to ask its OS for
//	          time, which it gives with SetWindow(SidecarAppWindowSend) and lets go of once SendingMail is false. Only the
//	          app's own Sidecar runs under it, and none opens for it (sidecar_app_host_front.go).
//	at work   a session that is at work as the person leaves goes on for as long as the OS and the battery allow:
//	          sidecar_app_host_work.go
//
// It isn't a view controller: it has no screen, and it lives as long as the process does.

package sdk

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Where the sidecar stands on this phone (SidecarAppHostSnapshot.StateId): the core's own five, and the app's before and
// around them. Keep these untyped so gomobile exports them on every app platform.
const (
	// the shell is closed
	SidecarAppHostOff         = "off"
	SidecarAppHostNotSignedIn = "not_signed_in"
	// the app is in the background
	SidecarAppHostPaused = "paused"
	// it opens, or its keychain does
	SidecarAppHostStarting = "starting"
	// the phone was not unlocked since it started, or its key store is locked or doesn't answer
	SidecarAppHostLocked     = "locked"
	SidecarAppHostUnenrolled = "unenrolled"
	SidecarAppHostOffline    = "offline"
	SidecarAppHostOnline     = "online"
	SidecarAppHostRevoked    = "revoked"
	// no device started the person's network yet: OpenSetUpViewController's page does, and nothing else runs before it.
	// ReasonId is SidecarNetworkStartAsked while this device is starting it
	SidecarAppHostSetUp = "set_up"
	// the network runs, and another device, or the person's recovery code, has to let this one in:
	// OpenWaitingViewController's page. ReasonId is who can, a SidecarWaitingBy* value, "" while that isn't known, and
	// SidecarWaitingRemoved for a device that was let in and removed before it was used. With SidecarWaitingRestore and
	// SidecarWaitingRestoreWords this device is restoring its storage from an export, or waits after that, and the page is
	// OpenStorageRestoreViewController's
	SidecarAppHostWaiting = "waiting"
	// it can't run here: ReasonId
	SidecarAppHostUnavailable = "unavailable"
)

// Why it can't run (SidecarAppHostSnapshot.ReasonId of SidecarAppHostUnavailable).
const (
	// the network is outside the preview (D-TRUST-3)
	SidecarAppHostNotPreview = "not_preview"
	// the sign-in doesn't say who it is of, which only a new one mends
	SidecarAppHostPersonUnknown = "person_unknown"
	// the sidecar in this person's place is another member's of the network, which asking again won't mend
	SidecarAppHostOtherSignIn   = "other_sign_in"
	SidecarAppHostEnrollRefused = "enroll_refused"
	// the network is a Team that isn't paid for yet, and this would be its first device. Retry works once the Team plan is
	// bought, and coming back to the app asks again by itself
	SidecarAppHostTeamUnpaid = SidecarErrorTeamUnpaid
	// it isn't set up and the phone has no network: it goes on by itself once there is one
	SidecarAppHostNoConnection = "no_connection"
	// the phone has a network, and the server didn't answer the set-up: it is asked again by itself
	SidecarAppHostNoAnswer       = "no_answer"
	SidecarAppHostKeyStoreFailed = "keystore_failed"
	SidecarAppHostOpenFailed     = "open_failed"
	SidecarAppHostUnknownState   = "unknown_state"
)

// Why the core is unenrolled, where a new pairing mends it, where only a new sign-in does, and where the person has to
// say (SidecarAppHostSnapshot.ReasonId of SidecarAppHostUnenrolled; "" before the first enrollment).
const (
	SidecarAppHostExpired      = "expired"
	SidecarAppHostRefused      = "refused"
	SidecarAppHostParentLost   = "parent_lost"
	SidecarAppHostSessionEnded = "session_ended"
	SidecarAppHostKeyStoreLost = "keystore_lost"
)

// What brings the Sidecar back where only a new sign-in does (SidecarAppHostSnapshot.SignInActId; "" while none is
// needed, or while the server hasn't said who can have one).
const (
	// a guest, who could not come back after a sign-out: adds a way to sign in to the account they have
	SidecarAppHostActAddSignIn = "add_sign_in"
	// signs out on this device, once they agreed to that, and in again
	SidecarAppHostActSignInAgain = "sign_in_again"
)

// The windows an OS grants an app in the background (SetWindow).
const (
	SidecarAppWindowFill   = "fill"
	SidecarAppWindowSearch = "search"
	SidecarAppWindowWake   = "wake"
	SidecarAppWindowSend   = "send"
)

// What the open Sidecar is for: the app, or a window in the background.
const sidecarAppSessionApp = "app"

// How long the key store may take to unlock the keychain before the person is told that it is locked.
const sidecarAppUnlockWait = 10 * time.Second

// How long a device that was never let in says that it is starting while it reads nothing of its network's log: it can't
// tell then whether it waits, or whether anybody set the network up. A phone without a network says so earlier.
const (
	sidecarAppLogWaitOffline = 3 * time.Second
	sidecarAppLogWait        = 20 * time.Second
)

// How long after a set-up without an answer the next one goes out: twice as long each time. A network that comes back, the
// person's return and "Try again" don't wait for it, and start the waits over.
const (
	sidecarAppEnrollAgainMin = 10 * time.Second
	sidecarAppEnrollAgainMax = 5 * time.Minute
)

// Of the touches within this time one counts as a use of the keychain: far less than the core's idle time.
const sidecarAppUseInterval = 30 * time.Second

// What an unlock answers while the key store itself is locked.
const sidecarAppCodeLocked = "keychain_locked"

// The host's settings.
type SidecarAppHostSettings struct {
	// The directory that holds each person's state, absolute: under the no-backup files on Android, in the app's own
	// container on iOS.
	StateRoot string `json:"state_root"`
	// SidecarHostClassAndroid or SidecarHostClassIos; "" takes this build's.
	HostClass string `json:"host_class,omitempty"`
	// See SidecarSettings.
	MemoryBudgetByteCount int64 `json:"memory_budget_byte_count,omitempty"`
	SessionCopyByteCount  int64 `json:"session_copy_byte_count,omitempty"`
	// How long the Sidecar stays open and paused after the person leaves: 5 minutes.
	PauseKeepMillis int64 `json:"pause_keep_millis,omitempty"`
	// A desktop's app, which runs its Sidecar for as long as the app runs, with a window in front, behind others or none
	// (owner decision 1227): it never pauses, opens and sets up without having been in front, and a shortage of memory
	// closes nothing. SetForeground(true) then only tries again what was refused. With SidecarHostClassDesktop.
	KeepRunning bool `json:"keep_running,omitempty"`
}

// The defaults, with no StateRoot.
func DefaultSidecarAppHostSettings() *SidecarAppHostSettings {
	return &SidecarAppHostSettings{PauseKeepMillis: 5 * 60 * 1000}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarAppHostListener interface {
	HostChanged()
}

// Makes the presence signer of one person's Sidecar as it opens, nil for none.
type SidecarPresenceSignerSource interface {
	PresenceSigner(instance string) SidecarPresenceSigner
}

// Where the host stands. Immutable.
type SidecarAppHostSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarAppHost* state, why, and the refusal's own words where it wrote some
	StateId  string `json:"state_id"`
	ReasonId string `json:"reason_id"`
	Message  string `json:"message"`
	// Retry can mend it: show "Try again"
	CanRetry bool `json:"can_retry"`
	// why Support has no Sidecar to write with, "" while it has one or may soon: show OpenSidecarSupportFormViewController's
	// form and give it this. It stays while the app comes back or tries again, so the field doesn't go under the person.
	HelpReasonId string `json:"help_reason_id"`
	// the phone has no network (SetOffline), whatever else stands: for the form's SetOffline
	Offline bool `json:"offline"`
	// the button that mends it where only a new sign-in does, a SidecarAppHostAct*
	SignInActId string `json:"sign_in_act_id"`
	// this phone's sidecar has signed out (SignOut), and the app hasn't: it signs out of itself, also at its next start
	SignedOut bool `json:"signed_out"`
	// a screen may call the Sidecar; may show what it holds; forgets what it holds, since its person has left. Shows
	// with Forgets is the next person's Sidecar on its way: a screen starts empty
	Runs    bool `json:"runs"`
	Shows   bool `json:"shows"`
	Forgets bool `json:"forgets"`
	// names the app's Sidecar, open or paused, for GetSidecar; another one has another number, and so has the same one once
	// the device is back on its own client after it started its network: what was opened before ends then. 0 for none, and
	// until the core has said whose it is
	SessionId int64 `json:"session_id"`
	// the Sidecar that serves each window of the background, which can be the app's; 0 while none does. In front the
	// app's own serves everything.
	FillSessionId   int64 `json:"fill_session_id"`
	SearchSessionId int64 `json:"search_session_id"`
	WakeSessionId   int64 `json:"wake_session_id"`
	// the app's Sidecar is sending a mail outside the network now: leaving the front, ask the OS for time, and give it
	// with SidecarAppWindowSend. In front or not, it is false once nothing is being sent
	SendingMail bool `json:"sending_mail"`
	// what the app's Sidecar was opened for: its network, its device client and its instance, which is one person's in
	// one network: what an app keeps beside the state goes by it
	NetworkId string `json:"network_id"`
	ClientId  string `json:"client_id"`
	Instance  string `json:"instance"`
	// the core's own words, for the Developer screen
	CoreStateId  string `json:"core_state_id"`
	CoreReasonId string `json:"core_reason_id"`
	SidecarId    string `json:"sidecar_id"`
	// this device was removed from the network, or our servers refuse it, and it still keeps the network's storage. Show a row to Account > Storage, which
	// the session's Sidecar then opens for the export alone (Sidecar.OpenStorageViewController)
	SignedOutStorage bool `json:"signed_out_storage"`
	// the person's sessions at work here, and whether they go on while the app isn't in front; never nil
	Work *SidecarAppWork `json:"work"`
}

// Who is signed in on this phone: a person in a network, and the device client, of which each sign-in makes another. A
// personal network's owner is still the same person once it is a team (credentialMemberId).
type sidecarAppAccount struct {
	networkId sidecar.Id
	// zero for a sign-in that names nobody
	memberId sidecar.Id
	clientId string
	device   Device
	// what a page says of the network once it is gone: its name, and whether the sign-in is a team member's
	networkName string
	team        bool
	// who the person is in their own account's network, which a team member's sign-in names beside memberId
	userId sidecar.Id
}

func (self *sidecarAppAccount) sameSignIn(other *sidecarAppAccount) bool {
	return self != nil && other != nil && self.networkId == other.networkId && self.memberId == other.memberId &&
		self.clientId == other.clientId
}

func (self *sidecarAppAccount) namesNobody() bool {
	return self.memberId == (sidecar.Id{})
}

// One person in one network, through any sign-in.
type sidecarAppPerson struct {
	networkId sidecar.Id
	memberId  sidecar.Id
}

func (self *sidecarAppAccount) person() sidecarAppPerson {
	return sidecarAppPerson{networkId: self.networkId, memberId: self.memberId}
}

// Where a person's state is on this phone.
type sidecarAppPlace struct {
	instance string
	// the device client its sidecar was enrolled under last, "" for none
	enrolledUnder string
	// the state is one an earlier build named by the network alone, and it is not known yet to be this person's
	unclaimed bool
}

// What the core says of itself.
type sidecarAppCore struct {
	stateId  string
	reasonId string
	// it is locked because nobody used it for a while, and the next use opens it
	idle bool
	// it still says that it is locked, and its keychain is open and being read (sidecar.SidecarStatus.Opening)
	opening   bool
	sidecarId string
	// it is out of its network and still keeps the network's storage
	signedOutStorage bool
	// a sidecar is recorded here, whether or not it can be opened
	enrolled bool
	// the device client it is enrolled under, "" while the core doesn't know
	parentClientId string
	// the member whose sidecar it is, or who started over and hasn't finished; "" where nothing names one
	memberId string
	// where it stands with its network's first record, a SidecarNetworkStart* value or ""
	start string
	// it isn't in its network yet, or needs the recovery code once more to be, and who lets it in: a SidecarWaitingBy*
	// value, or SidecarWaitingRemoved
	waiting   bool
	waitingBy string
	// a restore from an export has begun here and isn't over: SidecarWaitingRestore or SidecarWaitingRestoreWords
	restore string
	// it was set up and never let in, as far as it can tell, and read nothing of its network's log yet
	logUnread bool
	// it is sending a mail outside the network now (MailClient.OutsideSending)
	sendingMail bool
	// a page's set-up of the network is at work (sidecarSetUpsAtWork)
	settingUp bool
	// the person's sessions at work here
	sessions sidecar.HarnessSessionsAtWork
	// it ended by itself: a start over was taken back, and the old device opens in another one
	closed bool
}

// Whether what is here is for account's person: theirs, or nothing at all. known is false while the core can't tell yet.
// Another person's is known as soon as anything names them; this one's, only once the keychain has said the same or can't.
func (self *sidecarAppCore) isFor(account *sidecarAppAccount) (mine bool, known bool) {
	switch {
	case self.memberId != "" && self.memberId != account.memberId.String():
		return false, true
	case self.stateId == SidecarAppHostLocked:
		return false, false
	case self.memberId != "":
		return true, true
	case self.stateId != SidecarAppHostUnenrolled:
		return false, false
	case !self.enrolled:
		return true, true
	case self.reasonId == SidecarAppHostKeyStoreLost:
		// an earlier build's names nobody, and no key is left to ask: it is the sign-in's it was set up under
		return self.parentClientId != "" && self.parentClientId == account.clientId, true
	}
	return false, false
}

// Where the unlock of an open Sidecar's keychain stands.
type sidecarAppUnlock int

const (
	// not asked since the keychain was last open
	sidecarAppUnlockNone sidecarAppUnlock = iota
	sidecarAppUnlockAsked
	// asked, and past sidecarAppUnlockWait
	sidecarAppUnlockLate
	// answered, and the keychain is locked all the same
	sidecarAppUnlockFailed
)

// What the app does for its Sidecar, and the person's language: the same for each one the host opens.
type sidecarAppServices struct {
	connectHost  SidecarConnectHost
	cloudKeyHost SidecarCloudKeyHost
	goAppEngines GoAppEngineHost
	// an app without the Go compiler may download it (SetGoAppEngineHostWithDownload)
	goAppsDownload bool
	goAppsHidden   bool
	givenFolders   SidecarGivenFolderHost
	localEngine    SidecarLocalInferenceHost
	safetyCheck    SidecarSafetyClassifierHost
	locale         string
}

// One open Sidecar as the host drives it. Nothing here blocks: an answer comes on any thread, once.
type sidecarAppRole interface {
	core() sidecarAppCore
	enroll(device Device, answer func(*SidecarResult, error))
	unlock(answer func(*SidecarResult, error))
	// counts as a use of its keychain, and opens one that the idle time closed
	use(answer func(*SidecarResult, error))
	// signs its device out of the network by what the person agreed to (Sidecar.signOut)
	signOut(networkId string, review string, deleteStorage bool, keepUnreadableStorage bool, answer func(*SidecarResult, error))
	setForwardingDevice(device Device)
	// gives it what the app does for a Sidecar, each only where it is another than before
	serve(services sidecarAppServices)
	checkClock()
	// has work that its end would cut
	busy() bool
	// is making an enclave that its end would lose
	losesEnclave() bool
	// is itself sending a mail that its end would stop until the next start
	stopsMail() bool
	// reads the network's log now
	askLog()
	setForeground(on bool)
	// frees the memory of the AI models on this device that no run uses now
	freeModels()
	setMetered(metered bool)
	// holds what wakes this phone while its app is closed for each that is wanted, ends the rest, and answers whether all of
	// it was done
	holdWakes(wanted sidecarAppNotifications, answer func(whole bool))
	// reads what waits for the person once, with asksName what is new about their network's name too; nil where it couldn't
	// be read
	waiting(ctx context.Context, asksName bool, answer func(waiting *sidecarAppWaiting))
	// calls seen with what waits as it changes, each time with the approvals or the mail alone, until the answer ends it
	followWaiting(seen func(waiting *sidecarAppWaiting)) (stop func())
	// lets a paused one run for one grant of the OS; the answer ends it
	grant(kindId string, budget time.Duration) (end func())
	// grant for the sessions at work, those on this phone's own models only with ownModels
	workOn(budget time.Duration, ownModels bool) (end func())
	// calls changed at each change of the core's state, until close
	listen(changed func())
	// ends it, and answers once its state directory is free
	close(closed func())
	sidecar() *Sidecar
}

// What the host asks of the phone and the sdk: a test's is a script.
type sidecarAppPlatform interface {
	account(device Device) *sidecarAppAccount
	// where the state of account's person is
	place(account *sidecarAppAccount) sidecarAppPlace
	// asks the sidecar in an unclaimed place whose it is: that place if it is this person's, else one of their own. May
	// take as long as it needs, and so may open
	claim(account *sidecarAppAccount) (sidecarAppPlace, error)
	open(account *sidecarAppAccount, instance string, kindId string) (sidecarAppRole, error)
	// the invitations that people joined Teams with here, in the app's store (sidecar_team_join.go)
	teamJoins() *sidecarTeamJoins
	setEnrolledUnder(instance string, clientId string)
	checkDeviceClock(device Device)
	// why the server ended the device's sign-in, an AuthLogoutCause or ""; and calls ended with it once it does
	signInCause(device Device) string
	followSignIn(device Device, ended func(cause string)) Sub
	// what is on file of the networks that were deleted
	deletedNetworks() []sidecarAppDeletedNetwork
	keepDeletedNetwork(record sidecarAppDeletedNetwork) error
	// whether anything stands in the place instance
	keepsState(instance string) bool
	// counts the sessions with unsaved work in the state that record names, with nothing else in it
	unsavedWork(ctx context.Context, record sidecarAppDeletedNetwork) (*sidecar.SidecarUnsavedWork, error)
	// erases what record names, with nothing else in its state, and keeps on file that it is gone. May take as long as it
	// needs
	erase(record sidecarAppDeletedNetwork) error
	// what is on file of the sign-outs, on the disk before each answers
	signOuts() []sidecarAppSignOutRecord
	keepSignOut(record sidecarAppSignOutRecord) error
	dropSignOut(instance string) error
	// goes on with one the core has marked, with nothing else in the state, and says whether the state is out of that
	// network. May take as long as it needs
	finishSignOut(record sidecarAppSignOutRecord) (ended bool, err error)
	// what is on file of what the person of instance was told, never nil
	told(instance string) *sidecarAppToldRecord
	keepTold(instance string, record *sidecarAppToldRecord) error
	// which notices the person of instance wants, every one where nothing is on file
	noticeSettings(instance string) sidecarAppNoticeSettings
	keepNoticeSettings(instance string, settings sidecarAppNoticeSettings) error
	// the storage in every state here but the one in the place except, by its files alone; partial where one doesn't read.
	// May take as long as it needs
	leftStorage(except string) (storages []sidecar.SidecarStateStorage, partial bool, err error)
	// the places of every state here; what the one in instance keeps of every network, by its files alone; and the erase of
	// networkIds there, none for one that can't be read, with nothing else in the state, which may take as long as it needs:
	// true once nothing of any network is left in it
	states() ([]string, error)
	left(instance string) (sidecar.SidecarStateLeft, error)
	eraseLeft(instance string, networkIds []sidecar.Id) (bool, error)
	// asks the server whether the device's account is a guest's, with no way to sign in
	readGuest(device Device, answer func(guest bool, err error))
	now() time.Time
	after(wait time.Duration, call func()) (cancel func())
}

// The app's shell as the host reads it.
type sidecarAppShell interface {
	IsOpen() bool
	AddListener(listener SidecarShellListener) Sub
	AttachSidecar(owner *Sidecar)
}

// A refusal of the api's or the key store's.
type sidecarAppRefusal struct {
	code    string
	message string
}

// The refusal in an answer, nil for one that did what it was asked. An enrollment and an unlock never wait for a
// person, so an answer that waits did neither.
func sidecarAppRefusalOf(result *SidecarResult, err error) *sidecarAppRefusal {
	switch {
	case err != nil:
		return &sidecarAppRefusal{message: err.Error()}
	case result == nil:
		return &sidecarAppRefusal{}
	case !result.Ok:
		return &sidecarAppRefusal{code: result.Code, message: result.Message}
	case strings.HasPrefix(result.Value, sidecarApprovalPendingPrefix), strings.HasPrefix(result.Value, sidecarAuthorityPendingPrefix):
		return &sidecarAppRefusal{}
	}
	return nil
}

// The Sidecar wanted now: opening, open, or refused.
type sidecarAppSession struct {
	id       int64
	account  *sidecarAppAccount
	kindId   string
	instance string

	opening     bool
	openRefusal *sidecarAppRefusal
	role        sidecarAppRole
	// held while the core is read and taken, so an older answer never lands on a newer one
	readLock sync.Mutex
	// what the core said last, nil before it is read
	core *sidecarAppCore
	// the core is locked for a moment only (sidecarAppCore.opening), idle or not
	unlocking bool
	// it started its network, and since then the pages that were open have not been told that its own client is back
	returns bool
	// what is here is this person's (sidecarAppCore.isFor): from then on, and not before, the shell, the screens and the
	// windows have the Sidecar
	shown bool
	// what the role was told last: it opens paused, and with no device
	foreground bool
	forwarding Device
	grants     map[string]*sidecarAppGrant

	enrollTried bool
	// one is under way, and the host's returnCount as it began
	enrolling         bool
	enrollReturnCount int
	// The last enrollment's refusal, whether the core was offline as it came, and whether nobody answered. It stands while
	// one that nobody asked for is under way, so the page doesn't change to and fro.
	enrollRefusal        *sidecarAppRefusal
	enrollRefusedOffline bool
	enrollUnanswered     bool
	// how long the next one waits after an answer that didn't come, 0 for the first, and what ends the wait
	enrollAgainIn     time.Duration
	enrollAgainCancel func()

	unlock        sidecarAppUnlock
	unlockId      int
	unlockRefusal *sidecarAppRefusal

	// how long the log that was never read has been waited for, and which wait it is
	logWaited  time.Duration
	logWaitId  int
	logCounted int

	// The idle time closed the keychain (DESIGN.md §5.9's auto-lock). core stays what it said before, and so does the
	// screen, until something uses it.
	idle bool
	// a use the core hasn't answered, the count of them all, and when the last one began
	using  bool
	useId  int
	usedAt time.Time

	wakes sidecarAppWakes
	// ends the follow of what the person sees waiting, nil while none runs
	stopSeen func()
}

// Whether the core may be told to run. An unenrolled one runs nothing, and is enrolled for its own person alone.
func (self *sidecarAppSession) mayRun() bool {
	return self.shown || self.core != nil && self.core.stateId == SidecarAppHostUnenrolled
}

// Whether its enrollment was cut off before it named anybody, and none is under way that would. A sign-out then has nobody
// to ask.
func (self *sidecarAppSession) isCutOff() bool {
	return !self.shown && self.core != nil && self.core.stateId == SidecarAppHostUnenrolled && !self.enrolling && !self.using
}

// What was refused is asked again, and the page says that it is. One that is under way is not doubled.
func (self *sidecarAppSession) enrollAnew() {
	self.endEnrollWait()
	self.enrollRefusal, self.enrollAgainIn = nil, 0
	self.enrollTried = self.enrolling
}

// Whether an enrollment that ended without one is asked for again without the person: nobody answered, or the Team isn't paid
// yet, and nothing tells this device once it is, as on another device or our site.
func (self *sidecarAppSession) asksAgain() bool {
	return self.enrollRefusal != nil && (self.enrollUnanswered || self.enrollRefusal.code == SidecarErrorTeamUnpaid)
}

// Waits for the network's log anew.
func (self *sidecarAppSession) endLogWait() {
	self.logWaited = 0
	self.logWaitId += 1
}

func (self *sidecarAppSession) endEnrollWait() {
	if self.enrollAgainCancel != nil {
		self.enrollAgainCancel()
		self.enrollAgainCancel = nil
	}
}

// How the account can be signed in to again, asked while it needs to be and the app is in front.
type sidecarAppSignInAsk struct {
	account *sidecarAppAccount
	asked   bool
	actId   string
	// the server could not be asked: the next try of the person asks again
	failed bool
}

// A paused Sidecar's leave to run for one window: end once the core gave it.
type sidecarAppGrant struct {
	end   func()
	until time.Time
}

// Safe for concurrent use. What each report changes is decided at once under stateLock, and what the Sidecar and the
// listeners are told goes out in that order, one step after another on a goroutine that lasts as long as there are any.
type SidecarAppHost struct {
	ctx       context.Context
	cancel    context.CancelFunc
	platform  sidecarAppPlatform
	pauseKeep time.Duration
	// foreground stays true, whatever the app reports
	keepRunning bool
	// what the app reported
	inFront   bool
	listeners *connect.CallbackList[SidecarAppHostListener]

	// held while the shell and the sign-in are read and taken, so an older read never lands on a newer one
	signInLock sync.Mutex
	shell      sidecarAppShell
	shellSub   Sub
	device     Device
	// the last sign-in of device, and what hears how it ends (sidecar_app_host_deleted.go); both nil for none
	signInAccount *sidecarAppAccount
	signInSub     Sub

	stateLock sync.Mutex
	steps     []func()
	stepping  bool
	snapshot  *SidecarAppHostSnapshot

	// what the app reported
	attached   sidecarAppShell
	gateOpen   bool
	account    *sidecarAppAccount
	place      sidecarAppPlace
	foreground bool
	unlocked   bool
	// the phone has no network, and how often one came back
	offline     bool
	returnCount int
	// whether the connection costs by the byte, nil until the app says so
	metered *bool
	// what the app may show notifications for, nil until the app says so
	notificationsAllowed *sidecarAppNotifications
	// each window's end, by its kind
	windows map[string]time.Time
	// the wakes without an answer, the first to come first (sidecar_app_host_wake.go)
	wakeAsks []*sidecarAppWakeAsk
	services sidecarAppServices
	closed   bool

	// the last pause: when it began, whether the Sidecar may stay through it, and what ends it
	pausedAt    time.Time
	pauseEnded  bool
	memoryShort bool
	pauseId     int
	pauseCancel func()

	sessionId int64
	session   *sidecarAppSession
	// the last snapshot's HelpReasonId, and who was signed in then
	helpReasonId string
	helpPerson   sidecarAppPerson
	// the sign-in whose place the core said is another member's, nil for none. It opens nothing more in this process,
	// which alone remembers it: each start of the app asks the core once
	othersAccount *sidecarAppAccount
	// whose Sidecar the app had last, zero for none yet: a screen may still hold what is theirs
	lastPerson sidecarAppPerson
	// nil while no new sign-in is needed
	signInAsk *sidecarAppSignInAsk
	// the instances something still opens or closes, with how many
	busy map[string]int
	// notified as one of them has nothing more to do there
	freed *connect.Monitor
	// the device client each instance is enrolled under, as last read or written
	enrolled map[string]string
	// who waits for everything to have closed
	closeCalls []SidecarResultCallback

	// the networks that were deleted, by the instance of the state this phone keeps of them, once their files were read
	deletions map[string]*sidecarAppDeletion
	// where the app keeps purchases, nil until it named its network space
	// (sidecar_kept_purchases_erase.go)
	keptPurchases     keptPurchaseStore
	deletionsRead     bool
	deletionListeners *connect.CallbackList[func()]
	// the sign-outs, by the instance of the state (sidecar_app_host_sign_out.go)
	signOuts map[string]*sidecarAppSignOut
	// the sign-in that the app may leave without a question, nil for none (sidecar_app_host_leave.go)
	leavingAccount *sidecarAppAccount

	// what the person was told, by the instance of the state, once its file was read, and what each notice that a wake offered
	// in this process is about, by its key
	told    map[string]*sidecarAppToldRecord
	offered map[string]sidecarAppOffer
	// which notices the person of each state wants, once its file was read, and the phone's clock (sidecar_app_notices.go)
	noticeSettings  map[string]sidecarAppNoticeSettings
	noticeListeners *connect.CallbackList[func()]
	zone            sidecarZone
	// the sessions that work on while the app isn't in front (sidecar_app_host_work.go)
	work sidecarAppWorkState
	// held while told is written down, so an older one never lands on a newer one
	toldLock sync.Mutex

	// what fills in other apps, nil for none, whether the app has read who is signed in, and the deleted networks of which
	// nothing waits there (sidecar_app_host_fill.go)
	fill        *sidecarAppFill
	accountRead bool
	fillErased  map[string]bool
}

// The host of this app's Sidecar, closed until the app reports what opens it. signers may be nil, in which case another
// device approves. The key store is first asked as a Sidecar opens.
func NewSidecarAppHost(settings *SidecarAppHostSettings, keyStore SidecarKeyStore, signers SidecarPresenceSignerSource) *SidecarAppHost {
	return newSidecarAppHost(settings, newSidecarAppPhone(settings, keyStore, signers))
}

func newSidecarAppHost(settings *SidecarAppHostSettings, platform sidecarAppPlatform) *SidecarAppHost {
	pauseKeep := time.Duration(settings.PauseKeepMillis) * time.Millisecond
	if pauseKeep <= 0 {
		pauseKeep = time.Duration(DefaultSidecarAppHostSettings().PauseKeepMillis) * time.Millisecond
	}
	ctx, cancel := context.WithCancel(context.Background())
	self := &SidecarAppHost{
		ctx:         ctx,
		cancel:      cancel,
		platform:    platform,
		pauseKeep:   pauseKeep,
		keepRunning: settings.KeepRunning,
		foreground:  settings.KeepRunning,
		listeners:   connect.NewCallbackList[SidecarAppHostListener](),
		windows:     map[string]time.Time{},
		busy:        map[string]int{},
		freed:       connect.NewMonitor(),
		enrolled:    map[string]string{},

		deletions:         map[string]*sidecarAppDeletion{},
		deletionListeners: connect.NewCallbackList[func()](),
		signOuts:          map[string]*sidecarAppSignOut{},

		told:    map[string]*sidecarAppToldRecord{},
		offered: map[string]sidecarAppOffer{},

		noticeSettings:  map[string]sidecarAppNoticeSettings{},
		noticeListeners: connect.NewCallbackList[func()](),
		work:            sidecarAppWorkState{power: *NewSidecarAppPower()},
	}
	self.snapshot = self.snapshotWithLock()
	setSidecarSignOutAsker(self, true)
	return self
}

// Calls listener after each change of the snapshot, until the answer closes.
func (self *SidecarAppHost) AddListener(listener SidecarAppHostListener) Sub {
	id := self.listeners.Add(listener)
	return newSub(func() { self.listeners.Remove(id) })
}

// Where the host stands now. A report shows in it as soon as the report returns.
func (self *SidecarAppHost) GetSnapshot() *SidecarAppHostSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshot
}

// The Sidecar that a snapshot's session id names, nil once it is no longer open. It ends with its session: never keep it
// past that, and never close it.
func (self *SidecarAppHost) GetSidecar(sessionId int64) *Sidecar {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if session := self.session; session != nil && session.shown && session.id == sessionId {
		return session.role.sidecar()
	}
	return nil
}

// Whether the session is still open. It is exact at once when the sign-in ends or the shell closes, before a listener
// hears of it.
func (self *SidecarAppHost) IsOpen(sessionId int64) bool {
	return self.GetSidecar(sessionId) != nil
}

// --- what the app reports ---

// The app's shell, which decides whether a Sidecar may run and shows the app's. Another one, for another Api, takes its
// place; nil closes the Sidecar.
func (self *SidecarAppHost) SetShell(shell *SidecarShellViewController) {
	if shell == nil {
		self.setShell(nil)
		return
	}
	self.setShell(shell)
}

func (self *SidecarAppHost) setShell(shell sidecarAppShell) {
	func() {
		self.signInLock.Lock()
		defer self.signInLock.Unlock()
		last, lastSub := self.shell, self.shellSub
		self.shell, self.shellSub = shell, nil
		if lastSub != nil {
			lastSub.Close()
		}
		if shell != nil {
			self.shellSub = shell.AddListener(&sidecarAppShellListener{host: self})
		}
		self.update(func() {
			if last != nil {
				self.step(func() { last.AttachSidecar(nil) })
			}
			self.attached = shell
			if session := self.session; session != nil && session.shown && session.kindId == sidecarAppSessionApp {
				self.attachWithLock(session.role.sidecar())
			}
		})
	}()
	self.SignInChanged()
}

type sidecarAppShellListener struct {
	host *SidecarAppHost
}

// See SidecarShellListener.
func (self *sidecarAppShellListener) ShellChanged() {
	self.host.SignInChanged()
}

// The device of the network signed in, nil for none.
func (self *SidecarAppHost) SetDevice(device Device) {
	func() {
		self.signInLock.Lock()
		defer self.signInLock.Unlock()
		if self.device != device {
			self.endSignInWithLock()
		}
		self.device = device
	}()
	if device != nil {
		go trace(func() { self.followKeptPurchases(device.GetNetworkSpace()) })
	}
	self.SignInChanged()
}

// Reads the shell and the device's sign-in again: at each sign-in, sign-out and change of the credential. A sign-out
// has closed the Sidecar when this returns.
func (self *SidecarAppHost) SignInChanged() {
	self.signInLock.Lock()
	defer self.signInLock.Unlock()
	gateOpen := self.shell != nil && self.shell.IsOpen()
	account := self.platform.account(self.device)
	known := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return account.sameSignIn(self.account)
	}()
	place := sidecarAppPlace{}
	if !known && account != nil && !account.namesNobody() {
		place = self.platform.place(account)
	}
	if account != nil && !account.sameSignIn(self.signInAccount) {
		self.followSignInWithLock(account)
	}
	self.update(func() {
		self.gateOpen = gateOpen
		self.account = account
		if ask := self.signInAsk; ask != nil {
			// a sign-in that was added renews the credential
			self.signInAsk = &sidecarAppSignInAsk{account: ask.account, actId: ask.actId}
		}
		if !known {
			self.placeWithLock(place)
		}
	})
}

// Takes where the state of this sign-in's person is.
func (self *SidecarAppHost) placeWithLock(place sidecarAppPlace) {
	signOut := self.signOutWithLock()
	self.place = place
	if signOut != nil && signOut.asked && !signOut.begun && signOut.record.instance != place.instance {
		// the state of an earlier build isn't this person's: their sign-out goes on in their own place
		delete(self.signOuts, signOut.record.instance)
		signOut.record.instance = place.instance
		self.signOuts[place.instance] = signOut
	}
	if _, ok := self.enrolled[place.instance]; !ok && place.instance != "" {
		self.enrolled[place.instance] = place.enrolledUnder
	}
}

// Whether the app is in front. A picker or another app over it counts as leaving. With KeepRunning, leaving changes
// nothing, and coming back tries again what was refused.
func (self *SidecarAppHost) SetForeground(on bool) {
	self.update(func() {
		cameBack := on && !self.inFront
		self.inFront = on
		if self.keepRunning {
			if cameBack {
				self.retryWithLock()
			}
			return
		}
		if self.foreground == on {
			return
		}
		self.foreground = on
		self.endPauseTimerWithLock()
		if !on {
			self.pausedAt, self.pauseEnded, self.memoryShort = self.platform.now(), false, false
			pauseId := self.pauseId
			self.pauseCancel = self.platform.after(self.pauseKeep, func() {
				self.update(func() {
					if self.pauseId == pauseId {
						self.pauseEnded = true
					}
				})
			})
			return
		}
		// the timer stands still while the OS holds the process, so the time away is measured too
		if self.pauseEnded || self.pauseKeep <= sidecarAppElapsed(self.pausedAt, self.platform.now()) {
			self.closeSessionWithLock()
		}
		// what was refused is tried again each time the person comes back
		self.retryWithLock()
	})
}

// Whether the phone has no network at all, as the OS says it. An app that never reports it is taken to have one: a
// set-up without an answer is then asked again after a while.
func (self *SidecarAppHost) SetOffline(offline bool) {
	self.update(func() {
		if self.offline && !offline {
			self.returnCount += 1
			if ask := self.signInAsk; ask != nil && ask.actId == "" {
				// the server could not be asked
				self.signInAsk = &sidecarAppSignInAsk{account: ask.account}
			}
		}
		self.offline = offline
	})
}

// Whether what this phone or computer is connected over costs by the byte, as the OS says it: true for mobile data, a
// hotspot or a Low Data Mode connection. The app reports it at its start and at each change. A move of the storage to
// our servers then waits, or asks (SidecarStorageMoveViewController.UseMobileData); on a phone that never reports it, it
// waits too.
func (self *SidecarAppHost) SetMetered(metered bool) {
	self.update(func() {
		self.metered = &metered
		if session := self.session; session != nil {
			role := session.role
			self.step(func() { role.setMetered(metered) })
		}
	})
}

// The person touched the app: counts as a use of the open Sidecar's keychain, and opens one that the core closed because
// nobody used it for a while. An app calls it for each touch and key press, on any thread; most of them cost a lock.
func (self *SidecarAppHost) Used() {
	self.update(func() {
		session := self.session
		if !self.foreground || session == nil || session.kindId != sidecarAppSessionApp || session.core == nil ||
			session.core.stateId == SidecarAppHostLocked {
			return
		}
		if session.idle || session.usedAt.IsZero() || sidecarAppUseInterval <= sidecarAppElapsed(session.usedAt, self.platform.now()) {
			self.useWithLock(session)
		}
	})
}

// Uses the session's keychain. A use that is refused, or not answered, shows as such an unlock does.
func (self *SidecarAppHost) useWithLock(session *sidecarAppSession) {
	if session.using {
		return
	}
	session.using, session.usedAt = true, self.platform.now()
	session.useId += 1
	useId := session.useId
	self.platform.after(sidecarAppUnlockWait, func() {
		self.update(func() {
			if session.using && session.useId == useId && session.idle {
				// the screen stood until now, and nothing on it can be read
				locked := *session.core
				locked.stateId, locked.reasonId = SidecarAppHostLocked, ""
				session.core, session.idle, session.using = &locked, false, false
				session.unlockId += 1
				session.unlock, session.unlockRefusal = sidecarAppUnlockLate, nil
			}
		})
	})
	role := session.role
	self.step(func() {
		role.use(func(result *SidecarResult, err error) {
			self.read(session, func() {
				if session.useId != useId || !session.using {
					return
				}
				session.using = false
				if refusal := sidecarAppRefusalOf(result, err); refusal != nil {
					session.unlockId += 1
					session.unlock, session.unlockRefusal = sidecarAppUnlockFailed, refusal
				}
			})
		})
	})
}

// "Try again": asks once more for what was refused or never answered, an open, an enrollment or an unlock. It repeats
// nothing that is under way or that succeeded. An app whose phone can still be locked reports SetUserUnlocked first.
func (self *SidecarAppHost) Retry() {
	self.update(func() {
		if self.foreground {
			self.retryWithLock()
		}
	})
}

func (self *SidecarAppHost) retryWithLock() {
	self.retryErasesWithLock()
	self.retrySignOutsWithLock()
	if ask := self.signInAsk; ask != nil && ask.failed {
		self.signInAsk = &sidecarAppSignInAsk{account: ask.account, actId: ask.actId}
	}
	session := self.session
	if session == nil {
		return
	}
	if session.openRefusal != nil {
		// another session opens in its place
		self.closeSessionWithLock()
		return
	}
	if session.enrollRefusal != nil {
		session.enrollAnew()
	}
	if session.unlock == sidecarAppUnlockFailed || session.unlock == sidecarAppUnlockLate {
		session.unlock, session.unlockRefusal = sidecarAppUnlockNone, nil
	}
	if session.idle {
		self.useWithLock(session)
	}
	if session.logWaited != 0 {
		session.endLogWait()
		self.step(session.role.askLog)
	}
}

// The time from then to now by whichever clock moved more: one of them stands still while the phone sleeps.
func sidecarAppElapsed(then time.Time, now time.Time) time.Duration {
	if then.IsZero() {
		return 0
	}
	return max(now.Sub(then), now.Round(0).Sub(then.Round(0)))
}

// Whether the phone was unlocked since it started, so that its files and keys can be read. This isn't the lock screen.
func (self *SidecarAppHost) SetUserUnlocked(unlocked bool) {
	if unlocked {
		self.readDeletions()
	}
	self.update(func() {
		self.unlocked = unlocked
	})
}

// A window the OS granted the app in the background, a SidecarAppWindow* value, for budgetMillis; 0 ends it.
func (self *SidecarAppHost) SetWindow(kindId string, budgetMillis int64) {
	self.update(func() {
		switch kindId {
		case SidecarAppWindowFill, SidecarAppWindowSearch, SidecarAppWindowWake, SidecarAppWindowSend:
		default:
			return
		}
		if budgetMillis <= 0 {
			delete(self.windows, kindId)
			return
		}
		self.windows[kindId] = self.platform.now().Add(time.Duration(budgetMillis) * time.Millisecond)
		if session := self.session; session != nil && session.idle {
			// a message came for it, or a fill asks
			self.useWithLock(session)
		}
	})
}

// The clock was set, or the phone woke: the device's forwarding and the open Sidecar read it again, so nothing that
// ended while it slept stays open (UI-HANDOFF.md 4.3).
func (self *SidecarAppHost) CheckClock() {
	device := func() Device {
		self.signInLock.Lock()
		defer self.signInLock.Unlock()
		return self.device
	}()
	self.update(func() {
		if device != nil {
			self.step(func() { self.platform.checkDeviceClock(device) })
		}
		if session := self.session; self.foreground && session != nil && session.mayRun() {
			self.step(session.role.checkClock)
		}
	})
}

// The device is short of memory: an AI model on it that no run uses is let go, and a paused Sidecar closes now. The next run
// loads its model again. A Mac's app tells this too, and its Sidecar stays open.
func (self *SidecarAppHost) LowMemory() {
	self.update(func() {
		if session := self.session; session != nil && session.role != nil {
			self.step(session.role.freeModels)
		}
		if !self.foreground {
			self.pauseWorkWithLock(SidecarAppWorkOs)
			self.pauseEnded, self.memoryShort = true, true
		}
	})
}

// What runs a service's or a cloud's sign-in page for the app's Sidecar, nil for none (SidecarConnectHost).
func (self *SidecarAppHost) SetConnectHost(connectHost SidecarConnectHost) {
	self.serve(func(services *sidecarAppServices) { services.connectHost = connectHost })
}

// What keeps the keys of the person's own cloud machines in the phone's hardware, nil for none (SidecarCloudKeyHost).
func (self *SidecarAppHost) SetCloudKeyHost(cloudKeyHost SidecarCloudKeyHost) {
	self.serve(func(services *sidecarAppServices) { services.cloudKeyHost = cloudKeyHost })
}

// What opens the hidden web views that Go apps are built and run in, nil for none (GoAppEngineHost).
func (self *SidecarAppHost) SetGoAppEngineHost(engineHost GoAppEngineHost) {
	self.serve(func(services *sidecarAppServices) { services.goAppEngines, services.goAppsDownload = engineHost, false })
}

// What opens the folders of the phone that the person gives to their agents, nil for none (SidecarGivenFolderHost).
func (self *SidecarAppHost) SetGivenFolderHost(folderHost SidecarGivenFolderHost) {
	self.serve(func(services *sidecarAppServices) { services.givenFolders = folderHost })
}

// Shows nothing of Go apps in this app, also of those on the person's other devices: the pages of Go apps, their logs and
// what the compiler keeps read as unavailable, none can be made, FileEditorView.CanBuildGoApp stays false, and an engine that
// SetGoAppEngineHost gives is not used. For a build that comes without them, which calls it once, as it starts: a page that
// is open keeps what it opened with. A request to publish still comes to the approvals, as from any other device.
func (self *SidecarAppHost) SetGoAppsHidden(hidden bool) {
	self.serve(func(services *sidecarAppServices) { services.goAppsHidden = hidden })
}

// The engine that runs the person's local models in the app (NewSidecarLocalEngine), nil for none. Set as the app starts,
// so each Sidecar the host opens has it before a run can ask for it.
func (self *SidecarAppHost) SetLocalInferenceHost(localEngine SidecarLocalInferenceHost) {
	self.serve(func(services *sidecarAppServices) { services.localEngine = localEngine })
}

// What the check of automatic approvals runs on in the app (NewSidecarSafetyChecker), nil for none: every request then asks
// the person, and the page of Automatic approvals says so. Set as the app starts, beside SetLocalInferenceHost.
func (self *SidecarAppHost) SetSafetyClassifierHost(safetyCheck SidecarSafetyClassifierHost) {
	self.serve(func(services *sidecarAppServices) { services.safetyCheck = safetyCheck })
}

// What has the system ask the person for this Mac's own unlock and its approval key, nil for none (SidecarPersonUnlock). A
// Mac app sets it once, as it starts. A phone app sets none: its own key approves.
func (self *SidecarAppHost) SetPersonUnlock(personUnlock SidecarPersonUnlock) {
	setSidecarPersonUnlock(personUnlock)
}

// The person's language, a BCP 47 tag, as the app starts and at each change of it: disclosures are read in it.
func (self *SidecarAppHost) SetLocale(languageTag string) {
	self.serve(func(services *sidecarAppServices) { services.locale = languageTag })
}

// Each one the host opens has them before a screen has it.
func (self *SidecarAppHost) serve(change func(services *sidecarAppServices)) {
	self.update(func() {
		change(&self.services)
		self.serveWithLock()
	})
}

// Ends the host for good. The Sidecar closes and keeps its state.
func (self *SidecarAppHost) Close() {
	setSidecarSignOutAsker(self, false)
	self.setShell(nil)
	self.update(func() {
		self.closed = true
		self.endPauseTimerWithLock()
	})
	self.cancel()
}

// Close, and answers once, on a Go thread, when every Sidecar this host opened has closed and its state directory is
// free: Ok, and at once where none was open. For the end of an app, which waits for it with a bound of its own.
func (self *SidecarAppHost) CloseWithCallback(callback SidecarResultCallback) {
	self.Close()
	if callback == nil {
		return
	}
	self.update(func() { self.closeCalls = append(self.closeCalls, callback) })
}

// Tells who waits for the end once nothing opens or closes any more. An opening counts too: it closes when it is open.
func (self *SidecarAppHost) endWithLock() {
	if !self.closed || self.session != nil || 0 < len(self.busy) {
		return
	}
	calls := self.closeCalls
	self.closeCalls = nil
	for _, call := range calls {
		self.step(func() { call.Result(sidecarResultOf("", nil), nil) })
	}
}

// Whether the open Sidecar has work that ending the app now would cut: an agent's turn. Mail that is on its way goes on
// by itself at the next start. Asked, not told: the snapshot says nothing of it.
func (self *SidecarAppHost) IsBusy() bool {
	return self.askRole(sidecarAppRole.busy)
}

// Whether quitting the app now loses an enclave that is being made in the person's own cloud: from its evidence until it
// is let in and set up, also while it waits for an Owner or Admin. It is the one thing a Mac app asks about before it
// quits (owner decision 1260). Anything else goes on, or says that it stopped, at the next start.
func (self *SidecarAppHost) QuitLosesEnclave() bool {
	return self.askRole(sidecarAppRole.losesEnclave)
}

// Whether quitting the app now stops a mail that this computer itself is sending: it then waits until the app runs
// again. A Mac app says so in the question before it quits (owner decision 1319).
func (self *SidecarAppHost) QuitStopsMail() bool {
	return self.askRole(sidecarAppRole.stopsMail)
}

// Asks the open Sidecar, with no lock held; false for none.
func (self *SidecarAppHost) askRole(ask func(role sidecarAppRole) bool) bool {
	role := func() sidecarAppRole {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.session == nil {
			return nil
		}
		return self.session.role
	}()
	if role == nil {
		return false
	}
	answer, _ := traceWithReturn(func() bool { return ask(role) })
	return answer
}

func (self *SidecarAppHost) endPauseTimerWithLock() {
	self.pauseId += 1
	if self.pauseCancel != nil {
		self.pauseCancel()
		self.pauseCancel = nil
	}
}

// --- deciding ---

// Takes one report, decides, and lets what follows from it go out.
func (self *SidecarAppHost) update(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
	self.followWorkWithLock()
	self.endSendWindowWithLock()
	self.endWakesWithLock()
	self.reconcileWithLock()
	if self.followWakeAsksWithLock() {
		// what it ran for has ended
		self.reconcileWithLock()
	}
	self.answerWakesWithLock()
	self.followFillWithLock()
	self.eraseWithLock()
	self.followSignOutsWithLock()
	self.askSignInWithLock()
	self.helpWithLock()
	self.endWithLock()
	if snapshot := self.snapshotWithLock(); *snapshot != *self.snapshot {
		snapshot.Version += 1
		self.snapshot = snapshot
		self.step(self.tell)
	}
	if !self.stepping && 0 < len(self.steps) {
		self.stepping = true
		go self.run()
	}
}

// Whether Support needs the form that works without a Sidecar, and why. While the Sidecar is on its way the last answer
// stands, for the same person.
func (self *SidecarAppHost) helpWithLock() {
	session := self.session
	if session != nil && session.kindId != sidecarAppSessionApp {
		session = nil
	}
	stateId, reasonId, _ := self.stateWithLock(session)
	person := sidecarAppPerson{}
	if self.account != nil {
		person = self.account.person()
	}
	switch {
	case stateId == SidecarAppHostUnavailable,
		stateId == SidecarAppHostUnenrolled && (reasonId == SidecarAppHostSessionEnded || reasonId == SidecarAppHostKeyStoreLost):
		self.helpReasonId = reasonId
	case stateId == SidecarAppHostLocked, stateId == SidecarAppHostRevoked:
		self.helpReasonId = stateId
	case person == self.helpPerson &&
		(stateId == SidecarAppHostPaused || stateId == SidecarAppHostStarting || stateId == SidecarAppHostUnenrolled):
	default:
		self.helpReasonId = ""
	}
	self.helpPerson = person
}

// Adds one call to go out after those before it. stateLock is held.
func (self *SidecarAppHost) step(call func()) {
	self.steps = append(self.steps, call)
}

func (self *SidecarAppHost) run() {
	for {
		steps := func() []func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			steps := self.steps
			self.steps = nil
			self.stepping = 0 < len(steps)
			return steps
		}()
		if len(steps) == 0 {
			return
		}
		for _, step := range steps {
			trace(step)
		}
	}
}

func (self *SidecarAppHost) tell() {
	for _, listener := range self.listeners.Get() {
		trace(listener.HostChanged)
	}
}

func (self *SidecarAppHost) reconcileWithLock() {
	kindId := self.wantedWithLock()
	if session := self.session; session != nil && (session.kindId != kindId || !session.account.sameSignIn(self.account)) {
		self.closeSessionWithLock()
		// another sign-in starts from its own standing
		kindId = self.wantedWithLock()
	}
	if kindId == "" {
		return
	}
	if self.session == nil {
		self.sessionId += 1
		self.session = &sidecarAppSession{
			id: self.sessionId, account: self.account, kindId: kindId, instance: self.place.instance, grants: map[string]*sidecarAppGrant{},
		}
	}
	self.openWithLock()
	self.followWithLock()
}

// What is to be open now, "" for nothing.
func (self *SidecarAppHost) wantedWithLock() string {
	switch {
	case self.closed || !self.gateOpen || !self.unlocked || self.account == nil || self.account.namesNobody() ||
		self.othersAccount.sameSignIn(self.account) || self.endedWithLock() || self.signedOutWithLock():
		return ""
	case self.foreground, self.pausesWithLock():
		return sidecarAppSessionApp
	case !self.enrolledHereWithLock():
		// a window is no time to set the device up, and there is nothing yet to fill, search or wake
		return ""
	}
	for _, kindId := range []string{SidecarAppWindowFill, SidecarAppWindowSearch, SidecarAppWindowWake} {
		if self.hasWindowWithLock(kindId) {
			return kindId
		}
	}
	return ""
}

// Whether the app's Sidecar stays, paused, while the person is away. A window it serves holds it to the window's end. A
// search takes its place, but not that of a session at work: the next one comes.
func (self *SidecarAppHost) pausesWithLock() bool {
	session := self.session
	if session == nil || session.kindId != sidecarAppSessionApp || session.role == nil && !session.opening ||
		self.memoryShort || self.hasWindowWithLock(SidecarAppWindowSearch) && self.work.stateId != SidecarAppWorkRunning {
		return false
	}
	return !self.pauseEnded || 0 < len(session.grants)
}

func (self *SidecarAppHost) hasWindowWithLock(kindId string) bool {
	_, ok := self.windowWithLock(kindId)
	return ok
}

// Whether this sign-in's device set the person's sidecar up here.
func (self *SidecarAppHost) enrolledHereWithLock() bool {
	return self.enrolled[self.place.instance] == self.account.clientId
}

// Whether the open Sidecar runs for the window kindId.
func (self *SidecarAppHost) servesWithLock(kindId string) bool {
	session := self.session
	if session == nil || !session.shown || !self.hasWindowWithLock(kindId) {
		return false
	}
	if session.kindId == SidecarAppWindowSearch {
		// it runs the core, which is all a wake asks for
		return kindId == SidecarAppWindowSearch || kindId == SidecarAppWindowWake
	}
	grant := session.grants[kindId]
	return grant != nil && grant.end != nil
}

// Opens what is wanted once nothing else has its state directory.
func (self *SidecarAppHost) openWithLock() {
	session := self.session
	if session.role != nil || session.opening || session.openRefusal != nil || 0 < self.busy[session.instance] {
		return
	}
	session.opening = true
	self.busy[session.instance] += 1
	account, instance := session.account, session.instance
	if self.place.unclaimed {
		go func() {
			place, err := traceWithReturnError(func() (sidecarAppPlace, error) { return self.platform.claim(account) })
			self.update(func() { self.claimedWithLock(session, place, err) })
		}()
		return
	}
	go func() {
		role, err := traceWithReturnError(func() (sidecarAppRole, error) {
			return self.platform.open(account, instance, session.kindId)
		})
		self.update(func() { self.openedWithLock(session, role, err) })
	}()
}

// The place that was unclaimed is this person's, or they have another. The session opens there next.
func (self *SidecarAppHost) claimedWithLock(session *sidecarAppSession, place sidecarAppPlace, err error) {
	self.freeWithLock(session.instance)
	session.opening = false
	switch {
	case self.session != session:
		// closed since
	case err != nil:
		session.openRefusal = &sidecarAppRefusal{message: err.Error()}
	default:
		self.placeWithLock(place)
		session.instance = place.instance
	}
}

func (self *SidecarAppHost) openedWithLock(session *sidecarAppSession, role sidecarAppRole, err error) {
	self.freeWithLock(session.instance)
	session.opening = false
	if self.session != session {
		// closed while it opened
		if err == nil {
			self.closeRoleWithLock(session.instance, role)
		}
		return
	}
	if err != nil {
		session.openRefusal = &sidecarAppRefusal{message: err.Error()}
		return
	}
	if owner := role.sidecar(); owner != nil {
		owner.leftByOthers = self.eachLeftStorage
	}
	session.role = role
	// whose it is comes first
	self.step(func() { role.listen(func() { self.read(session, nil) }) })
	self.step(func() { self.read(session, nil) })
}

// Hands the Sidecar over to what it was opened for.
func (self *SidecarAppHost) showWithLock(session *sidecarAppSession) {
	session.shown = true
	if metered := self.metered; metered != nil {
		role := session.role
		self.step(func() { role.setMetered(*metered) })
	}
	if session.kindId != sidecarAppSessionApp {
		if until, ok := self.windowWithLock(session.kindId); ok && session.kindId != SidecarAppWindowSearch {
			// it opened paused, and runs for the fill or the wake alone
			self.grantWithLock(session, session.kindId, until)
		}
		return
	}
	self.serveWithLock()
	self.attachWithLock(session.role.sidecar())
}

func (self *SidecarAppHost) serveWithLock() {
	if session := self.session; session != nil && session.shown && session.kindId == sidecarAppSessionApp {
		role, services := session.role, self.services
		self.step(func() { role.serve(services) })
	}
}

// Shows the app's Sidecar in the shell, nil for none.
func (self *SidecarAppHost) attachWithLock(owner *Sidecar) {
	if shell := self.attached; shell != nil {
		self.step(func() { shell.AttachSidecar(owner) })
	}
}

// Reads the core's state again, and takes it together with what set says, nil for nothing. For a step, an answer or
// the core's own event: never under stateLock.
func (self *SidecarAppHost) read(session *sidecarAppSession, set func()) {
	session.readLock.Lock()
	defer session.readLock.Unlock()
	core := session.role.core()
	self.update(func() {
		if self.session != session {
			// of a Sidecar that has closed since
			return
		}
		if core.closed {
			// another session opens in its place
			self.closeSessionWithLock()
			return
		}
		mine, known := core.isFor(session.account)
		if known && !mine {
			self.othersAccount = session.account
		} else if set != nil {
			set()
		}
		if self.othersAccount.sameSignIn(session.account) {
			// it closes, and nothing it said is kept under this sign-in
			return
		}
		session.unlocking = core.opening
		session.idle = core.idle && session.unlock != sidecarAppUnlockFailed && session.core != nil &&
			session.core.stateId != SidecarAppHostLocked
		if session.idle {
			return
		}
		if core.start == SidecarNetworkStartReturn && (session.core == nil || session.core.start != SidecarNetworkStartReturn) {
			// it started its network on a client of the account's, and the device's own takes over again
			session.enrollTried, session.enrollRefusal = false, nil
		}
		session.core = &core
		switch {
		case core.start == SidecarNetworkStartReturn:
			session.returns = true
		case session.returns && core.enrolled && core.start != SidecarNetworkStartAsked && !core.settingUp &&
			(core.stateId == SidecarAppHostOffline || core.stateId == SidecarAppHostOnline):
			session.returns = false
			self.sessionId += 1
			session.id = self.sessionId
		}
		switch {
		case mine:
			session.openRefusal = nil
			if !session.shown {
				self.showWithLock(session)
			}
			self.lastPerson = session.account.person()
			if core.parentClientId != "" {
				self.setEnrolledWithLock(session.instance, core.parentClientId)
			}
		case !session.shown && core.stateId != SidecarAppHostLocked && core.stateId != SidecarAppHostUnenrolled:
			// it is open and names nobody: "Try again" opens it anew
			session.openRefusal = &sidecarAppRefusal{}
		}
		if core.stateId != SidecarAppHostUnenrolled && core.start != SidecarNetworkStartReturn && self.enrolledHereWithLock() {
			// one that asks for its own client back runs meanwhile, and asks again after a refusal
			session.enrollRefusal = nil
		}
		if core.stateId != SidecarAppHostLocked {
			session.unlock, session.unlockRefusal = sidecarAppUnlockNone, nil
		}
	})
}

func (self *SidecarAppHost) setEnrolledWithLock(instance string, clientId string) {
	if self.enrolled[instance] == clientId {
		return
	}
	self.enrolled[instance] = clientId
	self.step(func() { self.platform.setEnrolledUnder(instance, clientId) })
}

// Tells the app's open Sidecar what changed around it, and starts the unlock or the enrollment its state asks for. A
// paused one is asked nothing.
func (self *SidecarAppHost) followWithLock() {
	session := self.session
	self.followWakeGrantWithLock(session)
	if session.kindId != sidecarAppSessionApp {
		return
	}
	session.account = self.account
	role, device := session.role, self.account.device
	if self.foreground && session.core != nil && session.core.stateId == SidecarAppHostLocked && session.unlock == sidecarAppUnlockNone {
		session.unlock = sidecarAppUnlockAsked
		session.unlockId += 1
		unlockId := session.unlockId
		self.platform.after(sidecarAppUnlockWait, func() {
			self.update(func() {
				if session.unlock == sidecarAppUnlockAsked && session.unlockId == unlockId {
					session.unlock = sidecarAppUnlockLate
				}
			})
		})
		self.step(func() {
			role.unlock(func(result *SidecarResult, err error) {
				self.read(session, func() {
					if session.unlockId == unlockId {
						session.unlock, session.unlockRefusal = sidecarAppUnlockFailed, sidecarAppRefusalOf(result, err)
					}
				})
			})
		})
	}
	if !session.mayRun() {
		return
	}
	if self.foreground && session.forwarding != device {
		// the same sign-in can move to another device object
		session.forwarding = device
		self.step(func() { role.setForwardingDevice(device) })
	}
	if on := self.foreground; session.foreground != on {
		session.foreground = on
		session.endLogWait()
		self.step(func() { role.setForeground(on) })
		if on {
			// the member's switches may have moved on another device
			session.wakes.held = nil
			self.step(role.checkClock)
			self.step(func() { self.read(session, nil) })
		} else {
			self.endSeenWithLock(session)
		}
	}
	for _, kindId := range []string{SidecarAppWindowFill, SidecarAppWindowWake, SidecarAppWindowSend, sidecarAppWindowWork} {
		until, open := self.windowWithLock(kindId)
		held := session.grants[kindId]
		switch {
		case held == nil && open && !self.foreground && self.enrolledHereWithLock():
			self.grantWithLock(session, kindId, until)
		case held != nil && (!open || self.foreground):
			self.endGrantWithLock(session, kindId)
			if self.pauseEnded && !self.foreground && len(session.grants) == 0 {
				self.closeSessionWithLock()
				return
			}
		}
	}
	if !self.foreground {
		return
	}
	self.waitForLogWithLock(session)
	self.followWakesWithLock(session)
	self.followSeenWithLock(session)
	if session.enrollRefusal != nil && (session.enrollRefusedOffline && session.core.stateId == SidecarAppHostOnline ||
		session.asksAgain() && !self.offline && session.enrollReturnCount != self.returnCount) {
		// the refusal was the network's, which is back. A core that was never set up doesn't say so
		session.enrollAnew()
	}
	if !session.enrollTried && !session.enrolling && self.enrollsWithLock(session) {
		if session.idle {
			// it goes on once the keychain is open
			self.useWithLock(session)
			return
		}
		session.enrollTried, session.enrolling, session.enrollReturnCount = true, true, self.returnCount
		session.endEnrollWait()
		self.step(func() {
			role.enroll(device, func(result *SidecarResult, err error) {
				self.read(session, func() {
					session.enrolling = false
					session.enrollRefusal = sidecarAppRefusalOf(result, err)
					if session.enrollRefusal != nil && session.enrollRefusal.code == SidecarErrorOtherMember {
						// the Sidecar closes, whatever its state: what it holds is the other person's
						self.othersAccount = session.account
						return
					}
					session.enrollRefusedOffline = session.core.stateId == SidecarAppHostOffline
					// any other code is the server's own refusal
					session.enrollUnanswered = session.enrollRefusal != nil && (session.enrollRefusal.code == SidecarErrorNoAnswer ||
						session.enrollRefusal.code == SidecarErrorServerUntrusted ||
						session.enrollRefusal.code == "" && (self.offline || session.enrollReturnCount != self.returnCount))
					switch {
					case session.enrollRefusal == nil:
						self.setEnrolledWithLock(session.instance, session.account.clientId)
					case session.asksAgain():
						self.enrollLaterWithLock(session)
					}
				})
			})
		})
	}
}

// Counts how long the log that was never read is waited for, once for each wait.
func (self *SidecarAppHost) waitForLogWithLock(session *sidecarAppSession) {
	if session.core == nil || !session.core.logUnread {
		if session.logCounted == session.logWaitId {
			session.endLogWait()
		}
		return
	}
	if session.logCounted == session.logWaitId {
		return
	}
	session.logCounted = session.logWaitId
	waitId := session.logWaitId
	for _, wait := range []time.Duration{sidecarAppLogWaitOffline, sidecarAppLogWait} {
		self.platform.after(wait, func() {
			self.update(func() {
				if session.logWaitId == waitId {
					session.logWaited = wait
				}
			})
		})
	}
}

// Sets up again after a while. A phone without a network waits for one instead, and one in the background for the person.
func (self *SidecarAppHost) enrollLaterWithLock(session *sidecarAppSession) {
	session.enrollAgainIn = min(max(2*session.enrollAgainIn, sidecarAppEnrollAgainMin), sidecarAppEnrollAgainMax)
	ended := false
	cancel := self.platform.after(session.enrollAgainIn, func() {
		self.update(func() {
			if !ended && self.session == session && !self.offline {
				session.enrollTried = false
			}
		})
	})
	session.enrollAgainCancel = func() {
		ended = true
		cancel()
	}
}

// Whether the core's state asks for an enrollment: before its first, where a new pairing mends it, and where it is
// still another sign-in's.
func (self *SidecarAppHost) enrollsWithLock(session *sidecarAppSession) bool {
	if self.signOutWithLock() != nil {
		// after a sign-out the core is as before its first enrollment
		return false
	}
	otherSignIn := self.enrolled[session.instance] != session.account.clientId
	if session.core.start == SidecarNetworkStartAsked {
		// only a client of the account's own starts a network, and goes on with it whoever signed in again
		otherSignIn = false
	}
	switch session.core.stateId {
	case SidecarAppHostUnenrolled:
		switch session.core.reasonId {
		case "", SidecarAppHostExpired, SidecarAppHostRefused, SidecarAppHostParentLost:
			return true
		case SidecarAppHostSessionEnded:
			// the person ended this sign-in's
			return otherSignIn
		}
		// a lost key store waits for the person, and so does a reason this build doesn't know
		return false
	case SidecarAppHostOffline, SidecarAppHostOnline:
		return otherSignIn || session.core.start == SidecarNetworkStartReturn
	}
	return false
}

// Asks who can sign in again as soon as only that mends the state, each time the person comes back to it and at each
// change of the credential: a guest may have added a sign-in since.
func (self *SidecarAppHost) askSignInWithLock() {
	stateId, reasonId, _ := self.stateWithLock(self.session)
	needed := reasonId == SidecarAppHostPersonUnknown || stateId == SidecarAppHostWaiting && reasonId == SidecarWaitingRemoved
	if reasonId == SidecarAppHostSessionEnded {
		// an earlier sign-in's end is mended by this one's enrollment, which is under way
		needed = self.enrolledHereWithLock()
	}
	if !needed || !self.foreground {
		self.signInAsk = nil
		return
	}
	ask := self.signInAsk
	if ask == nil || !ask.account.sameSignIn(self.account) {
		ask = &sidecarAppSignInAsk{account: self.account}
		self.signInAsk = ask
	}
	if ask.asked {
		return
	}
	ask.asked = true
	self.step(func() {
		self.platform.readGuest(ask.account.device, func(guest bool, err error) {
			self.update(func() {
				switch {
				case err != nil:
					ask.failed = true
				case guest:
					ask.actId = SidecarAppHostActAddSignIn
				default:
					ask.actId = SidecarAppHostActSignInAgain
				}
			})
		})
	})
}

func (self *SidecarAppHost) grantWithLock(session *sidecarAppSession, kindId string, until time.Time) {
	budget := until.Sub(self.platform.now())
	if budget <= 0 {
		return
	}
	if kindId == sidecarAppWindowWork {
		// the host ends it, since the app may still give more time (BeginWork)
		budget = self.work.began.Add(sidecarAppWorkMax).Sub(self.platform.now())
	}
	role, grant, ownModels := session.role, &sidecarAppGrant{until: until}, self.work.ownModels
	session.grants[kindId] = grant
	self.step(func() {
		var end func()
		if kindId == sidecarAppWindowWork {
			end = role.workOn(budget, ownModels)
		} else {
			end = role.grant(kindId, budget)
		}
		self.update(func() { grant.end = end })
	})
}

func (self *SidecarAppHost) endGrantWithLock(session *sidecarAppSession, kindId string) {
	grant := session.grants[kindId]
	delete(session.grants, kindId)
	// after the step that asked for it
	self.step(func() { grant.end() })
}

// Ends the session, whatever of it is still to answer. Its state stays on the phone.
func (self *SidecarAppHost) closeSessionWithLock() {
	session := self.session
	if session == nil {
		return
	}
	self.session = nil
	session.endEnrollWait()
	session.wakes.endWait()
	self.endSeenWithLock(session)
	if session.role == nil {
		return
	}
	if session.kindId == sidecarAppSessionApp {
		self.attachWithLock(nil)
	}
	self.closeRoleWithLock(session.instance, session.role)
}

func (self *SidecarAppHost) closeRoleWithLock(instance string, role sidecarAppRole) {
	self.busy[instance] += 1
	self.step(func() {
		role.close(func() {
			self.update(func() { self.freeWithLock(instance) })
		})
	})
}

// Whether anything has the state in instance: what opens, closes, erases or reads it, or the Sidecar that is open in it. That
// one still runs for a moment after the server ended its sign-in, until the app lets go of the device.
func (self *SidecarAppHost) inUseWithLock(instance string) bool {
	return 0 < self.busy[instance] || self.session != nil && self.session.role != nil && self.session.instance == instance
}

func (self *SidecarAppHost) freeWithLock(instance string) {
	self.busy[instance] -= 1
	if self.busy[instance] <= 0 {
		delete(self.busy, instance)
		self.freed.NotifyAll()
	}
}

// --- the snapshot ---

// The snapshot as it is now, with the version of the last one.
func (self *SidecarAppHost) snapshotWithLock() *SidecarAppHostSnapshot {
	snapshot := &SidecarAppHostSnapshot{Work: self.workSnapshotWithLock()}
	if self.snapshot != nil {
		snapshot.Version = self.snapshot.Version
		if *snapshot.Work == *self.snapshot.Work {
			// the snapshots are compared by what this points to
			snapshot.Work = self.snapshot.Work
		}
	}
	session := self.session
	for kindId, sessionId := range map[string]*int64{
		SidecarAppWindowFill:   &snapshot.FillSessionId,
		SidecarAppWindowSearch: &snapshot.SearchSessionId,
		SidecarAppWindowWake:   &snapshot.WakeSessionId,
	} {
		if self.servesWithLock(kindId) {
			*sessionId = session.id
		}
	}
	if session != nil && session.kindId != sidecarAppSessionApp {
		// a window's: no screen sees it
		session = nil
	}
	if session != nil {
		if session.shown {
			snapshot.SessionId = session.id
			snapshot.NetworkId = session.account.networkId.String()
			snapshot.ClientId = session.account.clientId
			snapshot.Instance = session.instance
		}
		if session.core != nil {
			snapshot.CoreStateId = session.core.stateId
			snapshot.CoreReasonId = session.core.reasonId
			if session.shown {
				snapshot.SidecarId, snapshot.SendingMail = session.core.sidecarId, session.core.sendingMail
				snapshot.SignedOutStorage = session.core.signedOutStorage
			}
		}
	}
	snapshot.StateId, snapshot.ReasonId, snapshot.Message = self.stateWithLock(session)
	snapshot.HelpReasonId, snapshot.Offline = self.helpReasonId, self.offline
	signOut := self.signOutWithLock()
	snapshot.SignedOut = signOut != nil && signOut.record.Done
	switch snapshot.ReasonId {
	case SidecarAppHostOpenFailed, SidecarAppHostEnrollRefused, SidecarAppHostTeamUnpaid, SidecarAppHostKeyStoreFailed, SidecarAppHostNoConnection, SidecarAppHostNoAnswer:
		snapshot.CanRetry = true
	}
	if snapshot.StateId == SidecarAppHostLocked {
		// a page that says "Unlock this device" can always ask again
		snapshot.CanRetry = true
	}
	if self.signInAsk != nil {
		snapshot.SignInActId = self.signInAsk.actId
	}
	switch snapshot.StateId {
	case SidecarAppHostOnline, SidecarAppHostOffline:
		snapshot.Runs, snapshot.Shows = true, true
	case SidecarAppHostPaused, SidecarAppHostStarting:
		// nothing goes blank on the way back
		snapshot.Shows = true
	case SidecarAppHostOff, SidecarAppHostNotSignedIn, SidecarAppHostRevoked:
		snapshot.Forgets = true
	case SidecarAppHostUnenrolled:
		snapshot.Forgets = snapshot.ReasonId == SidecarAppHostSessionEnded
	case SidecarAppHostUnavailable:
		snapshot.Forgets = snapshot.ReasonId == SidecarAppHostPersonUnknown || snapshot.ReasonId == SidecarAppHostOtherSignIn
	}
	if self.lastPersonLeftWithLock() {
		snapshot.Forgets = true
	}
	return snapshot
}

// Whether somebody else has signed in since the app's last Sidecar and has none open yet. One sign-in can follow another
// with nothing between them that a screen would hear.
func (self *SidecarAppHost) lastPersonLeftWithLock() bool {
	return self.account != nil && self.lastPerson != (sidecarAppPerson{}) && self.lastPerson != self.account.person()
}

func (self *SidecarAppHost) stateWithLock(session *sidecarAppSession) (stateId string, reasonId string, message string) {
	switch {
	case self.closed || !self.gateOpen:
		return SidecarAppHostOff, "", ""
	case self.account == nil, self.endedWithLock(), self.signedOutWithLock():
		return SidecarAppHostNotSignedIn, "", ""
	case self.account.namesNobody():
		return SidecarAppHostUnavailable, SidecarAppHostPersonUnknown, ""
	case self.othersAccount.sameSignIn(self.account):
		return SidecarAppHostUnavailable, SidecarAppHostOtherSignIn, ""
	case !self.foreground:
		return SidecarAppHostPaused, "", ""
	case !self.unlocked:
		return SidecarAppHostLocked, "", ""
	case session == nil || session.openRefusal == nil && session.core == nil:
		return SidecarAppHostStarting, "", ""
	case session.openRefusal != nil:
		return SidecarAppHostUnavailable, SidecarAppHostOpenFailed, session.openRefusal.message
	}
	switch start := session.core.start; {
	case session.core.stateId == SidecarAppHostRevoked && session.core.waiting:
		return SidecarAppHostWaiting, session.core.waitingBy, ""
	case session.core.stateId != SidecarAppHostOffline && session.core.stateId != SidecarAppHostOnline:
	case session.core.restore != "":
		// also once it is let in, which its storage doesn't open by
		return SidecarAppHostWaiting, session.core.restore, ""
	case start == SidecarNetworkStartAbsent:
		return SidecarAppHostSetUp, "", ""
	case start == SidecarNetworkStartAsked:
		return SidecarAppHostSetUp, SidecarNetworkStartAsked, ""
	case session.core.waiting:
		return SidecarAppHostWaiting, session.core.waitingBy, ""
	case !session.core.logUnread || start != "":
	case self.offline && sidecarAppLogWaitOffline <= session.logWaited:
		return SidecarAppHostUnavailable, SidecarAppHostNoConnection, ""
	case sidecarAppLogWait <= session.logWaited:
		return SidecarAppHostUnavailable, SidecarAppHostNoAnswer, ""
	default:
		return SidecarAppHostStarting, "", ""
	}
	switch session.core.stateId {
	case SidecarAppHostLocked:
		switch session.unlock {
		case sidecarAppUnlockFailed:
			if refusal := session.unlockRefusal; refusal != nil {
				if refusal.code == sidecarAppCodeLocked {
					return SidecarAppHostLocked, "", ""
				}
				message = refusal.message
			}
			// the phone is unlocked and the keychain isn't: the key store failed, which unlocking again won't mend
			return SidecarAppHostUnavailable, SidecarAppHostKeyStoreFailed, message
		case sidecarAppUnlockAsked:
			return SidecarAppHostStarting, "", ""
		}
		return SidecarAppHostLocked, "", ""
	case SidecarAppHostUnenrolled:
		if refusal := session.enrollRefusal; refusal != nil {
			if refusal.code == SidecarAppHostNotPreview {
				return SidecarAppHostUnavailable, SidecarAppHostNotPreview, refusal.message
			}
			if refusal.code == SidecarErrorTeamUnpaid {
				return SidecarAppHostUnavailable, SidecarAppHostTeamUnpaid, refusal.message
			}
			switch {
			case session.enrollUnanswered && self.offline:
				return SidecarAppHostUnavailable, SidecarAppHostNoConnection, ""
			case session.enrollUnanswered && refusal.code != SidecarErrorServerUntrusted:
				return SidecarAppHostUnavailable, SidecarAppHostNoAnswer, ""
			}
			return SidecarAppHostUnavailable, SidecarAppHostEnrollRefused, refusal.message
		}
		if self.offline && self.enrollsWithLock(session) {
			// said at once: an attempt without a network takes its time to fail
			return SidecarAppHostUnavailable, SidecarAppHostNoConnection, ""
		}
		return SidecarAppHostUnenrolled, session.core.reasonId, ""
	case SidecarAppHostOffline:
		return SidecarAppHostOffline, session.core.reasonId, ""
	case SidecarAppHostOnline:
		return SidecarAppHostOnline, "", ""
	case SidecarAppHostRevoked:
		return SidecarAppHostRevoked, "", ""
	}
	// a newer core's state is never taken for one that lets a screen act
	return SidecarAppHostUnavailable, SidecarAppHostUnknownState, ""
}
