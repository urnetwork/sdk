//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_category_view_controller.go -- one category (DESIGN-UI.md B6): its
// address and the ones before it, its logins, its latest mail, Pause and Burn;
// its new address (B13), a login's new password (B7), and the form that adds a
// login or changes one.
//
//   - A password, a note or a code is read when the person asks to see it, one at
//     a time, and only after they unlocked the device for it (Unlocked), or what
//     holds the vault had them do so. It is never in a snapshot: RevealedText and
//     NewPassword answer it while its screen shows. It is gone after a minute, at
//     Stop, at any change of the book, and with the member. A new password that
//     was asked to be set goes too: what is kept over Stop is what came of it.
//   - One thing is asked for at a time, once, and only the person asks again. What
//     cannot be taken back names what was shown, and does nothing where the
//     category is another by then.
//   - The category is found by any label it had, so it stays on the screen when
//     its address is rotated here or on another device.
//   - What the person types in a login's form stays in the controller, out of the
//     snapshot, until Save or Stop.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The part of a login a person can see (Reveal). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailSecretPassword = "password"
	SidecarMailSecretNotes    = "notes"
	SidecarMailSecretCode     = "code"
)

// How a login stands to the category's address (SidecarMailLogin.Group). Keep
// these untyped so gomobile exports them on every app
// platform.
const (
	// at the category's address now
	SidecarMailLoginCurrent = "current"
	// at an earlier one: its site is still to be told
	SidecarMailLoginEarlier = "earlier"
	// of a burned category or a burned address
	SidecarMailLoginArchived = "archived"
)

// Called when the category changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailCategoryListener interface {
	MailCategoryChanged()
}

// One address of a category.
type SidecarMailCategoryAddress struct {
	Address string `json:"address"`
	Label   string `json:"label"`
	Current bool   `json:"current"`
	// it still receives
	Receives bool `json:"receives"`
	// when it was replaced, and when it stops receiving; 0 for neither
	RotatedMillis int64 `json:"rotated_millis"`
	EndsMillis    int64 `json:"ends_millis"`
}

type SidecarMailCategoryAddressList struct {
	exportedList[*SidecarMailCategoryAddress]
}

func NewSidecarMailCategoryAddressList() *SidecarMailCategoryAddressList {
	return &SidecarMailCategoryAddressList{
		exportedList: *newExportedList[*SidecarMailCategoryAddress](),
	}
}

// One login of a category, without its secrets. Never logged.
type SidecarMailLogin struct {
	// the vault entry's id
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the site's name, "" for one with none, and its first address on the web
	Name     string `json:"name"`
	Url      string `json:"url"`
	Username string `json:"username"`
	Address  string `json:"address"`
	// a SidecarMailLogin* value
	Group       string `json:"group"`
	HasPassword bool   `json:"has_password"`
	HasNotes    bool   `json:"has_notes"`
	HasCode     bool   `json:"has_code"`
	HasPasskey  bool   `json:"has_passkey"`
	// its password can be rotated, while CanEditLogins
	CanRotate bool `json:"can_rotate"`
	// it is of a category, so it can be ended (ReviewEnd)
	CanEnd bool `json:"can_end"`
	// it was last changed
	UpdatedMillis int64 `json:"updated_millis"`
	// what SidecarMailCategoryViewController.ShowCategory takes to open it alone,
	// "" in a category's own list
	PageKey string `json:"page_key"`
}

func (self *SidecarMailLogin) rowKey() string {
	return self.Key
}

func (self *SidecarMailLogin) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailLoginList struct {
	exportedList[*SidecarMailLogin]
}

func NewSidecarMailLoginList() *SidecarMailLoginList {
	return &SidecarMailLoginList{
		exportedList: *newExportedList[*SidecarMailLogin](),
	}
}

// What the person is to unlock the device for. The app shows the system's own
// prompt, once for each Number, and answers with Unlocked.
type SidecarMailUnlock struct {
	// rises with each ask
	Number  int64  `json:"number"`
	EntryId string `json:"entry_id"`
	// the login's site, for the prompt
	Name string `json:"name"`
	// a SidecarMailSecret* value; for SidecarMailSecretEnd the prompt is for the
	// end of the login
	Secret string `json:"secret"`
}

// The part of a login that shows, without its text (RevealedText).
type SidecarMailReveal struct {
	// rises with each reveal, for RevealedText
	Number  int64  `json:"number"`
	EntryId string `json:"entry_id"`
	// a SidecarMailSecret* value
	Secret string `json:"secret"`
	// of the text: loading, content, empty where there is none now, or failed
	Read *SidecarReadState `json:"read"`
	// a code's end, 0 for any other
	ExpiresMillis int64 `json:"expires_millis"`
}

// The form that adds a login or changes one. The app holds what is typed.
type SidecarMailLoginForm struct {
	// "" for a new one
	EntryId string `json:"entry_id"`
	// the address a new one is for: the category's now
	Address string `json:"address"`
	// what the fields begin with
	Name     string `json:"name"`
	Username string `json:"username"`
	// it has a password: a blank field keeps it
	HasPassword bool `json:"has_password"`
	// nil until they are asked for, then content once LoginNotes answers them.
	// They are changed only once the person saw them
	Notes *SidecarReadState `json:"notes"`
	// Save works
	CanSave bool             `json:"can_save"`
	Task    *SidecarMailTask `json:"task"`
}

// A category's new address (B13).
type SidecarMailAddressRotation struct {
	// Rotate works
	CanRotate bool `json:"can_rotate"`
	// an attempt that may have been made, or waits, is asked for again as it was:
	// StopNow is not the person's to change until it ended
	ModeLocked bool             `json:"mode_locked"`
	StopNow    bool             `json:"stop_now"`
	Task       *SidecarMailTask `json:"task"`
	// done: the address before, the one now and the end of the one before, 0 for
	// at once
	PreviousAddress string `json:"previous_address"`
	Address         string `json:"address"`
	EndsMillis      int64  `json:"ends_millis"`
}

// A login's new password (B7).
type SidecarMailPasswordRotation struct {
	EntryId string `json:"entry_id"`
	Name    string `json:"name"`
	// the password drawn: loading, content once it is, failed, or unavailable
	// where this device cannot draw one
	Drawn *SidecarReadState `json:"drawn"`
	// NewPassword answers it. Not after the screen was hidden: a change asked for
	// before that stays with its outcome and without its password, which the login
	// has once it is done
	HasPassword bool `json:"has_password"`
	// rises with each password drawn
	DrawNumber int64 `json:"draw_number"`
	// what it is drawn from
	Length  int  `json:"length"`
	Capital bool `json:"capital"`
	Digits  bool `json:"digits"`
	Symbols bool `json:"symbols"`
	// another can be drawn: not while this one may be in the login
	CanDraw   bool             `json:"can_draw"`
	CanRotate bool             `json:"can_rotate"`
	Task      *SidecarMailTask `json:"task"`
}

