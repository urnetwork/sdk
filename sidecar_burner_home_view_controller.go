//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_burner_home_view_controller.go -- Burner's home: the indexer's line,
// the inboxes, groups and categories with their unread counts and live codes,
// creating the person's first address, and New inbox (DESIGN-UI.md B1, B2 and
// B9; Q-UI-5, Q-UI-8, Q-UI-82).
//
// The book and the counts are the desk's (sidecar_mail_desk.go), so the way back
// to the home reads nothing that did not change. The home reads the mail's
// status and the one-time codes itself, while it shows.
//
// What the sources did not say is never guessed: a home whose addresses or
// people could not be read asks nobody to create an address, one whose mail is
// on another device says whose, and an indexer whose state is not known offers
// no setup, since a person could buy a second.
//
// Burner is the person's password manager too, so a saved login never leaves the
// home. One under no category has a row of its own, and while mail is off every
// one has: the vault is in the person's mailbox, which stays when mail goes off. A
// network that never had mail has no mailbox, and so no login either.
//
// One-time codes are secrets with a short life: they are held only while the
// screen shows, and one past its end is not in the snapshot.

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// What the home is (SidecarBurnerHomeSnapshot.Body). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// nothing is known yet, or it could not be read: Read says which
	SidecarBurnerHomeNone = ""
	// the lists, with Create your address above them when Create is set
	SidecarBurnerHomeMail = "mail"
	// the mail is on another device, which this one is not paired with: Receiver
	SidecarBurnerHomeElsewhere = "elsewhere"
	// mail is not on for the network: Logins below that line, and none of the
	// lists of mail
	SidecarBurnerHomeOff = "off"
)

// Who can set an indexer up where none stands (SidecarBurnerHomeSnapshot
// .IndexerAsk). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// the person's role is not known, or an indexer stands
	SidecarBurnerAskNone = ""
	// the person can: an Owner or an Admin
	SidecarBurnerAskSetUp = "set_up"
	SidecarBurnerAskAdmin = "ask_admin"
	// where only an Owner can (SidecarMailIndexerSnapshot.ComputerAsk)
	SidecarBurnerAskOwner = "ask_owner"
)

// What became of a new inbox's settings (SidecarNewInbox.Settings). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarNewInboxSettingsNone   = ""
	SidecarNewInboxSettingsSaving = "saving"
	// the inbox stands and its settings were not saved: SaveNewInboxSettings
	SidecarNewInboxSettingsFailed = "failed"
)

// Called when the home changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarBurnerHomeListener interface {
	BurnerHomeChanged()
}

// All inboxes, one of the person's, or a group.
type SidecarBurnerInboxRow struct {
	// the address, "all" for All inboxes
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarMailInbox* value
	Kind string `json:"kind"`
	// "" for All inboxes
	Address string `json:"address"`
	// what it is called, "" for All inboxes
	Name string `json:"name"`
	// nil where it is not known
	Unread *SidecarMailCount `json:"unread"`
	// false: no receiver takes its mail
	Receives bool `json:"receives"`
	// a group's repo, for SidecarMailListViewController.ShowGroup
	RepoId string `json:"repo_id"`
	// a group's people: whether the person is one, the first others by the name
	// before their @, and how many more there are
	You         bool        `json:"you"`
	People      *StringList `json:"people"`
	OthersCount int         `json:"others_count"`
	// the person may add and remove a group's people
	Manages bool `json:"manages"`
}

func (self *SidecarBurnerInboxRow) rowKey() string {
	return self.Key
}

