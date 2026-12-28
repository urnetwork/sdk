//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_new_category_view_controller.go -- New category (DESIGN-UI.md B8,
// in the app): an address for one site, with its login, and a password for it.
// The live categories stand below, for a site that is to share one's address.
//
// The core draws the address. It is made once for each press. Where the address
// was made and its login was not, Create for the same site writes the login
// alone.

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Called when the screen changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarNewCategoryListener interface {
	NewCategoryChanged()
}

// A category a site can share.
type SidecarMailCategoryChoice struct {
	// its label
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

func (self *SidecarMailCategoryChoice) rowKey() string {
	return self.Key
}

func (self *SidecarMailCategoryChoice) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailCategoryChoiceList struct {
	exportedList[*SidecarMailCategoryChoice]
}

func NewSidecarMailCategoryChoiceList() *SidecarMailCategoryChoiceList {
	return &SidecarMailCategoryChoiceList{
		exportedList: *newExportedList[*SidecarMailCategoryChoice](),
	}
}

// A category that was made.
type SidecarMailNewCategory struct {
	Label   string `json:"label"`
	Address string `json:"address"`
	// its login was not written: Create writes it
	LoginMissing bool `json:"login_missing"`
	// it has a password, which NewPassword answers
	HasPassword    bool             `json:"has_password"`
	CanAddPassword bool             `json:"can_add_password"`
	PasswordTask   *SidecarMailTask `json:"password_task"`
}

type SidecarNewCategorySnapshot struct {
	Version int64 `json:"version"`
	// of the book
	Read *SidecarReadState `json:"read"`
	// where the mail is, nil where it is this device's. With mode elsewhere no
	// category can be made here, and no form shows
	Receiver *SidecarMailReceiver `json:"receiver"`
	// why the logins cannot be read here, "" where they can. Without them none is
	// made
	VaultErrorId string `json:"vault_error_id"`
	// why a new category's login gets no password here, as a category's
	// SecretsBlocked
	SecretsBlocked string `json:"secrets_blocked"`
	// how mail is received while no app is open, as the book's coverage says
	Coverage  string           `json:"coverage"`
	CanCreate bool             `json:"can_create"`
	Task      *SidecarMailTask `json:"task"`
	// nil until one was made
	Created *SidecarMailNewCategory `json:"created"`

	ChoiceList *SidecarListWindow             `json:"choice_list"`
	Choices    *SidecarMailCategoryChoiceList `json:"choices"`
	// a search is offered
	CanSearch bool   `json:"can_search"`
	Query     string `json:"query"`
}

type sidecarDeskCreated struct {
	address      string
	label        string
	entryId      string
	loginMissing bool
}

// What New category asks for.
type sidecarNewCategorySource interface {
	createCategory(ctx context.Context, site string) (*sidecarDeskCreated, error)
	drawPassword(ctx context.Context, rules *sidecarDeskPasswordRules) (string, error)
	putLogin(ctx context.Context, change *sidecarDeskLoginChange) error
}

type sidecarNewCategorySettings struct {
	View *sidecarViewSettings
	// From this many categories on they are searched and shown so many at a time
	// (DESIGN-UI.md, Size-adaptive display).
	LargeCount int
	// The length of the password drawn, as sidecarMailCategorySettings has it.
	PasswordLength int
}

func defaultSidecarNewCategorySettings() *sidecarNewCategorySettings {
	return &sidecarNewCategorySettings{
		View:           defaultSidecarViewSettings(),
		LargeCount:     101,
		PasswordLength: defaultSidecarMailCategorySettings().PasswordLength,
	}
}

type sidecarNewCategoryState struct {
	bookRead sidecarRead
	book     *sidecarDeskBook
	// a site is typed
	valid        bool
	task         sidecarMailTask
	created      *sidecarDeskCreated
	hasPassword  bool
	passwordTask sidecarMailTask
	choices      sidecarWindow[SidecarMailCategoryChoice]
	choiceCount  int
	query        string
}

// New category. Its methods return at once and are safe for concurrent use.
type SidecarNewCategoryViewController struct {
	*sidecarView[sidecarNewCategoryState]
	source   sidecarNewCategorySource
	desk     *sidecarMailDesk
	settings *sidecarNewCategorySettings

	secretLock  sync.Mutex
	newPassword string

	// the view's goroutine's own
	showing bool
	site    string
	sends   sidecarViewSends
	keeper  sidecarRowKeeper[SidecarMailCategoryChoice]
	limit   int
}

func newSidecarNewCategoryViewController(
	ctx context.Context,
	source sidecarNewCategorySource,
	desk *sidecarMailDesk,
	settings *sidecarNewCategorySettings,
) *SidecarNewCategoryViewController {
	self := &SidecarNewCategoryViewController{
		source:   source,
		desk:     desk,
		settings: settings,
		limit:    settings.LargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarNewCategoryState{}, sidecarViewHooks[sidecarNewCategoryState]{
		member: desk.source,
		left: func(state *sidecarNewCategoryState) {
			state.bookRead.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.showing = false
		},
		forget: func(state *sidecarNewCategoryState) {
			func() {
				self.secretLock.Lock()
				defer self.secretLock.Unlock()
				self.newPassword = ""
			}()
			state.hasPassword = false
		},
	})
	return self
}

func (self *SidecarNewCategoryViewController) AddListener(listener SidecarNewCategoryListener) Sub {
	return self.listen(listener.NewCategoryChanged)
}

func (self *SidecarNewCategoryViewController) GetSnapshot() *SidecarNewCategorySnapshot {
	return self.GetSnapshotSince(0)
}

// The screen as it is now, its rows as what changed since the version the app
// holds; 0 for none.
func (self *SidecarNewCategoryViewController) GetSnapshotSince(version int64) *SidecarNewCategorySnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarNewCategorySnapshot{
		Version:   nowVersion,
		Read:      now.bookRead.snapshot(),
		CanCreate: now.canCreate(),
		Task:      now.task.snapshot(),
		Choices:   NewSidecarMailCategoryChoiceList(),
		CanSearch: self.settings.LargeCount <= now.choiceCount,
		Query:     now.query,
	}
	if now.book != nil {
		snapshot.Receiver = now.book.place.receiverOf(nil)
		snapshot.VaultErrorId = now.book.unavailable[sidecarDeskPartVault]
		snapshot.SecretsBlocked = now.book.secretsBlocked
		snapshot.Coverage = now.book.coverage
	}
	if created := now.created; created != nil {
		snapshot.Created = &SidecarMailNewCategory{
			Label: created.label, Address: created.address, LoginMissing: created.loginMissing, HasPassword: now.hasPassword,
			CanAddPassword: now.canAddPassword(), PasswordTask: now.passwordTask.snapshot(),
		}
	}
	var heldChoices *sidecarWindow[SidecarMailCategoryChoice]
	if held != nil {
		heldChoices = &held.choices
	}
	snapshot.ChoiceList = sidecarListWindowOf(&now.choices, heldChoices, func(row *SidecarMailCategoryChoice) {
		snapshot.Choices.Add(row)
	})
	return snapshot
}