// One domain a login's address got mail from.
type SidecarMailUse struct {
	Domain      string `json:"domain"`
	FirstMillis int64  `json:"first_millis"`
	LastMillis  int64  `json:"last_millis"`
}

type SidecarMailUseList struct {
	exportedList[*SidecarMailUse]
}

func NewSidecarMailUseList() *SidecarMailUseList {
	return &SidecarMailUseList{
		exportedList: *newExportedList[*SidecarMailUse](),
	}
}

type SidecarMailCategorySnapshot struct {
	Version int64 `json:"version"`
	// of the book. empty: there is no such category
	Read *SidecarReadState `json:"read"`
	// its label now, and what it is called
	Label string `json:"label"`
	Name  string `json:"name"`
	// a SidecarMailCategory* value, "" until it is read
	State         string `json:"state"`
	CreatedMillis int64  `json:"created_millis"`
	// the address now first, then the ones before it, the last replaced first
	Addresses *SidecarMailCategoryAddressList `json:"addresses"`
	// Pause, Resume, Burn and Rotate address work
	CanManage bool `json:"can_manage"`
	// what the last Pause, Resume or Burn came to
	Task *SidecarMailTask `json:"task"`

	// why the logins cannot be read on this device, "" where they can
	VaultErrorId string                `json:"vault_error_id"`
	LoginList    *SidecarListWindow    `json:"login_list"`
	Logins       *SidecarMailLoginList `json:"logins"`
	// every login, whatever the search shows
	LoginCount int `json:"login_count"`
	// the logins are by when they last changed, the latest first and the archived
	// last, under the headings of LoginDays
	LoginsByGroup bool `json:"logins_by_group"`
	// none while they are not. A day is "" where it is not known when a login
	// changed, and SidecarMailLoginArchived for the last
	LoginDays       *SidecarMailDayList `json:"login_days"`
	CanSearchLogins bool                `json:"can_search_logins"`
	LoginQuery      string              `json:"login_query"`
	CanAddLogin     bool                `json:"can_add_login"`
	CanEditLogins   bool                `json:"can_edit_logins"`
	// why the logins are listed without their secrets, "" where they are not:
	// SidecarMailSecretsInApp. Each still says what it holds, and none is changed
	SecretsBlocked string `json:"secrets_blocked"`

	// nil while nothing is to be unlocked
	Unlock *SidecarMailUnlock `json:"unlock"`
	// nil while nothing shows
	Reveal *SidecarMailReveal `json:"reveal"`
	// nil while the form is closed
	Form *SidecarMailLoginForm `json:"form"`
	// nil while none is open
	AddressRotation  *SidecarMailAddressRotation  `json:"address_rotation"`
	PasswordRotation *SidecarMailPasswordRotation `json:"password_rotation"`
	End              *SidecarMailLoginEnd         `json:"end"`
	// the logins ended in the last 30 days, the last one first: in a category its
	// own, among the logins with no category all there are, and in a login's own
	// page that one
	Trash *SidecarMailTrashedLoginList `json:"trash"`
	// what the last PutBack came to
	TrashTask *SidecarMailTask `json:"trash_task"`
	// where one login's address got mail from, nil while not asked for
	UsedEntryId string              `json:"used_entry_id"`
	UsedRead    *SidecarReadState   `json:"used_read"`
	Used        *SidecarMailUseList `json:"used"`

	// the latest of its inbox, and its unread count, nil where not known
	Mail       *SidecarMailRowList `json:"mail"`
	MailList   *SidecarListWindow  `json:"mail_list"`
	MailRead   *SidecarReadState   `json:"mail_read"`
	MailUnread *SidecarMailCount   `json:"mail_unread"`
}

// The states of a category (SidecarMailCategorySnapshot.State). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarMailCategoryLive   = sidecarDeskCategoryLive
	SidecarMailCategoryPaused = sidecarDeskCategoryPaused
	SidecarMailCategoryBurned = sidecarDeskCategoryBurned
	// no category but logins without one, by the key the home gives: they have no
	// address, no mail, and nothing to pause, burn or rotate but a password. Name is
	// the one login's, "" for all of them
	SidecarMailCategoryLogins = "logins"
)

// Why no secret of a login shows (SecretsBlocked of a category and of a new
// one). Keep it untyped so gomobile exports it on every app platform.
const (
	// this page never holds one (DESIGN.md 18.8): the app shows them
	SidecarMailSecretsInApp = "in_app"
)

// The secrets of one login.
type sidecarDeskSecret struct {
	// "" for none
	text string
	// a code's end, 0 for any other
	expiresMillis int64
}

// A change of a login: what is nil stays as it is.
type sidecarDeskLoginChange struct {
	// "" makes one
	entryId  string
	address  *string
	name     *string
	url      *string
	username *string
	password *string
	notes    *string
}

type sidecarDeskRotated struct {
	address         string
	label           string
	previousAddress string
	endsMillis      int64
}

type sidecarDeskPasswordRules struct {
	length  int
	capital bool
	digits  bool
	symbols bool
}

// The core's names of what a password is drawn from, small letters always.
func (self *sidecarDeskPasswordRules) classes() []string {
	classes := []string{"lowercase"}
	if self.capital {
		classes = append(classes, "uppercase")
	}
	if self.digits {
		classes = append(classes, "digits")
	}
	if self.symbols {
		classes = append(classes, "symbols")
	}
	return classes
}

