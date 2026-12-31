//go:build !ios_extension && !js

package sdk

// sidecar_quick_login_view_controller.go -- the small search window for a login, for
// programs that are no web page (sidecar DESIGN.md §15.8): a shortcut opens it, the
// person types a few letters, and one key copies or types the user name, the password
// or the one-time code. A password and a code take this computer's unlock each time.
//
//	what is asked   Use names the login, what of it, and whether it is copied or typed
//	what comes      TakeUse gives it once and forgets it. The app copies it with the
//	                marks that keep a clipboard's history and its sync from it, or types
//	                it into the window that was in front when the shortcut was pressed,
//	                and into no other
//	the clipboard   the app clears it ClearSeconds after the copy, and as it quits, but
//	                only while what it put there is still there
//
// Nothing here is logged: not what is searched, not a login, not what was copied.

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
)

// What of a login is used. The secrets are SidecarMailSecretPassword and
// SidecarMailSecretCode. Keep these untyped so gomobile exports them on every app
// platform.
const (
	SidecarQuickUserName = "username"
)

// How it is used. Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarQuickCopy = "copy"
	SidecarQuickType = "type"
)

// For how long what was copied stays on the clipboard, a code for as long as it holds.
const sidecarQuickClearSeconds = 60

// Called when the window changed. Read GetSnapshot; the call says nothing more, and
// comes on a Go thread.
type SidecarQuickLoginListener interface {
	QuickLoginChanged()
}

// One login that fits what is typed. Never logged.
type SidecarQuickLogin struct {
	EntryId string `json:"entry_id"`
	// its title, else its site, else its user name
	Title    string `json:"title"`
	Username string `json:"username"`
	// its first site's host, "" for none
	Site        string `json:"site"`
	HasPassword bool   `json:"has_password"`
	HasCode     bool   `json:"has_code"`
}

type SidecarQuickLoginList struct {
	exportedList[*SidecarQuickLogin]
}

func NewSidecarQuickLoginList() *SidecarQuickLoginList {
	return &SidecarQuickLoginList{exportedList: *newExportedList[*SidecarQuickLogin]()}
}

// Never logged.
type SidecarQuickLoginSnapshot struct {
	Version int64 `json:"version"`
	// of the logins. Empty where Burner holds none
	Read *SidecarReadState `json:"read"`
	// what is typed
	Query string `json:"query"`
	// the logins that fit it, the best first; all by name where nothing is typed
	Logins *SidecarQuickLoginList `json:"logins"`
	// more fit than are listed: type more letters
	More bool `json:"more"`
	// the login that Use was pressed for, "" for none, and what became of it: Running
	// while the person unlocks, Done once TakeUse has it. What the person ended
	// themselves is no refusal
	EntryId string           `json:"entry_id"`
	Task    *SidecarMailTask `json:"task"`
	// the app holds the logins itself: it asks for the device's unlock first and then
	// says so to Unlocked. 0 for nothing to ask
	Unlock int64 `json:"unlock"`
}

// What the app copies or types, once. Never logged.
type SidecarQuickUse struct {
	// SidecarQuickCopy or SidecarQuickType
	How  string `json:"how"`
	Text string `json:"text"`
	// a clipboard's history and sync must not have it
	Secret bool `json:"secret"`
	// clear the clipboard after so many seconds, 0 for never
	ClearSeconds int `json:"clear_seconds"`
}

// Leaves the memory as soon as the app lets go of it.
func (self *SidecarQuickUse) Forget() {
	self.Text = ""
}

// What the window reads.
type sidecarQuickLoginSource interface {
	sidecarViewMember
	readQuickLogins(ctx context.Context) ([]*SidecarVaultEntry, error)
	readSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error)
	unlocksItself() bool
}

type sidecarQuickLoginSettings struct {
	View *sidecarViewSettings
	// the most logins that are listed
	LoginMaxCount int
	// what is ready and was not taken is forgotten after this
	TakeTimeout time.Duration
}