// The site, as it is typed.
func (self *SidecarNewCategoryViewController) EditSite(text string) {
	self.do(func() {
		state := self.current()
		if state.task.running() || state.created != nil {
			return
		}
		self.site = strings.TrimSpace(text)
		self.change(func(state *sidecarNewCategoryState) {
			state.valid = sidecarMailSiteValid(self.site)
			state.task = sidecarMailTask{}
		})
	})
}

// Makes the category for the site typed, or its login where that alone is
// missing.
func (self *SidecarNewCategoryViewController) Create() {
	self.do(func() {
		if !self.current().canCreate() {
			return
		}
		site := self.site
		before := self.current().task
		self.change(func(state *sidecarNewCategoryState) {
			state.task = sidecarMailTask{state: SidecarMailTaskRunning}
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarDeskCreated, error) {
			created, err := self.source.createCategory(before.pressed(ctx), site)
			if err == nil && (created == nil || created.address == "" || created.label == "") {
				return nil, &sidecarMailRefusal{unknown: true}
			}
			return created, err
		}, func(created *sidecarDeskCreated, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.change(func(state *sidecarNewCategoryState) {
				state.task = sidecarMailTaskOf(err)
				if err == nil {
					state.created = created
				}
			})
			self.desk.readBook()
		})
	})
}