// What a category reads and changes.
type sidecarMailCategorySource interface {
	readMail(ctx context.Context, request *sidecarDeskMailRequest) (*sidecarDeskMailPage, error)
	// Whether what holds the vault asks the person to unlock it, at each secret
	// that is read. Else the app does. It answers at once.
	unlocksItself() bool
	// One secret of one login, a SidecarMailSecret* value. It may take as long as
	// the person does to unlock it, and ends with ctx.
	readSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error)
	readUses(ctx context.Context, entryId string) ([]*SidecarMailUse, error)
	// Draws a password and keeps nothing.
	drawPassword(ctx context.Context, rules *sidecarDeskPasswordRules) (string, error)
	setCategoryPaused(ctx context.Context, address string, paused bool) error
	burnCategory(ctx context.Context, address string) error
	// Asked again in the same mode, it answers the rotation that stands.
	rotateAddress(ctx context.Context, address string, stopNow bool) (*sidecarDeskRotated, error)
	putLogin(ctx context.Context, change *sidecarDeskLoginChange) error
	// Sets a login's password. The one before goes to the end of its notes after
	// note, and to its history. Asked again with the password that is set, it is
	// done. A refusal is unknown where it may have been set.
	rotatePassword(ctx context.Context, entryId string, password string, note string) error
	// What ending a login will do, and where an act on it that runs is.
	reviewLoginEnd(ctx context.Context, entryId string) (*sidecar.MailLoginEndReview, error)
	// Ends it as the person confirmed that review. The steps come with an error too,
	// where any was made. A refusal is unknown where the act may go on.
	endLogin(ctx context.Context, entryId string, review string) (*sidecar.MailLoginEndState, error)
	// The steps of the act that runs or ran last, empty for none.
	loginEndState(ctx context.Context, entryId string) (*sidecar.MailLoginEndState, error)
	putBackLogin(ctx context.Context, entryId string) error
}

type sidecarMailCategorySettings struct {
	View *sidecarViewSettings
	// The latest messages shown: 3.
	MailCount int
	// From this many logins on they are put in the order of their groups, and from
	// the second they are searched and shown so many at a time (DESIGN-UI.md,
	// Size-adaptive display).
	LoginMediumCount int
	LoginLargeCount  int
	// How long after an answer with no code it is asked for again: 15 s.
	CodeRetryInterval time.Duration
	// How long a secret shows before it hides by itself: 60 s, time to type a long
	// one on another device.
	RevealTimeout time.Duration
	// How long an ask to unlock stands with the screen hidden, as the system's
	// prompt can do, and how long after it what was unlocked can still show: 60 s.
	UnlockTimeout time.Duration
	// How often the steps of a login's end are asked for while it runs: 400 ms.
	EndPollInterval time.Duration
	// A new password's length (DESIGN-UI.md UI-90), and the bounds a person can
	// set: the vault's own.
	PasswordLength    int
	PasswordLengthMin int
	PasswordLengthMax int
}

func defaultSidecarMailCategorySettings() *sidecarMailCategorySettings {
	return &sidecarMailCategorySettings{
		View:              defaultSidecarViewSettings(),
		MailCount:         3,
		LoginMediumCount:  13,
		LoginLargeCount:   101,
		CodeRetryInterval: 15 * time.Second,
		RevealTimeout:     60 * time.Second,
		UnlockTimeout:     60 * time.Second,
		EndPollInterval:   400 * time.Millisecond,
		PasswordLength:    24,
		PasswordLengthMin: 4,
		PasswordLengthMax: 64,
	}
}

type sidecarMailUnlockState struct {
	number  int64
	entryId string
	secret  string
	// for the login's form, else for its card
	form bool
	// for the end of the login, the version of the sheet that was confirmed
	endVersion int64
	// the person did, and the secret did not show since
	granted bool
	// it is dropped from then on, zero for no end
	endsAt time.Time
}

type sidecarMailRevealState struct {
	number        int64
	entryId       string
	secret        string
	read          sidecarRead
	expiresMillis int64
}

type sidecarMailLoginFormState struct {
	entryId     string
	address     string
	name        string
	username    string
	hasPassword bool
	notesAsked  bool
	notes       sidecarRead
	// what is typed can be saved
	complete bool
	task     sidecarMailTask
}

type sidecarMailAddressRotationState struct {
	// the category's as it was opened
	label   string
	address string
	stopNow bool
	task    sidecarMailTask
	rotated *sidecarDeskRotated
}

type sidecarMailPasswordRotationState struct {
	entryId    string
	drawn      sidecarRead
	drawNumber int64
	// the password went with the screen, and what comes of setting it stays
	forgotten bool
	rules     sidecarDeskPasswordRules
	task      sidecarMailTask
}

type sidecarMailCategoryState struct {
	// the label asked for, "" for none yet
	label string
	// of the desk
	bookRead sidecarRead
	book     *sidecarDeskBook
	unread   *sidecarDeskUnread

	task       sidecarMailTask
	logins     sidecarWindow[SidecarMailLogin]
	loginQuery string

	unlock           *sidecarMailUnlockState
	reveal           *sidecarMailRevealState
	form             *sidecarMailLoginFormState
	addressRotation  *sidecarMailAddressRotationState
	passwordRotation *sidecarMailPasswordRotationState
	end              *sidecarMailLoginEndState
	trash            sidecarWindow[SidecarMailTrashedLogin]
	trashTask        sidecarMailTask
	usedEntryId      string
	usedRead         sidecarRead
	used             []*SidecarMailUse

	mailRead sidecarRead
	mail     sidecarWindow[SidecarMailRow]

	// the logins' headings are from it
	today sidecarMailToday
}

// What a person typed in a login's form.
type sidecarMailLoginDraft struct {
	name     string
	username string
	password string
	notes    string
	// the notes were shown, and as they were
	notesShown    bool
	originalNotes string
	// the logins there were as a new one was saved
	known map[string]bool
}

// The attempt to set the password drawn, which newPassword holds and nothing else.
type sidecarMailPasswordAttempt struct {
	entryId string
	// no answer came for it
	uncertain bool
}

// One category. Its methods return at once and are safe for concurrent use.
type SidecarMailCategoryViewController struct {
	*sidecarView[sidecarMailCategoryState]
	source   sidecarMailCategorySource
	desk     *sidecarMailDesk
	settings *sidecarMailCategorySettings

	secretLock sync.Mutex
	// the text that shows, "" for none, by its reveal's number
	revealed       string
	revealedNumber int64
	revealedEnds   time.Time
	loginNotes     string
	// the password drawn, "" for none. Setting it takes a copy, which is gone with
	// the vault's answer
	newPassword string
	// the screen shows, so its secrets are answered
	secretsOpen bool

	// the view's goroutine's own
	revealNumber int64
	revealAsks   sidecarViewAsks
	// what shows hides at its end
	hideWaits    sidecarViewAsks
	dayAsks      sidecarViewAsks
	unlockNumber int64
	notesAsks    sidecarViewAsks
	usesAsks     sidecarViewAsks
	drawAsks     sidecarViewAsks
	endAsks      sidecarViewAsks
	mailAsks     sidecarViewAsks
	mailRevision int64
	mailReading  bool
	mailReadAt   time.Time
	sends        sidecarViewSends
	// counts what is asked, and each move to another category: the answer of an
	// earlier one is dropped
	taskNumber int64
	draft      *sidecarMailLoginDraft
	attempt    *sidecarMailPasswordAttempt
	drawNumber int64
	// rises with each change of what a login's end says
	endVersion int64
	// an act of this controller's runs
	ending      bool
	loginKeeper sidecarRowKeeper[SidecarMailLogin]
	trashKeeper sidecarRowKeeper[SidecarMailTrashedLogin]
	mailKeeper  sidecarRowKeeper[SidecarMailRow]
	loginLimit  int
	showing     bool
	// the desk's count as the last answer came: a book above it was read after
	bookAskCount int64
}