func defaultSidecarQuickLoginSettings() *sidecarQuickLoginSettings {
	return &sidecarQuickLoginSettings{View: defaultSidecarViewSettings(), LoginMaxCount: 30, TakeTimeout: 10 * time.Second}
}

type sidecarQuickLoginState struct {
	read   sidecarRead
	logins []*sidecarQuickEntry
	query  string

	entryId string
	task    sidecarMailTask
	unlock  int64
	ready   *SidecarQuickUse
}

// A login as the search reads it.
type sidecarQuickEntry struct {
	row SidecarQuickLogin
	// what is searched, in lower case: title, user name, sites
	words []string
}

// The window. Its methods return at once and are safe for concurrent use.
type SidecarQuickLoginViewController struct {
	*sidecarView[sidecarQuickLoginState]
	source   sidecarQuickLoginSource
	settings *sidecarQuickLoginSettings

	// the view's goroutine's own
	reader *sidecarReader[sidecarQuickLoginState, []*SidecarVaultEntry]
	asks   sidecarViewAsks
	takes  sidecarViewAsks
	number int64
	// what the unlock is for
	waiting func()
}

// The search window over Burner's logins, for the member signed in to api. The app opens
// one with the window and closes it with the window.
func (self *Sidecar) OpenQuickLoginViewController(api *Api) *SidecarQuickLoginViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarQuickLoginViewController(self.ctx, source, defaultSidecarQuickLoginSettings())
}

// See sidecarQuickLoginSource.
func (self *sidecarMailOwnerSource) readQuickLogins(ctx context.Context) ([]*SidecarVaultEntry, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*SidecarVaultEntry, error) {
		return mail.backend.vaultEntries(ctx)
	})
}

func newSidecarQuickLoginViewController(ctx context.Context, source sidecarQuickLoginSource, settings *sidecarQuickLoginSettings) *SidecarQuickLoginViewController {
	self := &SidecarQuickLoginViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarQuickLoginState{}, sidecarViewHooks[sidecarQuickLoginState]{
		member: source,
		left:   func(state *sidecarQuickLoginState) { state.read.hidden = SidecarReadNotAllowed },
		start:  func() { self.reader.ask(false) },
		// the window is closed or hidden: nothing of it waits for the next time
		forget: func(state *sidecarQuickLoginState) {
			if state.ready != nil {
				state.ready.Forget()
			}
			state.ready, state.query, state.entryId, state.task, state.unlock = nil, "", "", sidecarMailTask{}, 0
			if state.read.hidden != "" {
				state.logins = nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarQuickLoginState, []*SidecarVaultEntry]{
		view:   self.sidecarView,
		readOf: func(state *sidecarQuickLoginState) *sidecarRead { return &state.read },
		read:   source.readQuickLogins,
		set: func(state *sidecarQuickLoginState, entries []*SidecarVaultEntry) bool {
			state.logins = sidecarQuickEntriesOf(entries)
			return len(state.logins) == 0
		},
	}
	return self
}

func (self *SidecarQuickLoginViewController) AddListener(listener SidecarQuickLoginListener) Sub {
	return self.listen(listener.QuickLoginChanged)
}

// Reads the logins again: the person's Retry.
func (self *SidecarQuickLoginViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// What the person has typed.
func (self *SidecarQuickLoginViewController) SetQuery(query string) {
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarQuickLoginState) { state.query = query })
	})
}