func (self *SidecarBurnerInboxRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarBurnerInboxRowList struct {
	exportedList[*SidecarBurnerInboxRow]
}

func NewSidecarBurnerInboxRowList() *SidecarBurnerInboxRowList {
	return &SidecarBurnerInboxRowList{
		exportedList: *newExportedList[*SidecarBurnerInboxRow](),
	}
}

// One category, with what its logins hold and never their values.
type SidecarBurnerCategoryRow struct {
	// its label
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the address its sites are given now, or its domain where it has none
	Address string `json:"address"`
	// the first sites' names, and how many more there are
	Sites          *StringList `json:"sites"`
	MoreSitesCount int         `json:"more_sites_count"`
	SiteCount      int         `json:"site_count"`
	HasPassword    bool        `json:"has_password"`
	HasPasskey     bool        `json:"has_passkey"`
	HasCode        bool        `json:"has_code"`
	HasNotes       bool        `json:"has_notes"`
	Paused         bool        `json:"paused"`
	Burned         bool        `json:"burned"`
	// nil where it is not known
	Unread *SidecarMailCount `json:"unread"`
}

func (self *SidecarBurnerCategoryRow) rowKey() string {
	return self.Key
}

func (self *SidecarBurnerCategoryRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarBurnerCategoryRowList struct {
	exportedList[*SidecarBurnerCategoryRow]
}

func NewSidecarBurnerCategoryRowList() *SidecarBurnerCategoryRowList {
	return &SidecarBurnerCategoryRowList{
		exportedList: *newExportedList[*SidecarBurnerCategoryRow](),
	}
}

// A live code that arrived by mail, for a row of its own under its category.
type SidecarBurnerCode struct {
	// the category it shows under
	CategoryKey string `json:"category_key"`
	// as it is copied, and as a person reads it
	Code     string `json:"code"`
	CodeText string `json:"code_text"`
}

type SidecarBurnerCodeList struct {
	exportedList[*SidecarBurnerCode]
}

func NewSidecarBurnerCodeList() *SidecarBurnerCodeList {
	return &SidecarBurnerCodeList{
		exportedList: *newExportedList[*SidecarBurnerCode](),
	}
}

// New inbox (B9).
type SidecarNewInbox struct {
	Form *SidecarAddressForm `json:"form"`
	// what it is to be called, "" for its address, and whether All inboxes takes
	// its mail
	DisplayName  string `json:"display_name"`
	InAllInboxes bool   `json:"in_all_inboxes"`
	// a SidecarNewInboxSettings* value, and why it failed
	Settings        string `json:"settings"`
	SettingsErrorId string `json:"settings_error_id"`
	// the inbox made whose settings were not saved, "" for none
	Address string `json:"address"`
}

type SidecarBurnerHomeSnapshot struct {
	Version int64 `json:"version"`
	// of the address book
	Read *SidecarReadState `json:"read"`
	// a SidecarBurnerHome* value
	Body string `json:"body"`
	// whose device the mail is on, nil where it is this one's
	Receiver *SidecarMailReceiver `json:"receiver"`

	// a SidecarMailIndexer* value, and a SidecarBurnerAsk* value where none stands
	Indexer    string `json:"indexer"`
	IndexerAsk string `json:"indexer_ask"`
	// A cloud computer receives the network's mail, which every member is told until
	// they pressed Got it here (DismissIndexerNotice); nil for nothing to tell
	IndexerNotice *SidecarMailIndexerNotice `json:"indexer_notice"`
	// An Owner or Admin turned mail off for the whole network, which everybody in it
	// is told, whatever Body is: the addresses and the saved mail of who has any stay,
	// and Body is mail then. An Owner or Admin turns it on again with the mail records
	// (SidecarMailRecordsSnapshot.TurnedOff); nobody else can. Until then nothing is
	// written and no address is made: CanWrite and CanAddInbox are false, Create nil
	TurnedOff bool `json:"turned_off"`
	// this device was just allowed to receive, and mail comes in from then on, in
	// unix milliseconds: until then senders try again. 0 for nothing to wait for
	StartsAtMillis int64 `json:"starts_at_millis"`
	// the network's storage is full, so mail waits
	StorageFull bool `json:"storage_full"`

	// The network is older than mail's rules, or its own policy leaves mail out, so
	// nobody can make an address: shown in the place of Create, and of turning mail
	// on where Body is off. nil where nothing is in the way
	Rules *SidecarMailRules `json:"rules"`
	// Create your address (B2), nil where the person has one or that is not known
	Create *SidecarAddressForm `json:"create"`
	// New inbox (B9), nil while it is closed
	NewInbox    *SidecarNewInbox `json:"new_inbox"`
	CanAddInbox bool             `json:"can_add_inbox"`
	// The person's own choice for this device, off until they make it: an address
	// that waits for their approval is made the moment they give it, and a message
	// goes out. Offered where this device can do that: SetSendWhenApproved
	OffersSendWhenApproved bool `json:"offers_send_when_approved"`
	SendWhenApproved       bool `json:"send_when_approved"`
	// there is an address to write from
	CanWrite bool `json:"can_write"`

	// what the lists are searched for, "" for everything
	Query string `json:"query"`
	// how many there are of each before a search
	InboxCount    int `json:"inbox_count"`
	GroupCount    int `json:"group_count"`
	CategoryCount int `json:"category_count"`
	BurnedCount   int `json:"burned_count"`

	// the person's inboxes, All inboxes first
	InboxList *SidecarListWindow         `json:"inbox_list"`
	Inboxes   *SidecarBurnerInboxRowList `json:"inboxes"`
	GroupList *SidecarListWindow         `json:"group_list"`
	Groups    *SidecarBurnerInboxRowList `json:"groups"`
	// those that are not burned
	CategoryList *SidecarListWindow            `json:"category_list"`
	Categories   *SidecarBurnerCategoryRowList `json:"categories"`
	// the burned ones, none until SetBurnedOpen
	BurnedOpen bool                          `json:"burned_open"`
	BurnedList *SidecarListWindow            `json:"burned_list"`
	Burned     *SidecarBurnerCategoryRowList `json:"burned"`
	Codes      *SidecarBurnerCodeList        `json:"codes"`

	// The logins under no category, by name: every one of them while mail is off.
	// ShowCategory opens a row's PageKey. LoginCount is before a search
	LoginCount int                   `json:"login_count"`
	LoginList  *SidecarListWindow    `json:"login_list"`
	Logins     *SidecarMailLoginList `json:"logins"`
	// What ShowCategory takes to add a login with no address, by OpenLoginForm with
	// "". "" where none can be: with mail on, New category gives it an address
	AddLoginKey string `json:"add_login_key"`
	// Mail is off and never was on here, so there is nowhere to keep a login:
	// turning it on gives the person an address and a place for logins
	LoginsNeedMail bool `json:"logins_need_mail"`

	// why a list could not be read, "" where it was: a MAIL_ code. LoginsErrorId
	// is the sites and what they hold
	InboxesErrorId    string `json:"inboxes_error_id"`
	GroupsErrorId     string `json:"groups_error_id"`
	CategoriesErrorId string `json:"categories_error_id"`
	LoginsErrorId     string `json:"logins_error_id"`
}

// A one-time code that arrived by mail.
type sidecarDeskMailedCode struct {
	code string
	// where the message came, and when, 0 for not known
	address    string
	timeMillis int64
}

// What of an inbox a person sets; nil keeps what it has.
type sidecarDeskPreferenceChange struct {
	displayName  *string
	inAllInboxes *bool
}

// What the home reads and writes beside the desk. Each call ends when its ctx
// does.
type sidecarBurnerHomeSource interface {
	sidecarAddressSource
	sidecarIndexerNoticeSource
	readStatus(ctx context.Context) (*sidecarDeskStatus, error)
	// The codes that arrived by mail since, newest first. A code that a login makes
	// is no part of the home: it asks for an unlock (B6, UI-90).
	readMailedCodes(ctx context.Context, sinceMillis int64) ([]*sidecarDeskMailedCode, error)
	setPreference(ctx context.Context, address string, change *sidecarDeskPreferenceChange) error
	// The profile's name, "" where it has none or the source cannot say.
	readProfileName(ctx context.Context) (string, error)
	turnOnMailRules(ctx context.Context) error
}

type sidecarBurnerHomeSettings struct {
	View *sidecarViewSettings
	Form *sidecarAddressFormSettings
	// How often the status is read again while the home shows, since no source
	// tells a change of it (AN-54): each minute.
	StatusRefreshInterval time.Duration
	// How long a code from a message counts as live: 10 minutes, since the core
	// gives it no end.
	MailCodeTimeout time.Duration
	// The soonest the codes are read again after an answer: 1 s, so a clock that
	// disagrees with the source's never makes the home read without rest.
	CodeRereadInterval time.Duration
	// How long after a failed read of the codes they are read again: 15 s.
	CodeRetryInterval time.Duration
	// The live codes under one category: 3.
	CategoryCodeCount int
	// The sites named in one category's row: 2, the rest counted.
	CategorySiteCount int
	// The people named in one group's row, the person among them: 3, the rest
	// counted.
	GroupPeopleCount int
	// The categories shown at first, and more at each LoadMoreCategories: 100,
	// more than fit on any screen.
	CategoryPageCount int
	// The logins shown at first, and more at each LoadMoreLogins: 100.
	LoginPageCount int
}

func defaultSidecarBurnerHomeSettings() *sidecarBurnerHomeSettings {
	return &sidecarBurnerHomeSettings{
		View:                  defaultSidecarViewSettings(),
		Form:                  defaultSidecarAddressFormSettings(),
		StatusRefreshInterval: 60 * time.Second,
		MailCodeTimeout:       10 * time.Minute,
		CodeRereadInterval:    time.Second,
		CodeRetryInterval:     15 * time.Second,
		CategoryCodeCount:     3,
		CategorySiteCount:     2,
		GroupPeopleCount:      3,
		CategoryPageCount:     100,
		LoginPageCount:        100,
	}
}

type sidecarNewInboxState struct {
	open            bool
	form            sidecarAddressFormState
	displayName     string
	outOfAllInboxes bool
	settings        string
	settingsErrorId string
	address         string
}

type sidecarBurnerHomeState struct {
	// the desk's
	bookRead    sidecarRead
	book        *sidecarDeskBook
	bookCurrent bool
	unread      *sidecarDeskUnread
	choice      sidecarDeskSendChoice

	statusRead sidecarRead
	// the last status read, for whether mail is on and storage full
	status *sidecarDeskStatus
	// a SidecarMailIndexer* value: only what the last read said
	indexer string
	codes   []*SidecarBurnerCode

	create   sidecarAddressFormState
	newInbox sidecarNewInboxState
	// TurnOnMailRules is on its way, and why the last one did nothing
	rulesTurningOn bool
	rulesErrorId   string

	// the network's mail indexer, nil for none or not read yet, and the notice the
	// person dismissed since the screen opened
	notice     *sidecarDeskIndexerNotice
	noticeTold string

	query      string
	burnedOpen bool

	inboxes       sidecarWindow[SidecarBurnerInboxRow]
	groups        sidecarWindow[SidecarBurnerInboxRow]
	categories    sidecarWindow[SidecarBurnerCategoryRow]
	burned        sidecarWindow[SidecarBurnerCategoryRow]
	logins        sidecarWindow[SidecarMailLogin]
	inboxCount    int
	groupCount    int
	categoryCount int
	burnedCount   int
	loginCount    int
}

// Burner's home. Its methods return at once and are safe for concurrent use.
type SidecarBurnerHomeViewController struct {
	*sidecarView[sidecarBurnerHomeState]
	source   sidecarBurnerHomeSource
	desk     *sidecarMailDesk
	settings *sidecarBurnerHomeSettings

	// the view's goroutine's own
	inboxKeeper    sidecarRowKeeper[SidecarBurnerInboxRow]
	groupKeeper    sidecarRowKeeper[SidecarBurnerInboxRow]
	categoryKeeper sidecarRowKeeper[SidecarBurnerCategoryRow]
	burnedKeeper   sidecarRowKeeper[SidecarBurnerCategoryRow]
	loginKeeper    sidecarRowKeeper[SidecarMailLogin]
	createForm     *sidecarAddressFormModel[sidecarBurnerHomeState]
	newInboxForm   *sidecarAddressFormModel[sidecarBurnerHomeState]
	profileName    string
	// it was asked for since the screen started
	profileAsked bool
	profileAsks  sidecarViewAsks
	// the categories, the burned ones and the logins shown
	categoryLimit int
	burnedLimit   int
	loginLimit    int
	// the categories by their labels, and the logins by their ids, of the book
	// they were made from
	codeBook   *sidecarDeskBook
	codePlaces map[string]*sidecarDeskCategory
	// what loginsOf made last, and of which book
	loginBook    *sidecarDeskBook
	loginEvery   bool
	loginsByName []*sidecarBurnerHomeLogin

	// the desk's, as the codes were last asked for, 0 for never
	inboxRevision int64
	statusAsks    sidecarViewAsks
	statusReadAt  time.Time
	statusWaits   sidecarViewAsks
	codeAsks      sidecarViewAsks
	codeWaits     sidecarViewAsks
	codesRead     []*sidecarDeskMailedCode
	settingsSends sidecarViewSends
	rulesSends    sidecarViewSends
	noticeAsks    sidecarViewAsks
	noticeSends   sidecarViewSends
}

func newSidecarBurnerHomeViewController(
	ctx context.Context,
	source sidecarBurnerHomeSource,
	desk *sidecarMailDesk,
	settings *sidecarBurnerHomeSettings,
) *SidecarBurnerHomeViewController {
	self := &SidecarBurnerHomeViewController{
		source:        source,
		desk:          desk,
		settings:      settings,
		categoryLimit: settings.CategoryPageCount,
		burnedLimit:   settings.CategoryPageCount,
		loginLimit:    settings.LoginPageCount,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarBurnerHomeState{
		indexer: SidecarMailIndexerLoading,
	}, sidecarViewHooks[sidecarBurnerHomeState]{
		member: desk.source,
		left: func(state *sidecarBurnerHomeState) {
			state.bookRead.hidden = SidecarReadNotAllowed
			state.notice = nil
			self.do(self.leave)
		},
		start: self.start,
		stop: func() {
			self.codesRead = nil
			self.profileAsked = false
		},
		forget: func(state *sidecarBurnerHomeState) {
			state.codes = nil
		},
	})
	self.createForm = newSidecarAddressFormModel(self.sidecarView, sidecarAddressFormConfig[sidecarBurnerHomeState]{
		source:   source,
		settings: settings.Form,
		formOf:   func(state *sidecarBurnerHomeState) *sidecarAddressFormState { return &state.create },
		answered: func(address string) { desk.readBook() },
	})
	self.newInboxForm = newSidecarAddressFormModel(self.sidecarView, sidecarAddressFormConfig[sidecarBurnerHomeState]{
		source:   source,
		settings: settings.Form,
		formOf:   func(state *sidecarBurnerHomeState) *sidecarAddressFormState { return &state.newInbox.form },
		answered: self.newInboxAnswered,
	})
	return self
}

func (self *SidecarBurnerHomeViewController) AddListener(listener SidecarBurnerHomeListener) Sub {
	return self.listen(listener.BurnerHomeChanged)
}

// The whole home as it is now.
func (self *SidecarBurnerHomeViewController) GetSnapshot() *SidecarBurnerHomeSnapshot {
	return self.GetSnapshotSince(0)
}

// The home as it is now, its lists as what changed since the version the app
// holds; 0 for none.
func (self *SidecarBurnerHomeViewController) GetSnapshotSince(version int64) *SidecarBurnerHomeSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := now.snapshot()
	snapshot.Version = nowVersion
	if held == nil {
		held = &sidecarBurnerHomeState{}
		snapshot.fillLists(now, held)
		for _, list := range []*SidecarListWindow{snapshot.InboxList, snapshot.GroupList, snapshot.CategoryList, snapshot.BurnedList, snapshot.LoginList} {
			list.Reset = true
		}
		return snapshot
	}
	snapshot.fillLists(now, held)
	return snapshot
}

func (self *SidecarBurnerHomeSnapshot) fillLists(now *sidecarBurnerHomeState, held *sidecarBurnerHomeState) {
	self.InboxList = sidecarListWindowOf(&now.inboxes, &held.inboxes, func(row *SidecarBurnerInboxRow) { self.Inboxes.Add(row) })
	self.GroupList = sidecarListWindowOf(&now.groups, &held.groups, func(row *SidecarBurnerInboxRow) { self.Groups.Add(row) })
	self.CategoryList = sidecarListWindowOf(&now.categories, &held.categories, func(row *SidecarBurnerCategoryRow) { self.Categories.Add(row) })
	self.BurnedList = sidecarListWindowOf(&now.burned, &held.burned, func(row *SidecarBurnerCategoryRow) { self.Burned.Add(row) })
	self.LoginList = sidecarListWindowOf(&now.logins, &held.logins, func(row *SidecarMailLogin) { self.Logins.Add(row) })
}

// The profile's name where the app has it, which Create your address suggests one
// from until the person types. Without it the home reads the name itself.
func (self *SidecarBurnerHomeViewController) SetProfileName(name string) {
	self.do(func() {
		self.profileName = name
		self.suggest()
	})
}

// The person types the name of their first address (B2).
func (self *SidecarBurnerHomeViewController) EditName(text string) {
	self.do(func() {
		self.createForm.edit(text)
	})
}

// Checks the name again, where it could not be.
func (self *SidecarBurnerHomeViewController) CheckNameAgain() {
	self.do(self.createForm.checkAgain)
}

// See SidecarMailComposeViewController.SetSendWhenApproved: one choice for both.
func (self *SidecarBurnerHomeViewController) SetSendWhenApproved(on bool) {
	self.desk.setSendWhenApproved(on)
	self.do(func() {
		self.takeDesk()
	})
}

// Got it: the person read the notice with key (SidecarMailIndexerNotice.Key), and the
// home of this device doesn't show it again. The mail indexer's screen still does.
func (self *SidecarBurnerHomeViewController) DismissIndexerNotice(key string) {
	self.do(func() {
		state := self.current()
		if state.notice == nil || state.notice.Key != key || state.noticeTold == key {
			return
		}
		self.change(func(state *sidecarBurnerHomeState) {
			state.noticeTold = key
		})
		sidecarViewSend(self.sidecarView, &self.noticeSends, func(ctx context.Context) (bool, error) {
			return true, self.source.keepIndexerNoticeTold(ctx, key)
		}, func(bool, error) {
			// one that wasn't kept is told again when the app next opens
		})
	})
}

// Reads what every member is told of a cloud computer that receives the network's mail.
// What can't be read leaves the last one.
func (self *SidecarBurnerHomeViewController) readIndexerNotice() {
	sidecarViewAsk(self.sidecarView, &self.noticeAsks, func(ctx context.Context) (*sidecarDeskIndexerNotice, error) {
		return self.source.readIndexerNotice(ctx, false)
	}, func(notice *sidecarDeskIndexerNotice, err error) {
		if err == nil {
			self.change(func(state *sidecarBurnerHomeState) {
				state.notice = notice
			})
		}
	})
}

// Create address. An approval makes it by itself only with the snapshot's
// SendWhenApproved.
func (self *SidecarBurnerHomeViewController) CreateAddress() {
	self.do(func() {
		if self.current().firstRun() {
			self.createForm.create(self.desk.current().finishesOnApproval())
		}
	})
}

// Add inbox: opens New inbox (B9).
func (self *SidecarBurnerHomeViewController) OpenNewInbox() {
	self.do(func() {
		if self.current().canAddInbox() {
			self.change(func(state *sidecarBurnerHomeState) {
				state.newInbox.open = true
			})
		}
	})
}

func (self *SidecarBurnerHomeViewController) EditNewInbox(text string) {
	self.do(func() {
		self.newInboxForm.edit(text)
	})
}

func (self *SidecarBurnerHomeViewController) CheckNewInboxAgain() {
	self.do(self.newInboxForm.checkAgain)
}

// What the new inbox is called, "" for its address, and whether All inboxes
// takes its mail.
func (self *SidecarBurnerHomeViewController) SetNewInboxSettings(displayName string, inAllInboxes bool) {
	self.do(func() {
		if self.current().newInbox.settings == SidecarNewInboxSettingsSaving {
			return
		}
		self.change(func(state *sidecarBurnerHomeState) {
			state.newInbox.displayName = displayName
			state.newInbox.outOfAllInboxes = !inAllInboxes
		})
	})
}

// Create inbox. See CreateAddress.
func (self *SidecarBurnerHomeViewController) CreateInbox() {
	self.do(func() {
		if state := self.current(); state.newInbox.open && state.newInbox.address == "" && state.canAddInbox() {
			self.newInboxForm.create(self.desk.current().finishesOnApproval())
		}
	})
}

// Saves the settings of the inbox that was made, where they were not.
func (self *SidecarBurnerHomeViewController) SaveNewInboxSettings() {
	self.do(func() {
		if state := self.current(); state.newInbox.settings == SidecarNewInboxSettingsFailed {
			self.saveNewInbox(state.newInbox.address)
		}
	})
}

// Closes New inbox. An address already on its way is still made, and one that
// waits for an approval that would make it is withdrawn.
func (self *SidecarBurnerHomeViewController) CloseNewInbox() {
	self.do(self.closeNewInbox)
}

// Turns mail's rules on for the network, once and for good: an Owner's or Admin's
// press, where Rules offers it.
func (self *SidecarBurnerHomeViewController) TurnOnMailRules() {
	self.do(func() {
		if rules := self.current().rules(); rules == nil || !rules.CanTurnOn {
			return
		}
		self.change(func(state *sidecarBurnerHomeState) {
			state.rulesTurningOn, state.rulesErrorId = true, SidecarMailRulesErrorNone
		})
		sidecarViewSend(self.sidecarView, &self.rulesSends, func(ctx context.Context) (bool, error) {
			return true, self.source.turnOnMailRules(ctx)
		}, func(turnedOn bool, err error) {
			self.change(func(state *sidecarBurnerHomeState) {
				state.rulesTurningOn, state.rulesErrorId = false, sidecarMailRulesErrorOf(err)
			})
			self.readStatus(false)
		})
	})
}

// Shows the inboxes, groups, categories and logins that match alone; "" for all.
func (self *SidecarBurnerHomeViewController) Search(query string) {
	self.do(func() {
		self.categoryLimit = self.settings.CategoryPageCount
		self.burnedLimit = self.settings.CategoryPageCount
		self.loginLimit = self.settings.LoginPageCount
		sidecarViewSet(self.sidecarView, func(state *sidecarBurnerHomeState) {
			state.query = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

func (self *SidecarBurnerHomeViewController) LoadMoreCategories() {
	self.do(func() {
		if self.current().categories.hasOlder {
			self.categoryLimit += self.settings.CategoryPageCount
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

func (self *SidecarBurnerHomeViewController) LoadMoreLogins() {
	self.do(func() {
		if self.current().logins.hasOlder {
			self.loginLimit += self.settings.LoginPageCount
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// Shows the burned categories below the others.
func (self *SidecarBurnerHomeViewController) SetBurnedOpen(open bool) {
	self.do(func() {
		self.burnedLimit = self.settings.CategoryPageCount
		sidecarViewSet(self.sidecarView, func(state *sidecarBurnerHomeState) {
			state.burnedOpen = open
			self.workOut(state)
		})
	})
}

func (self *SidecarBurnerHomeViewController) LoadMoreBurned() {
	self.do(func() {
		if self.current().burned.hasOlder {
			self.burnedLimit += self.settings.CategoryPageCount
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// Reads everything again, for the person's Retry or pull.
func (self *SidecarBurnerHomeViewController) Refresh() {
	self.do(func() {
		self.desk.retry()
		self.readStatus(true)
		self.readCodes()
	})
}

func (self *SidecarBurnerHomeViewController) start() {
	self.keep(self.desk.follow(func() {
		self.do(self.deskChanged)
	}))
	if self.settings.StatusRefreshInterval <= time.Since(self.statusReadAt) {
		// what it said that long ago is no claim to make now
		self.change(func(state *sidecarBurnerHomeState) {
			state.indexer = SidecarMailIndexerLoading
		})
	}
	self.takeDesk()
	self.readStatus(false)
	self.readCodes()
	self.createForm.checkAgain()
	self.newInboxForm.checkAgain()
}

// The member changed: what they had asked for makes nothing any more.
func (self *SidecarBurnerHomeViewController) leave() {
	self.createForm.leave()
	self.newInboxForm.leave()
	self.codesRead = nil
	self.codeBook = nil
	self.loginBook, self.loginsByName = nil, nil
	self.codePlaces = nil
}

func (self *SidecarBurnerHomeViewController) deskChanged() {
	// the first answers are not a change: the home reads the rest at its start
	hadBook := self.current().book != nil
	hadMail := 0 < self.inboxRevision
	bookChanged, mailChanged := self.takeDesk()
	bookChanged = bookChanged && hadBook
	if bookChanged {
		// the coverage and the mail's status change with it
		self.readStatus(false)
	}
	if bookChanged || mailChanged && hadMail {
		// a new message can have brought a code
		self.readCodes()
	}
}

// Takes over what the desk holds: whether its book is another, and whether the
// mail changed.
func (self *SidecarBurnerHomeViewController) takeDesk() (bookChanged bool, mailChanged bool) {
	if !self.checkMember() {
		return false, false
	}
	desk := self.desk.current()
	before := self.current()
	bookChanged = before.book != desk.book
	unreadChanged := before.unread != desk.unread
	mailChanged = self.inboxRevision != desk.inboxRevision
	self.inboxRevision = desk.inboxRevision
	sidecarViewSet(self.sidecarView, func(state *sidecarBurnerHomeState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		state.bookCurrent = desk.bookCurrent
		state.unread = desk.unread
		state.choice = desk.choice
		if bookChanged || unreadChanged {
			self.workOut(state)
		}
	})
	if bookChanged {
		if zone := desk.book.zone(); zone != "" {
			self.createForm.setSuffix("@" + zone)
			self.newInboxForm.setSuffix("@" + zone)
		}
		self.createForm.listed(desk.book)
		self.newInboxForm.listed(desk.book)
	}
	if bookChanged {
		self.showCodes()
	}
	self.suggest()
	return bookChanged, mailChanged
}

// Fills Create your address in, once the book says there is none. A name that
// cannot be read leaves it empty, which is no error to a person who types one.
func (self *SidecarBurnerHomeViewController) suggest() {
	if !self.current().firstRun() {
		return
	}
	self.createForm.suggest(sidecarMailSuggestedName(self.profileName))
	if self.profileName != "" || self.profileAsked || self.createForm.edited {
		return
	}
	self.profileAsked = true
	sidecarViewAsk(self.sidecarView, &self.profileAsks, self.source.readProfileName, func(name string, err error) {
		if err == nil && self.profileName == "" {
			self.profileName = name
			self.suggest()
		}
	})
}

func (self *SidecarBurnerHomeViewController) readStatus(asked bool) {
	self.readIndexerNotice()
	self.statusWaits.drop()
	self.change(func(state *sidecarBurnerHomeState) {
		state.statusRead.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.statusAsks, self.source.readStatus, func(status *sidecarDeskStatus, err error) {
		now := time.Now()
		sidecarViewSet(self.sidecarView, func(state *sidecarBurnerHomeState) {
			before := state.body()
			defer func() {
				if state.body() != before {
					// mail that went on or off changes which lists there are
					self.workOut(state)
				}
			}()
			if err != nil {
				// whether mail is on stays as it was read last. The indexer's line claims
				// only what the last read said
				state.statusRead.fail(err, self.statusReadAt)
				state.indexer = SidecarMailIndexerUnknown
				return
			}
			state.statusRead.answer(false)
			state.status = status
			state.indexer = status.indexer
		})
		if err == nil {
			self.statusReadAt = now
		}
		sidecarViewAsk(self.sidecarView, &self.statusWaits, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, self.settings.StatusRefreshInterval)
		}, func(passed bool, err error) {
			if err == nil {
				self.readStatus(false)
			}
		})
	})
}

func (self *SidecarBurnerHomeViewController) readCodes() {
	sidecarViewAsk(self.sidecarView, &self.codeAsks, func(ctx context.Context) ([]*sidecarDeskMailedCode, error) {
		return self.source.readMailedCodes(ctx, max(time.Now().Add(-self.settings.MailCodeTimeout).UnixMilli(), 0))
	}, func(codes []*sidecarDeskMailedCode, err error) {
		self.codesRead = codes
		if err != nil {
			self.codesRead = nil
		}
		self.showCodes()
		wait := self.settings.CodeRetryInterval
		if err == nil {
			nowMillis := time.Now().UnixMilli()
			end := int64(0)
			for _, code := range codes {
				if codeEnd := self.settings.codeEnd(code); nowMillis < codeEnd && (end == 0 || codeEnd < end) {
					end = codeEnd
				}
			}
			if end == 0 {
				// none is live: the next one comes with new mail or a change of the book
				self.codeWaits.drop()
				return
			}
			wait = max(time.Duration(end-nowMillis)*time.Millisecond, self.settings.CodeRereadInterval)
		}
		sidecarViewAsk(self.sidecarView, &self.codeWaits, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, wait)
		}, func(passed bool, err error) {
			if err == nil {
				// one that just ended is gone at once
				self.showCodes()
				self.readCodes()
			}
		})
	})
}

// When a code stops being shown, a while after it came: 0 where nothing says
// when that was.
func (self *sidecarBurnerHomeSettings) codeEnd(code *sidecarDeskMailedCode) int64 {
	if code.timeMillis <= 0 {
		return 0
	}
	return code.timeMillis + self.MailCodeTimeout.Milliseconds()
}

// Finds what category each live code is of, by the address it came to.
func (self *SidecarBurnerHomeViewController) showCodes() {
	state := self.current()
	if state.book != self.codeBook {
		self.codeBook = state.book
		self.codePlaces = state.book.codePlaces()
	}
	nowMillis := time.Now().UnixMilli()
	codes := []*SidecarBurnerCode{}
	counts := map[string]int{}
	for _, code := range self.codesRead {
		if self.settings.codeEnd(code) <= nowMillis {
			continue
		}
		_, domain, _ := strings.Cut(strings.ToLower(code.address), "@")
		label, _, _ := strings.Cut(domain, ".")
		category := self.codePlaces["domain "+domain]
		if category == nil {
			category = self.codePlaces["label "+label]
		}
		if category == nil || counts[category.label] == self.settings.CategoryCodeCount {
			continue
		}
		counts[category.label] += 1
		codes = append(codes, &SidecarBurnerCode{
			CategoryKey: category.label, Code: code.code, CodeText: sidecarMailCodeText(code.code),
		})
	}
	if len(codes) == 0 {
		codes = nil
	}
	self.change(func(state *sidecarBurnerHomeState) {
		state.codes = codes
	})
}

// The categories that can have a live code, by their domains and labels: a burned
// one has none.
func (self *sidecarDeskBook) codePlaces() map[string]*sidecarDeskCategory {
	places := map[string]*sidecarDeskCategory{}
	if self == nil {
		return places
	}
	for _, category := range self.categories {
		if category.state != sidecarDeskCategoryLive && category.state != sidecarDeskCategoryPaused {
			continue
		}
		places["label "+strings.ToLower(category.label)] = category
		if category.domain != "" {
			places["domain "+strings.ToLower(category.domain)] = category
		}
	}
	return places
}

func (self *sidecarDeskCategory) liveSites() []*sidecarDeskSite {
	sites := []*sidecarDeskSite{}
	for _, site := range self.sites {
		if !site.burned {
			sites = append(sites, site)
		}
	}
	return sites
}

func (self *SidecarBurnerHomeViewController) newInboxAnswered(address string) {
	self.desk.readBook()
	if address == "" {
		return
	}
	state := self.current()
	if strings.TrimSpace(state.newInbox.displayName) == "" && !state.newInbox.outOfAllInboxes || !state.newInbox.open {
		// it is as every new inbox is
		self.closeNewInbox()
		return
	}
	self.saveNewInbox(address)
}

// Saves the settings chosen for an inbox that was made. The inbox is never made
// again.
func (self *SidecarBurnerHomeViewController) saveNewInbox(address string) {
	newInbox := self.current().newInbox
	change := &sidecarDeskPreferenceChange{}
	if name := strings.TrimSpace(newInbox.displayName); name != "" {
		change.displayName = &name
	}
	if newInbox.outOfAllInboxes {
		inAllInboxes := false
		change.inAllInboxes = &inAllInboxes
	}
	self.change(func(state *sidecarBurnerHomeState) {
		state.newInbox.address = address
		state.newInbox.settings = SidecarNewInboxSettingsSaving
		state.newInbox.settingsErrorId = ""
	})
	sidecarViewSend(self.sidecarView, &self.settingsSends, func(ctx context.Context) (bool, error) {
		return true, self.source.setPreference(ctx, address, change)
	}, func(saved bool, err error) {
		self.desk.readBook()
		if self.current().newInbox.address != address {
			// it was closed meanwhile
			return
		}
		if err == nil {
			self.closeNewInbox()
			return
		}
		self.change(func(state *sidecarBurnerHomeState) {
			state.newInbox.settings = SidecarNewInboxSettingsFailed
			state.newInbox.settingsErrorId = sidecarMailErrorIdOf(err)
		})
	})
}

func (self *SidecarBurnerHomeViewController) closeNewInbox() {
	self.newInboxForm.reset()
	self.change(func(state *sidecarBurnerHomeState) {
		state.newInbox = sidecarNewInboxState{form: state.newInbox.form}
	})
}

// Works the lists out from the book, the counts and the search of a state that is
// being changed.
func (self *SidecarBurnerHomeViewController) workOut(state *sidecarBurnerHomeState) {
	query := strings.ToLower(state.query)
	state.inboxCount, state.groupCount, state.categoryCount, state.burnedCount, state.loginCount = 0, 0, 0, 0, 0

	inboxes := []*SidecarBurnerInboxRow{}
	groups := []*SidecarBurnerInboxRow{}
	// the rows shown, and how many match
	categories := []*SidecarBurnerCategoryRow{}
	burned := []*SidecarBurnerCategoryRow{}
	matchCount := 0
	burnedMatchCount := 0
	logins := []*SidecarMailLogin{}
	loginMatchCount := 0
	body := state.body()
	if book := state.book; body != SidecarBurnerHomeElsewhere && book != nil && !book.misses(sidecarDeskPartVault) {
		byName := self.loginsOf(book, body == SidecarBurnerHomeOff)
		state.loginCount = len(byName)
		for _, login := range byName {
			if !strings.Contains(login.text, query) {
				continue
			}
			loginMatchCount += 1
			if self.loginLimit < loginMatchCount {
				continue
			}
			group := SidecarMailLoginCurrent
			if login.site.burned {
				group = SidecarMailLoginArchived
			}
			row := book.loginRow(login.site, group)
			row.PageKey = sidecarMailLoginKey + login.site.entryId
			logins = append(logins, row)
		}
	}
	if book := state.book; body != SidecarBurnerHomeElsewhere && body != SidecarBurnerHomeOff && book != nil {
		if book.notMine() == "" {
			for _, row := range book.inboxRows(state.unread) {
				state.inboxCount += 1
				if sidecarMailMatches(query, row.Name, row.Address) {
					inboxes = append(inboxes, row)
				}
			}
		}
		if !book.misses(sidecarDeskPartGroups) {
			for _, row := range book.groupRows(state.unread, self.settings.GroupPeopleCount) {
				state.groupCount += 1
				if sidecarMailMatches(query, append(slices.Clone(row.People.getAll()), row.Name, row.Address)...) {
					groups = append(groups, row)
				}
			}
		}
		if !book.misses(sidecarDeskPartCategories) {
			for _, category := range book.categories {
				isBurned := category.state == sidecarDeskCategoryBurned
				if isBurned {
					state.burnedCount += 1
				} else {
					state.categoryCount += 1
				}
				switch {
				case !category.matches(query):
				case !isBurned:
					matchCount += 1
					if matchCount <= self.categoryLimit {
						categories = append(categories, category.row(state.unread, self.settings.CategorySiteCount))
					}
				case state.burnedOpen:
					burnedMatchCount += 1
					if burnedMatchCount <= self.burnedLimit {
						burned = append(burned, category.row(state.unread, self.settings.CategorySiteCount))
					}
				}
			}
		}
	}
	state.inboxes = self.inboxKeeper.keep(&state.inboxes, inboxes, len(inboxes))
	state.groups = self.groupKeeper.keep(&state.groups, groups, len(groups))
	state.categories = self.categoryKeeper.keep(&state.categories, categories, matchCount)
	state.burned = self.burnedKeeper.keep(&state.burned, burned, burnedMatchCount)
	state.logins = self.loginKeeper.keep(&state.logins, logins, loginMatchCount)
}

// A login as the home looks for it.
type sidecarBurnerHomeLogin struct {
	site *sidecarDeskSite
	// its place in the list, and its words in one, both in lower case
	name string
	text string
}

// The logins the home shows of book, every one or those under no category, as a
// person looks for one: by name, then by username, the burned last. Sorted once for
// each book, since a person types faster than thousands are sorted.
func (self *SidecarBurnerHomeViewController) loginsOf(book *sidecarDeskBook, every bool) []*sidecarBurnerHomeLogin {
	if self.loginBook == book && self.loginEvery == every {
		return self.loginsByName
	}
	sites := slices.Values(book.entries)
	if every {
		sites = book.logins()
	}
	logins := []*sidecarBurnerHomeLogin{}
	for site := range sites {
		logins = append(logins, &sidecarBurnerHomeLogin{
			site: site,
			name: strings.ToLower(cmp.Or(site.name(), site.username) + "\x00" + site.username),
			text: strings.ToLower(strings.Join(site.words(), "\x00")),
		})
	}
	slices.SortStableFunc(logins, func(a *sidecarBurnerHomeLogin, b *sidecarBurnerHomeLogin) int {
		if a.site.burned != b.site.burned {
			if a.site.burned {
				return 1
			}
			return -1
		}
		return strings.Compare(a.name, b.name)
	})
	self.loginBook, self.loginEvery, self.loginsByName = book, every, logins
	return logins
}

// Whether one of texts has the query in it, given in lower case.
func sidecarMailMatches(query string, texts ...string) bool {
	return query == "" || slices.ContainsFunc(texts, func(text string) bool {
		return strings.Contains(strings.ToLower(text), query)
	})
}

func (self *sidecarDeskCategory) matches(query string) bool {
	if sidecarMailMatches(query, self.label, self.currentAddress) || sidecarMailMatches(query, self.addresses...) {
		return true
	}
	return slices.ContainsFunc(self.sites, func(site *sidecarDeskSite) bool {
		return !site.burned && site.matches(query)
	})
}

// The person's inboxes as rows, All inboxes first where it shows more than the
// one of theirs (B2 lists admin@ alone).
func (self *sidecarDeskBook) inboxRows(unread *sidecarDeskUnread) []*SidecarBurnerInboxRow {
	rows := []*SidecarBurnerInboxRow{}
	if self.hasOwn() && 1 < len(self.allInboxesChips(unread)) {
		rows = append(rows, &SidecarBurnerInboxRow{
			Key: SidecarMailInboxAll, Kind: SidecarMailInboxAll, Unread: unread.ofInboxes(), Receives: true, People: NewStringList(),
		})
	}
	for _, inbox := range self.inboxes(unread) {
		rows = append(rows, &SidecarBurnerInboxRow{
			Key:      inbox.address,
			Kind:     inbox.kind,
			Address:  inbox.address,
			Name:     self.inboxName(inbox.address),
			Unread:   unread.ofAddress(inbox.address),
			Receives: inbox.known,
			People:   NewStringList(),
		})
	}
	return rows
}

// Whether the person has an address of their own.
func (self *sidecarDeskBook) hasOwn() bool {
	return slices.ContainsFunc(self.addresses, func(address *sidecarDeskAddress) bool {
		return address.mine && address.kind == sidecarDeskKindId
	})
}

// The person's groups as rows. People are named by the part of their address
// before the @, since the core has no names (AN-12): those with one address of
// their own, the rest counted.
func (self *sidecarDeskBook) groupRows(unread *sidecarDeskUnread, peopleCount int) []*SidecarBurnerInboxRow {
	kinds := map[string]string{}
	for _, address := range self.addresses {
		kinds[address.address] = address.kind
	}
	zone := self.zone()
	rows := []*SidecarBurnerInboxRow{}
	for _, group := range self.ownGroups() {
		row := &SidecarBurnerInboxRow{
			Key:         group.address,
			Kind:        SidecarMailInboxGroup,
			Address:     group.address,
			Name:        self.inboxName(group.address),
			Unread:      unread.ofAddress(group.address),
			Receives:    group.known,
			RepoId:      group.repoId,
			You:         group.you(),
			People:      NewStringList(),
			OthersCount: len(group.members),
			Manages:     group.manages,
		}
		nameCount := peopleCount
		if row.You {
			nameCount -= 1
			row.OthersCount -= 1
		}
		for _, member := range group.members {
			if member.me || nameCount <= row.People.Len() {
				continue
			}
			own := ""
			for _, address := range member.addresses {
				if kinds[address] == sidecarDeskKindId {
					if own != "" {
						own = ""
						break
					}
					own = address
				}
			}
			if own != "" {
				row.People.Add(sidecarMailLine(strings.TrimSuffix(own, "@"+zone)))
				row.OthersCount -= 1
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func (self *sidecarDeskCategory) row(unread *sidecarDeskUnread, siteCount int) *SidecarBurnerCategoryRow {
	row := &SidecarBurnerCategoryRow{
		Key:     self.label,
		Address: cmp.Or(self.currentAddress, self.domain),
		Sites:   NewStringList(),
		Paused:  self.state == sidecarDeskCategoryPaused,
		Burned:  self.state == sidecarDeskCategoryBurned,
		Unread:  unread.ofCategory(self.label),
	}
	if row.Address == "" && 0 < len(self.addresses) {
		row.Address = self.addresses[len(self.addresses)-1]
	}
	names := []string{}
	for _, site := range self.liveSites() {
		row.SiteCount += 1
		row.HasPassword = row.HasPassword || site.hasPassword
		row.HasPasskey = row.HasPasskey || site.hasPasskey
		row.HasCode = row.HasCode || site.hasCode
		row.HasNotes = row.HasNotes || site.hasNotes
		if name := site.name(); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range names[:min(siteCount, len(names))] {
		row.Sites.Add(name)
	}
	row.MoreSitesCount = len(names) - row.Sites.Len()
	return row
}

// What the home is, by what was read.
func (self *sidecarBurnerHomeState) body() string {
	book := self.book
	if book == nil || self.bookRead.hidden != "" {
		return SidecarBurnerHomeNone
	}
	if book.place != nil && book.place.mode == sidecarDeskPlaceElsewhere {
		return SidecarBurnerHomeElsewhere
	}
	switch code, missing := book.unavailable[sidecarDeskPartAddresses]; {
	case code == sidecarMailErrorNoMailbox:
		return SidecarBurnerHomeOff
	case missing && self.status != nil && self.status.off:
		// mail that was never turned on to its end has addresses nobody can read yet:
		// that is why, and turning it on is what helps
		return SidecarBurnerHomeOff
	case missing || 0 < len(book.addresses):
		return SidecarBurnerHomeMail
	case book.place != nil && book.place.mode == sidecarDeskPlaceOff:
		return SidecarBurnerHomeOff
	case self.status != nil && !self.status.enabled:
		// with no address at all, the status says whether mail is off. Alone it does
		// not: offline it can be a word from before the first answer
		return SidecarBurnerHomeOff
	case self.status == nil && !self.statusRead.failed:
		// until it says, nobody is asked for an address
		return SidecarBurnerHomeNone
	}
	return SidecarBurnerHomeMail
}

// See SidecarBurnerHomeSnapshot.TurnedOff.
func (self *sidecarBurnerHomeState) turnedOff() bool {
	body := self.body()
	return self.status != nil && self.status.turnedOff && !self.status.enabled && (body == SidecarBurnerHomeOff || body == SidecarBurnerHomeMail)
}

// What stands between the person and an address, nil for nothing.
func (self *sidecarBurnerHomeState) rules() *SidecarMailRules {
	body := self.body()
	if self.status == nil || self.status.rules == nil || body != SidecarBurnerHomeMail && body != SidecarBurnerHomeOff {
		return nil
	}
	return self.status.rules.snapshot(self.rulesTurningOn, self.rulesErrorId)
}

// The person has no address of their own, which is known: whose each is, and
// that the mail is here to make one in.
func (self *sidecarBurnerHomeState) firstRun() bool {
	return self.rules() == nil && self.body() == SidecarBurnerHomeMail && !self.turnedOff() && self.book.notMine() == "" && !self.book.misses(sidecarDeskPartPlace) && !self.book.hasOwn()
}

func (self *sidecarBurnerHomeState) canAddInbox() bool {
	return self.rules() == nil && self.body() == SidecarBurnerHomeMail && !self.turnedOff() && self.book.notMine() == "" && !self.book.misses(sidecarDeskPartPlace) && self.book.hasOwn()
}

// Who can set an indexer up, by a book read since it last changed.
func (self *sidecarBurnerHomeState) indexerAsk() string {
	if self.indexer != SidecarMailIndexerNone || self.book == nil || !self.bookCurrent {
		return SidecarBurnerAskNone
	}
	return self.book.indexerAsk()
}

// The snapshot but for its version and its lists.
func (self *sidecarBurnerHomeState) snapshot() *SidecarBurnerHomeSnapshot {
	snapshot := &SidecarBurnerHomeSnapshot{
		Read:        self.bookRead.snapshot(),
		Body:        self.body(),
		Indexer:     self.indexer,
		IndexerAsk:  self.indexerAsk(),
		StorageFull: self.status != nil && self.status.storageFull,
		Rules:       self.rules(),
		TurnedOff:   self.turnedOff(),
		CanAddInbox: self.canAddInbox(),

		OffersSendWhenApproved: self.choice.offered,
		SendWhenApproved:       self.choice.on,

		CanWrite:      0 < self.inboxCount && !self.turnedOff(),
		Query:         self.query,
		InboxCount:    self.inboxCount,
		GroupCount:    self.groupCount,
		CategoryCount: self.categoryCount,
		BurnedCount:   self.burnedCount,
		LoginCount:    self.loginCount,
		Inboxes:       NewSidecarBurnerInboxRowList(),
		Groups:        NewSidecarBurnerInboxRowList(),
		Categories:    NewSidecarBurnerCategoryRowList(),
		BurnedOpen:    self.burnedOpen,
		Burned:        NewSidecarBurnerCategoryRowList(),
		Codes:         NewSidecarBurnerCodeList(),
		Logins:        NewSidecarMailLoginList(),
	}
	if snapshot.Body == SidecarBurnerHomeNone && snapshot.Read.State == SidecarReadContent {
		snapshot.Read.State = SidecarReadLoading
	}
	if self.status != nil && snapshot.Body == SidecarBurnerHomeMail && !snapshot.TurnedOff {
		snapshot.StartsAtMillis = self.status.startsAtMillis
	}
	off := snapshot.Body == SidecarBurnerHomeOff
	if !off {
		snapshot.Codes.addAll(self.codes...)
	}
	if notice := self.notice; notice != nil && !notice.told && notice.Key != self.noticeTold && self.bookRead.hidden == "" {
		snapshot.IndexerNotice = notice.snapshot()
	}
	if self.firstRun() {
		snapshot.Create = self.create.snapshot()
	}
	if self.newInbox.open {
		snapshot.NewInbox = &SidecarNewInbox{
			Form:            self.newInbox.form.snapshot(),
			DisplayName:     self.newInbox.displayName,
			InAllInboxes:    !self.newInbox.outOfAllInboxes,
			Settings:        self.newInbox.settings,
			SettingsErrorId: self.newInbox.settingsErrorId,
			Address:         self.newInbox.address,
		}
	}
	if book := self.book; book != nil {
		snapshot.Receiver = book.place.receiverOf(snapshot.Read)
		if !off {
			snapshot.InboxesErrorId = book.notMine()
			snapshot.GroupsErrorId = book.unavailable[sidecarDeskPartGroups]
			snapshot.CategoriesErrorId = book.unavailable[sidecarDeskPartCategories]
		}
		switch code, missing := book.unavailable[sidecarDeskPartVault]; {
		case code == sidecarMailErrorNoMailbox:
			// the person has no mailbox here, so no login is missed. Where the network
			// has mail on, turning it on is not what makes one
			snapshot.LoginsNeedMail = off && (self.status == nil || !self.status.enabled)
		case missing:
			snapshot.LoginsErrorId = code
		case off && self.bookCurrent && book.secretsBlocked == "":
			snapshot.AddLoginKey = sidecarMailLoginsKey
		}
	}
	return snapshot
}