func newSidecarMailCategoryViewController(
	ctx context.Context,
	source sidecarMailCategorySource,
	desk *sidecarMailDesk,
	settings *sidecarMailCategorySettings,
) *SidecarMailCategoryViewController {
	self := &SidecarMailCategoryViewController{
		source:     source,
		desk:       desk,
		settings:   settings,
		loginLimit: settings.LoginLargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailCategoryState{}, sidecarViewHooks[sidecarMailCategoryState]{
		member: desk.source,
		left: func(state *sidecarMailCategoryState) {
			state.bookRead.hidden = SidecarReadNotAllowed
			state.unlock = nil
			self.do(func() {
				self.draft = nil
				self.attempt = nil
			})
		},
		start: self.start,
		stop:  self.stop,
		forget: func(state *sidecarMailCategoryState) {
			self.closeSecrets()
			state.reveal = nil
			state.form = nil
		},
	})
	return self
}

func (self *SidecarMailCategoryViewController) AddListener(listener SidecarMailCategoryListener) Sub {
	return self.listen(listener.MailCategoryChanged)
}

// The category as it is now, whole.
func (self *SidecarMailCategoryViewController) GetSnapshot() *SidecarMailCategorySnapshot {
	return self.GetSnapshotSince(0)
}

// The category as it is now, its rows as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailCategoryViewController) GetSnapshotSince(version int64) *SidecarMailCategorySnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := now.snapshot(self.settings)
	snapshot.Version = nowVersion
	var heldLogins *sidecarWindow[SidecarMailLogin]
	var heldMail *sidecarWindow[SidecarMailRow]
	if held != nil {
		heldLogins = &held.logins
		heldMail = &held.mail
	}
	snapshot.LoginList = sidecarListWindowOf(&now.logins, heldLogins, func(row *SidecarMailLogin) {
		snapshot.Logins.Add(row)
	})
	snapshot.MailList = sidecarListWindowOf(&now.mail, heldMail, func(row *SidecarMailRow) {
		snapshot.Mail.Add(row)
	})
	return snapshot
}

// Shows a category, by any of its labels, or logins with no category, by the key
// the home gives (SidecarMailLogin.PageKey, SidecarBurnerHomeSnapshot.AddLoginKey).
func (self *SidecarMailCategoryViewController) ShowCategory(label string) {
	self.do(func() {
		if label == "" || self.current().label == label {
			return
		}
		self.taskNumber += 1
		self.loginLimit = self.settings.LoginLargeCount - 1
		self.mailRevision = 0
		self.draft = nil
		self.attempt = nil
		self.ending = false
		self.clearSecrets()
		self.dropAsks()
		self.change(func(state *sidecarMailCategoryState) {
			*state = sidecarMailCategoryState{label: label, bookRead: state.bookRead, book: state.book, unread: state.unread}
		})
		self.followDesk()
	})
}

// Pauses the category's address or resumes it, where it is not so already: mail
// to one that is paused is refused.
func (self *SidecarMailCategoryViewController) SetPaused(paused bool) {
	self.do(func() {
		category := self.manageable()
		if category == nil || paused == (category.state == sidecarDeskCategoryPaused) {
			return
		}
		address := category.label
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			state.task = task
		}, func(ctx context.Context) error {
			return self.source.setCategoryPaused(ctx, address, paused)
		}, nil)
	})
}

// Burns the category for good: the person confirmed it for the one with this
// label, which is the category's now.
func (self *SidecarMailCategoryViewController) Burn(label string) {
	self.do(func() {
		category := self.manageable()
		if category == nil || category.label != label {
			return
		}
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			state.task = task
		}, func(ctx context.Context) error {
			return self.source.burnCategory(ctx, label)
		}, nil)
	})
}

// What the last Pause, Resume, Burn or PutBack came to was seen.
func (self *SidecarMailCategoryViewController) DismissTask() {
	self.do(func() {
		self.change(func(state *sidecarMailCategoryState) {
			if !state.task.running() {
				state.task = sidecarMailTask{}
			}
			if !state.trashTask.running() {
				state.trashTask = sidecarMailTask{}
			}
		})
	})
}

// The person's time zone, by its IANA name and its offset from UTC now, which
// counts where the name is not known. Set it before Start, and as it changes.
func (self *SidecarMailCategoryViewController) SetTimeZone(name string, offsetSeconds int) {
	zone := sidecarZoneOf(name, offsetSeconds)
	self.do(func() {
		self.change(func(state *sidecarMailCategoryState) {
			state.today.zone = zone
		})
		if self.showing {
			self.followDay()
		}
	})
}

// Shows the logins whose name, address or username match alone; "" for all.
func (self *SidecarMailCategoryViewController) SearchLogins(query string) {
	self.do(func() {
		self.loginLimit = self.settings.LoginLargeCount - 1
		self.change(func(state *sidecarMailCategoryState) {
			state.loginQuery = strings.TrimSpace(query)
		})
		self.workOutLogins()
	})
}

func (self *SidecarMailCategoryViewController) LoadMoreLogins() {
	self.do(func() {
		if self.current().logins.hasOlder {
			self.loginLimit += self.settings.LoginLargeCount - 1
			self.workOutLogins()
		}
	})
}

// Shows a login's password, notes or code, a SidecarMailSecret* value, in place
// of the one that shows. Asked for what shows already, it hides it.
func (self *SidecarMailCategoryViewController) Reveal(entryId string, secret string) {
	entryId = idTextOf(entryId)
	self.do(func() {
		if reveal := self.current().reveal; reveal != nil && reveal.entryId == entryId && reveal.secret == secret && !reveal.read.failed {
			self.hide()
			return
		}
		self.hide()
		if self.showing && self.reveals(entryId, secret) && self.takeUnlock(entryId, secret, false) {
			self.reveal(entryId, secret)
		}
	})
}