// Copies or types something of a login: SidecarQuickUserName, SidecarMailSecretPassword
// or SidecarMailSecretCode, by SidecarQuickCopy or SidecarQuickType.
func (self *SidecarQuickLoginViewController) Use(entryId string, what string, how string) {
	entryId = idTextOf(entryId)
	self.do(func() {
		state := self.current()
		entry := state.entry(entryId)
		if entry == nil || state.task.running() || state.read.hidden != "" || how != SidecarQuickCopy && how != SidecarQuickType {
			return
		}
		self.forgetReady()
		if what == SidecarQuickUserName && entry.row.Username != "" {
			self.setReady(entryId, &SidecarQuickUse{How: how, Text: entry.row.Username})
			return
		}
		if (what != SidecarMailSecretPassword || !entry.row.HasPassword) && (what != SidecarMailSecretCode || !entry.row.HasCode) {
			return
		}
		read := func() { self.readUse(entryId, what, how) }
		if self.source.unlocksItself() {
			read()
			return
		}
		self.number += 1
		number := self.number
		self.waiting = read
		sidecarViewSet(self.sidecarView, func(state *sidecarQuickLoginState) {
			state.entryId, state.task, state.unlock = entryId, sidecarMailTask{state: SidecarMailTaskRunning}, number
		})
	})
}

// What came of the device's own prompt for the snapshot's Unlock with this number. A
// device with no lock to ask for counts as unlocked.
func (self *SidecarQuickLoginViewController) Unlocked(number int64, ok bool) {
	self.do(func() {
		if self.current().unlock != number || number == 0 || self.waiting == nil {
			return
		}
		read := self.waiting
		self.waiting = nil
		sidecarViewSet(self.sidecarView, func(state *sidecarQuickLoginState) {
			state.unlock = 0
			if !ok {
				state.entryId, state.task = "", sidecarMailTask{}
			}
		})
		if ok {
			read()
		}
	})
}

func (self *SidecarQuickLoginViewController) readUse(entryId string, what string, how string) {
	sidecarViewSet(self.sidecarView, func(state *sidecarQuickLoginState) {
		state.entryId, state.task = entryId, sidecarMailTask{state: SidecarMailTaskRunning}
	})
	sidecarViewAskOnce(self.sidecarView, &self.asks, func(ctx context.Context) (*sidecarDeskSecret, error) {
		return self.source.readSecret(ctx, entryId, what)
	}, func(secret *sidecarDeskSecret, err error) {
		if err == nil && secret.text == "" {
			err = errSidecarMailReadEmpty
		}
		if err != nil {
			sidecarViewSet(self.sidecarView, func(state *sidecarQuickLoginState) {
				state.task = sidecarMailTask{state: SidecarMailTaskRefused, errorId: sidecarMailErrorIdOf(err)}
				if SidecarUnlockKindOf(state.task.errorId) == SidecarUnlockKindQuiet {
					state.entryId, state.task = "", sidecarMailTask{}
				}
			})
			return
		}
		use := &SidecarQuickUse{How: how, Text: secret.text, Secret: true}
		if how == SidecarQuickCopy {
			use.ClearSeconds = sidecarQuickClearSeconds
			if 0 < secret.expiresMillis {
				left := int(time.Until(time.UnixMilli(secret.expiresMillis)) / time.Second)
				use.ClearSeconds = min(use.ClearSeconds, max(left, 1))
			}
		}
		self.setReady(entryId, use)
	})
}

// Has use for the app to take, for a short while.
func (self *SidecarQuickLoginViewController) setReady(entryId string, use *SidecarQuickUse) {
	sidecarViewSet(self.sidecarView, func(state *sidecarQuickLoginState) {
		state.entryId, state.task, state.ready = entryId, sidecarMailTask{state: SidecarMailTaskDone}, use
	})
	sidecarViewAsk(self.sidecarView, &self.takes, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.TakeTimeout)
	}, func(bool, error) { self.forgetReady() })
}

func (self *SidecarQuickLoginViewController) forgetReady() {
	self.takes.drop()
	self.change(func(state *sidecarQuickLoginState) {
		if state.ready != nil {
			state.ready.Forget()
			state.ready = nil
		}
	})
}

// What Use made ready, once: nil before its task is Done, and for a second asking.
func (self *SidecarQuickLoginViewController) TakeUse() *SidecarQuickUse {
	var taken *SidecarQuickUse
	self.change(func(state *sidecarQuickLoginState) {
		if state.ready != nil {
			copied := *state.ready
			taken, state.ready = &copied, nil
		}
	})
	return taken
}