// Draws a password for the login made and saves it, for NewPassword.
func (self *SidecarNewCategoryViewController) AddPassword() {
	self.do(func() {
		state := self.current()
		if !state.canAddPassword() {
			return
		}
		created := *state.created
		self.change(func(state *sidecarNewCategoryState) {
			state.passwordTask = sidecarMailTask{state: SidecarMailTaskRunning}
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
			password, err := self.source.drawPassword(ctx, &sidecarDeskPasswordRules{
				length: self.settings.PasswordLength, capital: true, digits: true, symbols: true,
			})
			if err != nil {
				return "", &sidecarMailRefusal{code: sidecarMailErrorIdOf(err), cause: err}
			}
			return password, self.source.putLogin(ctx, &sidecarDeskLoginChange{
				entryId: created.entryId, username: &created.address, password: &password,
			})
		}, func(password string, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			shows := err == nil && self.showing
			if shows {
				func() {
					self.secretLock.Lock()
					defer self.secretLock.Unlock()
					self.newPassword = password
				}()
			}
			self.change(func(state *sidecarNewCategoryState) {
				state.passwordTask = sidecarMailTaskOf(err)
				state.hasPassword = shows
			})
			self.desk.readBook()
		})
	})
}

// The password that was made, "" for none, and once the screen was hidden: the
// category's login shows it then. Mark a copy as sensitive.
func (self *SidecarNewCategoryViewController) NewPassword() string {
	if !self.checkMember() {
		return ""
	}
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	return self.newPassword
}

// Shows the categories that match alone; "" for all.
func (self *SidecarNewCategoryViewController) Search(query string) {
	self.do(func() {
		self.limit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarNewCategoryState) {
			state.query = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

func (self *SidecarNewCategoryViewController) LoadMore() {
	self.do(func() {
		if self.current().choices.hasOlder {
			self.limit += self.settings.LargeCount - 1
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

func (self *SidecarNewCategoryViewController) Refresh() {
	self.desk.retry()
}

func (self *SidecarNewCategoryViewController) start() {
	self.showing = true
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
}

func (self *SidecarNewCategoryViewController) followDesk() {
	desk := self.desk.current()
	sidecarViewSet(self.sidecarView, func(state *sidecarNewCategoryState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		self.workOut(state)
	})
}

// Works out the categories that show, in a state that is being changed.
func (self *SidecarNewCategoryViewController) workOut(state *sidecarNewCategoryState) {
	categories := []*sidecarDeskCategory{}
	if state.book != nil && !state.book.misses(sidecarDeskPartCategories) {
		for _, category := range state.book.categories {
			if category.state == sidecarDeskCategoryLive {
				categories = append(categories, category)
			}
		}
	}
	choiceCount := len(categories)
	large := self.settings.LargeCount <= choiceCount
	matching := categories
	if query := strings.ToLower(state.query); large && query != "" {
		matching = nil
		for _, category := range categories {
			if category.matches(query) {
				matching = append(matching, category)
			}
		}
	}
	count := len(matching)
	if large {
		matching = matching[:min(count, self.limit)]
	}
	rows := make([]*SidecarMailCategoryChoice, 0, len(matching))
	for _, category := range matching {
		rows = append(rows, &SidecarMailCategoryChoice{Key: category.label, Name: category.name(), Address: category.currentAddress})
	}
	state.choices = self.keeper.keep(&state.choices, rows, count)
	state.choiceCount = choiceCount
}

// A category can be made for the site typed. The one that was made is the only
// one, but for a login it is missing.
func (self *sidecarNewCategoryState) canCreate() bool {
	switch {
	case self.book == nil || !self.bookRead.answered || self.bookRead.failed || self.bookRead.offline,
		self.book.misses(sidecarDeskPartBook) || self.book.misses(sidecarDeskPartVault),
		self.task.running() || !self.valid,
		self.created != nil && !self.created.loginMissing:
		return false
	}
	place := self.book.place
	return place == nil || place.mode != sidecarDeskPlaceElsewhere && (place.mode != sidecarDeskPlacePaired || place.receiverOnline)
}

// A login with no password from here yet. One that may have been set is seen in
// the category, and is not set again.
func (self *sidecarNewCategoryState) canAddPassword() bool {
	if self.created == nil || self.created.entryId == "" || self.created.loginMissing || self.book == nil || self.book.secretsBlocked != "" {
		return false
	}
	switch self.passwordTask.state {
	case SidecarMailTaskNone, SidecarMailTaskRefused, SidecarMailTaskWaiting:
		return true
	}
	return false
}