func (self *SidecarMailCategoryViewController) reveal(entryId string, secret string) {
	self.revealNumber += 1
	number := self.revealNumber
	self.change(func(state *sidecarMailCategoryState) {
		state.reveal = &sidecarMailRevealState{number: number, entryId: entryId, secret: secret}
	})
	self.readReveal(0)
}

func (self *SidecarMailCategoryViewController) HideReveal() {
	self.do(self.closeReveal)
}

func (self *SidecarMailCategoryViewController) closeReveal() {
	self.hide()
	if unlock := self.current().unlock; unlock != nil && !unlock.form {
		self.setUnlock(nil)
	}
}

// What came of the system's prompt for the snapshot's Unlock with this number:
// whether the person unlocked the device. A device with no lock to ask for counts
// as unlocked. It may come while the prompt hides the screen.
func (self *SidecarMailCategoryViewController) Unlocked(number int64, ok bool) {
	self.do(func() {
		unlock := self.current().unlock
		if unlock == nil || unlock.number != number || unlock.granted {
			return
		}
		if !ok {
			self.setUnlock(nil)
			return
		}
		granted := *unlock
		granted.granted = true
		granted.endsAt = time.Now().Add(self.settings.UnlockTimeout)
		self.setUnlock(&granted)
		self.useUnlock()
	})
}

func (self *SidecarMailCategoryViewController) endUnlock(endsAt time.Time) {
	unlock := *self.current().unlock
	unlock.endsAt = endsAt
	self.setUnlock(&unlock)
}

func (self *SidecarMailCategoryViewController) setUnlock(unlock *sidecarMailUnlockState) {
	self.change(func(state *sidecarMailCategoryState) {
		state.unlock = unlock
	})
}

// Takes the unlock there is for a secret, which is for one look, and says whether
// it can be read. Without one it asks the person, and Unlocked goes on.
func (self *SidecarMailCategoryViewController) takeUnlock(entryId string, secret string, form bool) bool {
	if self.source.unlocksItself() {
		return true
	}
	if unlock := self.current().unlock; unlock != nil && unlock.granted && time.Now().Before(unlock.endsAt) &&
		unlock.entryId == entryId && unlock.secret == secret && unlock.form == form {
		self.setUnlock(nil)
		return true
	}
	self.unlockNumber += 1
	self.setUnlock(&sidecarMailUnlockState{
		number: self.unlockNumber, entryId: entryId, secret: secret, form: form,
	})
	return false
}

// Goes on with what was unlocked, once its screen shows. A form that went with the
// screen has to be opened again, and does not ask twice.
func (self *SidecarMailCategoryViewController) useUnlock() {
	unlock := self.current().unlock
	switch {
	case unlock == nil || !unlock.granted || !self.showing:
	case !time.Now().Before(unlock.endsAt):
		self.setUnlock(nil)
	case unlock.form:
		if form := self.current().form; form != nil && form.entryId == unlock.entryId {
			self.showLoginNotes()
		}
	case unlock.secret == SidecarMailSecretEnd:
		self.endUnlocked(unlock)
	case self.reveals(unlock.entryId, unlock.secret) && self.takeUnlock(unlock.entryId, unlock.secret, false):
		self.reveal(unlock.entryId, unlock.secret)
	}
}

// The text that shows, for the reveal with number; "" for another, for a code
// that ended and while the screen is hidden. Read it to draw it and to copy it,
// mark a copy as sensitive, and keep it nowhere.
func (self *SidecarMailCategoryViewController) RevealedText(number int64) string {
	if !self.checkMember() {
		return ""
	}
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	if !self.secretsOpen || number != self.revealedNumber ||
		!self.revealedEnds.IsZero() && !time.Now().Before(self.revealedEnds) {
		return ""
	}
	return self.revealed
}

// Shows the domains a login's address got mail from.
func (self *SidecarMailCategoryViewController) ShowUses(entryId string) {
	entryId = idTextOf(entryId)
	self.do(func() {
		if self.login(entryId) == nil {
			return
		}
		self.change(func(state *sidecarMailCategoryState) {
			state.usedEntryId = entryId
			state.usedRead = sidecarRead{}
			state.used = nil
		})
		sidecarViewAsk(self.sidecarView, &self.usesAsks, func(ctx context.Context) ([]*SidecarMailUse, error) {
			return self.source.readUses(ctx, entryId)
		}, func(uses []*SidecarMailUse, err error) {
			self.change(func(state *sidecarMailCategoryState) {
				if err != nil {
					state.usedRead.fail(err, time.Time{})
					return
				}
				state.usedRead.answer(len(uses) == 0)
				state.used = uses
			})
		})
	})
}

func (self *SidecarMailCategoryViewController) HideUses() {
	self.do(self.closeUses)
}

func (self *SidecarMailCategoryViewController) closeUses() {
	self.usesAsks.drop()
	self.change(func(state *sidecarMailCategoryState) {
		state.usedEntryId = ""
		state.usedRead = sidecarRead{}
		state.used = nil
	})
}

// Reads everything again, for the person's Retry or pull.
func (self *SidecarMailCategoryViewController) Refresh() {
	self.do(func() {
		self.desk.retry()
		self.mailRevision = 0
		self.readMail()
	})
}

func (self *SidecarMailCategoryViewController) start() {
	self.showing = true
	self.followDay()
	self.openSecrets()
	if unlock := self.current().unlock; unlock != nil && !unlock.granted {
		if time.Now().Before(unlock.endsAt) {
			self.endUnlock(time.Time{})
		} else {
			self.setUnlock(nil)
		}
	}
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
	self.followEnd()
}

func (self *SidecarMailCategoryViewController) followDay() {
	sidecarMailFollowDay(self.sidecarView, &self.dayAsks, func(state *sidecarMailCategoryState) *sidecarMailToday { return &state.today })
}

func (self *SidecarMailCategoryViewController) stop() {
	self.showing = false
	self.draft = nil
	if unlock := self.current().unlock; unlock != nil && !unlock.granted {
		// the system's prompt may be what hides the screen
		self.endUnlock(time.Now().Add(self.settings.UnlockTimeout))
	}
	if self.mailReading || self.current().mailRead.failed {
		self.mailReading = false
		self.mailRevision = 0
	}
	if used := self.current().usedRead; !used.answered && !used.failed {
		// its read ended with the screen, and is asked for again
		self.closeUses()
	}
	if rotation := self.current().passwordRotation; rotation != nil {
		switch rotation.task.state {
		case SidecarMailTaskRunning, SidecarMailTaskUnknown:
			// the person is still to learn whether it was set, but the password is gone
			self.changePasswordRotation(func(rotation *sidecarMailPasswordRotationState) {
				rotation.forgotten = true
			})
		default:
			// nothing was set, or it is in the login
			self.attempt = nil
			self.change(func(state *sidecarMailCategoryState) {
				state.passwordRotation = nil
			})
		}
	}
}