func (self *sidecarQuickLoginState) entry(entryId string) *sidecarQuickEntry {
	for _, entry := range self.logins {
		if entry.row.EntryId == entryId {
			return entry
		}
	}
	return nil
}

// The live logins that hold something to use, by their titles.
func sidecarQuickEntriesOf(entries []*SidecarVaultEntry) []*sidecarQuickEntry {
	logins := []*sidecarQuickEntry{}
	for _, entry := range entries {
		if entry == nil || entry.EntryId == nil || entry.State != sidecarDeskCategoryLive {
			continue
		}
		urls := []string{}
		if entry.Urls != nil {
			urls = entry.Urls.getAll()
		}
		site := ""
		hosts := []string{}
		for _, value := range urls {
			if host := sidecarQuickHost(value); host != "" {
				hosts = append(hosts, strings.ToLower(host))
				site = cmp.Or(site, host)
			}
		}
		user := cmp.Or(entry.Username, entry.Address)
		row := SidecarQuickLogin{
			EntryId: entry.EntryId.String(), Title: sidecarMailLine(cmp.Or(entry.Title, site, user)), Username: sidecarMailLine(user), Site: sidecarMailLine(site),
			HasPassword: entry.HasPassword || entry.Password != "", HasCode: entry.HasTotp,
		}
		if row.Username == "" && !row.HasPassword && !row.HasCode {
			continue
		}
		words := append([]string{strings.ToLower(row.Title), strings.ToLower(row.Username)}, hosts...)
		logins = append(logins, &sidecarQuickEntry{row: row, words: words})
	}
	slices.SortStableFunc(logins, func(a *sidecarQuickEntry, b *sidecarQuickEntry) int {
		return cmp.Or(strings.Compare(a.words[0], b.words[0]), strings.Compare(a.words[1], b.words[1]))
	})
	return logins
}

// The host of a site as a login keeps it, "" for none.
func sidecarQuickHost(value string) string {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	site, err := url.Parse(value)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(site.Hostname(), "www.")
}

// How well a login fits: 0 for not at all. Every word that is typed is in it, and one that begins with it comes first.
func (self *sidecarQuickEntry) fits(query string) int {
	rank := 1
	for _, typed := range strings.Fields(strings.ToLower(query)) {
		best := 0
		for i, word := range self.words {
			switch {
			case strings.HasPrefix(word, typed) && i == 0:
				best = max(best, 4)
			case strings.HasPrefix(word, typed):
				best = max(best, 3)
			case strings.Contains(word, typed):
				best = max(best, 2)
			}
		}
		if best == 0 {
			return 0
		}
		rank += best
	}
	return rank
}

// The window now.
func (self *SidecarQuickLoginViewController) GetSnapshot() *SidecarQuickLoginSnapshot {
	return self.GetSnapshotSince(0)
}

// The window now, for an app that holds version.
func (self *SidecarQuickLoginViewController) GetSnapshotSince(version int64) *SidecarQuickLoginSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarQuickLoginSnapshot{
		Version: nowVersion, Read: now.read.snapshot(), Query: now.query, Logins: NewSidecarQuickLoginList(),
		EntryId: now.entryId, Task: now.task.snapshot(), Unlock: now.unlock,
	}
	if now.read.hidden != "" {
		return snapshot
	}
	type fit struct {
		entry *sidecarQuickEntry
		rank  int
	}
	fits := []fit{}
	for _, entry := range now.logins {
		if rank := entry.fits(now.query); rank != 0 {
			fits = append(fits, fit{entry: entry, rank: rank})
		}
	}
	slices.SortStableFunc(fits, func(a fit, b fit) int { return b.rank - a.rank })
	for i, fit := range fits {
		if i == self.settings.LoginMaxCount {
			snapshot.More = true
			break
		}
		row := fit.entry.row
		snapshot.Logins.Add(&row)
	}
	return snapshot
}