// Answers secrets from now, unless the screen was hidden again meanwhile: Stop
// clears them on its caller's thread, before the goroutine hears of it.
func (self *SidecarMailCategoryViewController) openSecrets() {
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	self.workLock.Lock()
	defer self.workLock.Unlock()
	self.secretsOpen = self.started
}

// Clears every secret the app can ask for, on any goroutine, and answers none
// more until the screen shows again.
func (self *SidecarMailCategoryViewController) closeSecrets() {
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	self.clearSecretsWithLock()
	self.secretsOpen = false
}

// Clears every secret the app can ask for.
func (self *SidecarMailCategoryViewController) clearSecrets() {
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	self.clearSecretsWithLock()
}

func (self *SidecarMailCategoryViewController) clearSecretsWithLock() {
	self.revealed = ""
	self.revealedNumber = 0
	self.revealedEnds = time.Time{}
	self.loginNotes = ""
	self.newPassword = ""
}

func (self *SidecarMailCategoryViewController) dropAsks() {
	for _, asks := range []*sidecarViewAsks{&self.revealAsks, &self.hideWaits, &self.notesAsks, &self.usesAsks, &self.drawAsks, &self.endAsks, &self.mailAsks} {
		asks.drop()
	}
}

// Takes what the desk says now.
func (self *SidecarMailCategoryViewController) followDesk() {
	desk := self.desk.current()
	before := self.current()
	self.change(func(state *sidecarMailCategoryState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		state.unread = desk.unread
	})
	if before.book != desk.book {
		// what shows may be another's by now, or changed
		self.hide()
		self.checkOpen()
	}
	self.checkNewLogin(desk.bookAnswerCount)
	self.workOutLogins()
	self.useUnlock()
	self.readMail()
}

// Closes what is open of a login or an address that is not there any more.
func (self *SidecarMailCategoryViewController) checkOpen() {
	state := self.current()
	category := state.category()
	if form := state.form; form != nil && !form.task.running() && form.task.state != SidecarMailTaskDone &&
		(category == nil || form.entryId != "" && self.login(form.entryId) == nil) {
		self.closeForm()
	}
	if rotation := state.passwordRotation; rotation != nil && !rotation.task.running() && self.login(rotation.entryId) == nil {
		self.closePasswordRotation()
	}
	if state.usedEntryId != "" && self.login(state.usedEntryId) == nil {
		self.closeUses()
	}
	self.checkEnd()
	if category != nil {
		self.checkRotation(category)
	}
}

// The category that shows, by the book read last, nil for none.
func (self *sidecarMailCategoryState) category() *sidecarDeskCategory {
	switch {
	case self.label == "" || self.book == nil || self.book.misses(sidecarDeskPartBook):
		return nil
	case sidecarMailLoginsKeyed(self.label):
		return self.book.keyedLogins(self.label)
	case self.book.misses(sidecarDeskPartCategories):
		return nil
	}
	return self.book.category(self.label)
}

// What the book says is what stands now, as far as this device knows.
func (self *sidecarMailCategoryState) current() bool {
	return self.bookRead.answered && !self.bookRead.failed && !self.bookRead.offline
}

func (self *sidecarMailCategoryState) busy() bool {
	return self.task.running() || self.trashTask.running() || self.form != nil && self.form.task.running() ||
		self.end != nil && self.end.task.running() ||
		self.addressRotation != nil && self.addressRotation.task.running() ||
		self.passwordRotation != nil && self.passwordRotation.task.running()
}

func (self *sidecarMailCategoryState) canManage() bool {
	category := self.category()
	return category != nil && self.current() && !self.busy() && category.state != sidecarDeskCategoryBurned &&
		category.state != SidecarMailCategoryLogins
}

// The logins can be read and changed on this device.
func (self *sidecarMailCategoryState) vaultOpen() bool {
	return self.book != nil && !self.book.misses(sidecarDeskPartVault)
}

// The category, where it can be changed now, else nil.
func (self *SidecarMailCategoryViewController) manageable() *sidecarDeskCategory {
	if state := self.current(); state.canManage() {
		return state.category()
	}
	return nil
}

// A login of the category, nil for none.
func (self *SidecarMailCategoryViewController) login(entryId string) *sidecarDeskSite {
	return self.current().login(entryId)
}

func (self *sidecarMailCategoryState) login(entryId string) *sidecarDeskSite {
	category := self.category()
	if category == nil || entryId == "" || !self.vaultOpen() {
		return nil
	}
	for _, site := range category.sites {
		if site.entryId == entryId {
			return site
		}
	}
	return nil
}

// Asks for one thing: nothing else runs while it does, and nothing secret shows.
// set puts the task where it shows; done runs once it is done.
func (self *SidecarMailCategoryViewController) ask(
	set func(state *sidecarMailCategoryState, task sidecarMailTask),
	write func(ctx context.Context) error,
	done func(err error),
) {
	self.taskNumber += 1
	number := self.taskNumber
	self.hide()
	self.change(func(state *sidecarMailCategoryState) {
		set(state, sidecarMailTask{state: SidecarMailTaskRunning})
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(answered bool, err error) {
		if number != self.taskNumber || errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.change(func(state *sidecarMailCategoryState) {
			set(state, sidecarMailTaskOf(err))
		})
		if done != nil {
			done(err)
		}
		// what stands is the book's to say, whatever came of it
		self.bookAskCount = self.desk.current().bookAskCount
		self.desk.readBook()
	})
}

// Whether a login has the secret, and it may show.
func (self *SidecarMailCategoryViewController) reveals(entryId string, secret string) bool {
	state := self.current()
	site := state.login(entryId)
	if site == nil || !state.current() || state.busy() || state.book.secretsBlocked != "" {
		return false
	}
	switch secret {
	case SidecarMailSecretPassword:
		return site.hasPassword
	case SidecarMailSecretNotes:
		return site.hasNotes
	case SidecarMailSecretCode:
		return site.hasCode && !site.burned && state.category().state != sidecarDeskCategoryBurned
	}
	return false
}

func (self *SidecarMailCategoryViewController) hide() {
	self.revealAsks.drop()
	self.hideWaits.drop()
	func() {
		self.secretLock.Lock()
		defer self.secretLock.Unlock()
		self.revealed = ""
		self.revealedNumber = 0
		self.revealedEnds = time.Time{}
	}()
	self.change(func(state *sidecarMailCategoryState) {
		state.reveal = nil
	})
}

// Reads what the reveal is of, after a wait.
func (self *SidecarMailCategoryViewController) readReveal(wait time.Duration) {
	shown := self.current().reveal
	if shown == nil {
		// Stop cleared it
		return
	}
	reveal := *shown
	sidecarViewAskOnce(self.sidecarView, &self.revealAsks, func(ctx context.Context) (*sidecarDeskSecret, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		return self.source.readSecret(ctx, reveal.entryId, reveal.secret)
	}, func(secret *sidecarDeskSecret, err error) {
		if !self.reveals(reveal.entryId, reveal.secret) || err != nil && SidecarUnlockKindOf(sidecarMailErrorIdOf(err)) == SidecarUnlockKindQuiet {
			self.hide()
			return
		}
		if err != nil {
			self.change(func(state *sidecarMailCategoryState) {
				if state.reveal != nil {
					next := reveal
					next.read.fail(err, time.Time{})
					state.reveal = &next
				}
			})
			return
		}
		ends := time.Time{}
		if 0 < secret.expiresMillis {
			ends = time.UnixMilli(secret.expiresMillis)
		}
		func() {
			self.secretLock.Lock()
			defer self.secretLock.Unlock()
			self.revealed = secret.text
			self.revealedNumber = reveal.number
			self.revealedEnds = ends
		}()
		self.change(func(state *sidecarMailCategoryState) {
			if state.reveal != nil {
				next := reveal
				next.read.answer(secret.text == "")
				next.expiresMillis = secret.expiresMillis
				state.reveal = &next
			}
		})
		timeout := self.settings.RevealTimeout
		switch {
		case reveal.secret != SidecarMailSecretCode:
		case !self.source.unlocksItself():
			// the next one, as this one ends
			wait := self.settings.CodeRetryInterval
			if !ends.IsZero() {
				wait = time.Until(ends)
			}
			self.readReveal(wait)
		case !ends.IsZero():
			// the next one would ask the person again
			timeout = min(timeout, time.Until(ends))
		}
		if !self.hideWaits.asking() {
			sidecarViewAsk(self.sidecarView, &self.hideWaits, func(ctx context.Context) (bool, error) {
				return true, sidecarViewWait(ctx, timeout)
			}, func(waited bool, err error) {
				self.hide()
			})
		}
	})
}

// Works out the logins that show.
func (self *SidecarMailCategoryViewController) workOutLogins() {
	state := self.current()
	category := state.category()
	trash := state.trashRows()
	trashWindow := self.trashKeeper.keep(&state.trash, trash, len(trash))
	if category == nil || !state.vaultOpen() {
		self.change(func(state *sidecarMailCategoryState) {
			state.logins = sidecarWindow[SidecarMailLogin]{}
			state.trash = trashWindow
		})
		return
	}
	large := self.settings.LoginLargeCount <= len(category.sites)
	query := ""
	if large {
		query = strings.ToLower(state.loginQuery)
	}
	sites := make([]*sidecarDeskSite, 0, len(category.sites))
	for _, site := range category.sites {
		if query == "" || strings.Contains(strings.ToLower(site.name()), query) || strings.Contains(strings.ToLower(site.address), query) ||
			strings.Contains(strings.ToLower(site.username), query) {
			sites = append(sites, site)
		}
	}
	if self.settings.LoginMediumCount <= len(category.sites) {
		slices.SortStableFunc(sites, func(a *sidecarDeskSite, b *sidecarDeskSite) int {
			archivedA := category.groupOf(a) == SidecarMailLoginArchived
			archivedB := category.groupOf(b) == SidecarMailLoginArchived
			switch {
			case archivedA == archivedB:
				return cmp.Compare(b.updatedMillis, a.updatedMillis)
			case archivedA:
				return 1
			}
			return -1
		})
	}
	count := len(sites)
	if large {
		sites = sites[:min(count, self.loginLimit)]
	}
	rows := make([]*SidecarMailLogin, 0, len(sites))
	for _, site := range sites {
		rows = append(rows, state.book.loginRow(site, category.groupOf(site)))
	}
	window := self.loginKeeper.keep(&state.logins, rows, count)
	self.change(func(state *sidecarMailCategoryState) {
		state.logins = window
		state.trash = trashWindow
	})
}

// A login as a row, without its secrets. group is a SidecarMailLogin* value.
func (self *sidecarDeskBook) loginRow(site *sidecarDeskSite, group string) *SidecarMailLogin {
	row := &SidecarMailLogin{
		Key:           site.entryId,
		Name:          site.name(),
		Username:      sidecarMailLine(site.username),
		Address:       site.address,
		Group:         group,
		HasPassword:   site.hasPassword,
		HasNotes:      site.hasNotes,
		HasCode:       site.hasCode && group != SidecarMailLoginArchived,
		HasPasskey:    site.hasPasskey,
		CanRotate:     group != SidecarMailLoginArchived && site.hasPassword && self.secretsBlocked == "",
		CanEnd:        self.categoryOf(site.address) != nil,
		UpdatedMillis: site.updatedMillis,
	}
	if 0 < len(site.urls) {
		row.Url = sidecarMailLine(site.urls[0])
	}
	return row
}

// A SidecarMailLogin* value for a login of the category.
func (self *sidecarDeskCategory) groupOf(site *sidecarDeskSite) string {
	switch {
	case site.burned || self.state == sidecarDeskCategoryBurned:
		return SidecarMailLoginArchived
	case self.currentAddress != "" && site.address != "" && !strings.EqualFold(site.address, self.currentAddress):
		return SidecarMailLoginEarlier
	}
	return SidecarMailLoginCurrent
}

// Reads the category's latest mail, where it shows and the mail changed since.
func (self *SidecarMailCategoryViewController) readMail() {
	revision := self.desk.current().inboxRevision
	category := self.current().category()
	if !self.showing || category == nil || category.state == SidecarMailCategoryLogins || revision == self.mailRevision {
		return
	}
	self.mailRevision = revision
	self.mailReading = true
	label := category.label
	sidecarViewAsk(self.sidecarView, &self.mailAsks, func(ctx context.Context) (*sidecarDeskMailPage, error) {
		return self.source.readMail(ctx, &sidecarDeskMailRequest{
			folder: SidecarMailFolderInbox, category: label, limit: self.settings.MailCount,
		})
	}, func(page *sidecarDeskMailPage, err error) {
		self.mailReading = false
		if err != nil {
			hidden := false
			self.change(func(state *sidecarMailCategoryState) {
				hidden = state.mailRead.fail(err, self.mailReadAt)
				if hidden {
					state.mail = sidecarWindow[SidecarMailRow]{}
				}
			})
			return
		}
		self.mailReadAt = time.Now()
		state := self.current()
		rows := []*SidecarMailRow{}
		for _, mail := range page.mails[:min(len(page.mails), self.settings.MailCount)] {
			rows = append(rows, sidecarMailRowOf(mail, sidecarMailScope{folder: SidecarMailFolderInbox, category: label}, state.book))
		}
		window := self.mailKeeper.keep(&state.mail, rows, len(rows))
		self.change(func(state *sidecarMailCategoryState) {
			sidecarReadAnswered(state, func(state *sidecarMailCategoryState) *sidecarRead { return &state.mailRead }, self.mailReadAt, func() bool {
				state.mail = window
				return len(rows) == 0
			})
		})
	})
}

// The category's addresses: the one now, then the ones before, the last replaced
// first.
func (self *sidecarDeskCategory) addressList() []*SidecarMailCategoryAddress {
	addresses := []*SidecarMailCategoryAddress{}
	for _, address := range self.history {
		addresses = append(addresses, &SidecarMailCategoryAddress{
			Address:       address.address,
			Label:         address.label,
			Current:       address.current,
			Receives:      address.state == sidecarDeskCategoryLive && self.state == sidecarDeskCategoryLive,
			RotatedMillis: address.rotatedMillis,
			EndsMillis:    address.endsMillis,
		})
	}
	if len(addresses) == 0 {
		// a source that does not tell the ones before
		if self.currentAddress != "" {
			addresses = append(addresses, &SidecarMailCategoryAddress{
				Address: self.currentAddress, Label: self.label, Current: true, Receives: self.state == sidecarDeskCategoryLive,
			})
		}
		return addresses
	}
	slices.SortStableFunc(addresses, func(a *SidecarMailCategoryAddress, b *SidecarMailCategoryAddress) int {
		switch {
		case a.Current != b.Current:
			if a.Current {
				return -1
			}
			return 1
		case a.RotatedMillis < b.RotatedMillis:
			return 1
		case b.RotatedMillis < a.RotatedMillis:
			return -1
		}
		return 0
	})
	return addresses
}

// The snapshot but for its version and its rows.
// See SidecarMailCategorySnapshot.LoginDays.
func (self *sidecarMailCategoryState) loginDay(login *SidecarMailLogin) string {
	switch {
	case login.Group == SidecarMailLoginArchived:
		return SidecarMailLoginArchived
	case login.UpdatedMillis <= 0:
		return ""
	}
	return self.today.day(login.UpdatedMillis)
}

func (self *sidecarMailCategoryState) snapshot(settings *sidecarMailCategorySettings) *SidecarMailCategorySnapshot {
	snapshot := &SidecarMailCategorySnapshot{
		Read:        self.bookRead.snapshot(),
		Label:       self.label,
		Name:        self.label,
		Addresses:   NewSidecarMailCategoryAddressList(),
		Task:        self.task.snapshot(),
		Logins:      NewSidecarMailLoginList(),
		LoginDays:   NewSidecarMailDayList(),
		LoginQuery:  self.loginQuery,
		Trash:       NewSidecarMailTrashedLoginList(),
		TrashTask:   self.trashTask.snapshot(),
		End:         self.endOf(),
		UsedEntryId: self.usedEntryId,
		Mail:        NewSidecarMailRowList(),
		MailRead:    self.mailRead.snapshot(),
	}
	snapshot.Trash.addAll(self.trash.rows...)
	if sidecarMailLoginsKeyed(self.label) {
		// said before it is read, and after the login is gone; its key is no name
		snapshot.Name = ""
		snapshot.State = SidecarMailCategoryLogins
	} else if snapshot.Read.State == SidecarReadContent {
		if code, ok := self.book.unavailable[sidecarDeskPartCategories]; ok {
			missing := sidecarRead{failed: true, errorId: code}
			snapshot.Read = missing.snapshot()
		}
	}
	category := self.category()
	if category == nil {
		if snapshot.Read.State == SidecarReadContent {
			snapshot.Read.State = SidecarReadEmpty
		}
		return snapshot
	}
	snapshot.Label = category.label
	snapshot.Name = category.name()
	snapshot.State = category.state
	snapshot.CreatedMillis = category.createdMillis
	for _, address := range category.addressList() {
		snapshot.Addresses.Add(address)
	}
	snapshot.CanManage = self.canManage()
	snapshot.VaultErrorId = self.book.unavailable[sidecarDeskPartVault]
	if self.vaultOpen() {
		snapshot.LoginCount = len(category.sites)
		snapshot.LoginsByGroup = settings.LoginMediumCount <= snapshot.LoginCount
		if snapshot.LoginsByGroup {
			for _, login := range self.logins.rows {
				snapshot.LoginDays.count(self.loginDay(login))
			}
		}
		snapshot.CanSearchLogins = settings.LoginLargeCount <= snapshot.LoginCount
		snapshot.CanAddLogin = self.canAddLogin()
		snapshot.CanEditLogins = self.canEditLogins()
		snapshot.SecretsBlocked = self.book.secretsBlocked
	}
	if category.state != SidecarMailCategoryLogins {
		snapshot.MailUnread = self.unread.ofCategory(category.label)
	}
	if unlock := self.unlock; unlock != nil && !unlock.granted {
		if site := self.login(unlock.entryId); site != nil {
			snapshot.Unlock = &SidecarMailUnlock{Number: unlock.number, EntryId: unlock.entryId, Name: site.name(), Secret: unlock.secret}
		}
	}
	if reveal := self.reveal; reveal != nil {
		snapshot.Reveal = &SidecarMailReveal{
			Number: reveal.number, EntryId: reveal.entryId, Secret: reveal.secret, Read: reveal.read.snapshot(),
			ExpiresMillis: reveal.expiresMillis,
		}
	}
	if self.usedEntryId != "" {
		snapshot.UsedRead = self.usedRead.snapshot()
		snapshot.Used = NewSidecarMailUseList()
		snapshot.Used.addAll(self.used...)
	}
	snapshot.Form = self.formOf()
	snapshot.AddressRotation = self.addressRotationOf()
	snapshot.PasswordRotation = self.passwordRotationOf()
	return snapshot
}
