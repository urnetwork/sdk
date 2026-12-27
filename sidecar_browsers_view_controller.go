//go:build !ios_extension && !js

package sdk

// sidecar_browsers_view_controller.go -- the web browsers that may ask Burner for a
// login, a code, an address or a passkey (sidecar DESIGN.md §15.8 and §18.8, the
// sidecar's mail_browser.go). URnetwork's extension asks in the browser and shows a
// number, this list shows the same number with the browser's name, and the person
// allows it here, which takes this computer's unlock. Every use of a login takes an
// unlock of its own after that.
//
// An app opens one for as long as it runs: Waiting has what asks now, for its
// question over any screen, and the page in Burner's settings shows both lists. It
// reads again when the daemon says that a browser asks, so it costs nothing else.
//
// Nothing here is a secret. No browser's id is logged.

import (
	"context"
	"maps"
	"slices"
	"time"
)

// What a browser's task is of (SidecarBrowser.Act). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarBrowserActNone   = ""
	SidecarBrowserActAllow  = "allow"
	SidecarBrowserActRefuse = "refuse"
	SidecarBrowserActRemove = "remove"
)

// Why no browser can ask this app (SidecarBrowsersSnapshot.Blocked). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarBrowsersBlockedNone = ""
	// the app runs in a sandbox that no browser can start it from
	SidecarBrowsersBlockedSandbox = "sandbox"
	// this app holds the logins itself and serves no browser
	SidecarBrowsersBlockedApp = "app"
)

// Called when the browsers changed. Read GetSnapshot; the call says nothing more, and
// comes on a Go thread.
type SidecarBrowsersListener interface {
	BrowsersChanged()
}

// One browser. Never logged.
type SidecarBrowser struct {
	Id string `json:"id"`
	// as the system calls its program
	Name string `json:"name"`
	// of one that may ask: since when, and its last use, 0 for none
	PairedMillis int64 `json:"paired_millis"`
	UsedMillis   int64 `json:"used_millis"`
	// of one that asks to: the number that the browser shows too, and until when
	Code        string `json:"code"`
	UntilMillis int64  `json:"until_millis"`
	// Allow, Refuse and Remove work for it now
	CanAct bool `json:"can_act"`
	// a SidecarBrowserAct* value, and what became of it. An allowance that the person
	// didn't unlock for has a SidecarUnlock* id
	Act  string           `json:"act"`
	Task *SidecarMailTask `json:"task"`
}

type SidecarBrowserList struct {
	exportedList[*SidecarBrowser]
}

func NewSidecarBrowserList() *SidecarBrowserList {
	return &SidecarBrowserList{exportedList: *newExportedList[*SidecarBrowser]()}
}

// Where the extension is, for a browser without it.
type SidecarBrowserStore struct {
	// the browsers it is for
	Name string `json:"name"`
	Url  string `json:"url"`
}

type SidecarBrowserStoreList struct {
	exportedList[*SidecarBrowserStore]
}

func NewSidecarBrowserStoreList() *SidecarBrowserStoreList {
	return &SidecarBrowserStoreList{exportedList: *newExportedList[*SidecarBrowserStore]()}
}

// Never logged.
type SidecarBrowsersSnapshot struct {
	Version int64 `json:"version"`
	// of both lists. Empty where no browser may ask and none does
	Read *SidecarReadState `json:"read"`
	// a SidecarBrowsersBlocked* value: the page says so in place of its lists
	Blocked string `json:"blocked"`
	// those that may ask, the last allowed first
	Browsers *SidecarBrowserList `json:"browsers"`
	// those that ask to, the oldest first: the app asks the person about the first
	Waiting *SidecarBrowserList `json:"waiting"`
	// where to get the extension
	Stores *SidecarBrowserStoreList `json:"stores"`
}

type sidecarBrowsersRead struct {
	blocked  string
	browsers []*SidecarBrowser
	waiting  []*SidecarBrowser
}

// What the screen reads and changes.
type sidecarBrowsersSource interface {
	sidecarViewMember
	// Tells changed when a browser asks or the lists changed.
	listenBrowsers(changed func()) Sub
	readBrowsers(ctx context.Context) (*sidecarBrowsersRead, error)
	// act is a SidecarBrowserAct* value. The lists after it.
	actOnBrowser(ctx context.Context, act string, id string) (*sidecarBrowsersRead, error)
}

type sidecarBrowsersSettings struct {
	View *sidecarViewSettings
	// how long after a browser's asking ended the lists are read again
	EndedDelay time.Duration
}

func defaultSidecarBrowsersSettings() *sidecarBrowsersSettings {
	return &sidecarBrowsersSettings{View: defaultSidecarViewSettings(), EndedDelay: 1 * time.Second}
}

type sidecarBrowserTask struct {
	act  string
	task sidecarMailTask
}

type sidecarBrowsersState struct {
	read  sidecarRead
	lists sidecarBrowsersRead
	// by the browser's id
	tasks map[string]sidecarBrowserTask
}

// The browsers. Its methods return at once and are safe for concurrent use.
type SidecarBrowsersViewController struct {
	*sidecarView[sidecarBrowsersState]
	source   sidecarBrowsersSource
	settings *sidecarBrowsersSettings
	told     sidecarViewFold

	// the view's goroutine's own
	reader *sidecarReader[sidecarBrowsersState, *sidecarBrowsersRead]
	sends  sidecarViewSends
	ends   sidecarViewAsks
}

func newSidecarBrowsersViewController(ctx context.Context, source sidecarBrowsersSource, settings *sidecarBrowsersSettings) *SidecarBrowsersViewController {
	self := &SidecarBrowsersViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarBrowsersState{}, sidecarViewHooks[sidecarBrowsersState]{
		member: source,
		left: func(state *sidecarBrowsersState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.keep(source.listenBrowsers(func() {
				self.told.do(self.do, func() { self.reader.ask(false) })
			}))
			self.reader.ask(false)
		},
		forget: func(state *sidecarBrowsersState) {
			if state.read.hidden != "" {
				state.lists, state.tasks = sidecarBrowsersRead{}, nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarBrowsersState, *sidecarBrowsersRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarBrowsersState) *sidecarRead { return &state.read },
		read:   source.readBrowsers,
		set:    func(state *sidecarBrowsersState, lists *sidecarBrowsersRead) bool { return state.setLists(lists) },
		done:   func(error) { self.waitForEnd() },
	}
	return self
}

// Sets both lists, and lets go of what is known of browsers that are in neither.
func (self *sidecarBrowsersState) setLists(lists *sidecarBrowsersRead) (empty bool) {
	self.lists = *lists
	tasks := map[string]sidecarBrowserTask{}
	for _, browser := range slices.Concat(lists.browsers, lists.waiting) {
		if task, ok := self.tasks[browser.Id]; ok {
			tasks[browser.Id] = task
		}
	}
	self.tasks = tasks
	return len(lists.browsers) == 0 && len(lists.waiting) == 0
}

// Reads again once the first of the browsers that ask has given up.
func (self *SidecarBrowsersViewController) waitForEnd() {
	first := int64(0)
	for _, browser := range self.current().lists.waiting {
		if first == 0 || browser.UntilMillis < first {
			first = browser.UntilMillis
		}
	}
	if first == 0 {
		self.ends.drop()
		return
	}
	wait := max(time.Until(time.UnixMilli(first)), 0) + self.settings.EndedDelay
	sidecarViewAsk(self.sidecarView, &self.ends, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(waited bool, err error) {
		if err == nil {
			self.reader.ask(false)
		}
	})
}

func (self *SidecarBrowsersViewController) AddListener(listener SidecarBrowsersListener) Sub {
	return self.listen(listener.BrowsersChanged)
}

// Reads them again: the person's Retry.
func (self *SidecarBrowsersViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Lets a browser that asks ask Burner from now on, once the person unlocked this
// computer for it: they saw the same number in the browser.
func (self *SidecarBrowsersViewController) Allow(id string) {
	self.do(func() { self.act(id, SidecarBrowserActAllow) })
}

// Turns a browser that asks down.
func (self *SidecarBrowsersViewController) Refuse(id string) {
	self.do(func() { self.act(id, SidecarBrowserActRefuse) })
}

// Takes the right back from a browser that has it.
func (self *SidecarBrowsersViewController) Remove(id string) {
	self.do(func() { self.act(id, SidecarBrowserActRemove) })
}

func (self *SidecarBrowsersViewController) act(id string, act string) {
	state := self.current()
	rows := state.lists.waiting
	if act == SidecarBrowserActRemove {
		rows = state.lists.browsers
	}
	if state.read.hidden != "" || !slices.ContainsFunc(rows, func(browser *SidecarBrowser) bool { return browser.Id == id }) {
		return
	}
	last := state.tasks[id].task
	if last.running() {
		return
	}
	set := func(task sidecarMailTask) {
		sidecarViewSet(self.sidecarView, func(state *sidecarBrowsersState) {
			state.tasks = maps.Clone(state.tasks)
			if state.tasks == nil {
				state.tasks = map[string]sidecarBrowserTask{}
			}
			state.tasks[id] = sidecarBrowserTask{act: act, task: task}
		})
	}
	set(sidecarMailTask{state: SidecarMailTaskRunning})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarBrowsersRead, error) {
		return self.source.actOnBrowser(ctx, act, id)
	}, func(lists *sidecarBrowsersRead, err error) {
		task := sidecarMailTaskOf(err)
		if err != nil && SidecarUnlockKindOf(sidecarMailErrorIdOf(err)) == SidecarUnlockKindQuiet {
			// the person closed the prompt themselves
			task = sidecarMailTask{}
		}
		set(task)
		if err == nil && lists != nil {
			sidecarViewSet(self.sidecarView, func(state *sidecarBrowsersState) { state.setLists(lists) })
			self.waitForEnd()
			return
		}
		// what stands, whatever came of it
		self.reader.ask(false)
	})
}

// The browsers now.
func (self *SidecarBrowsersViewController) GetSnapshot() *SidecarBrowsersSnapshot {
	return self.GetSnapshotSince(0)
}

// The browsers now, for an app that holds version.
func (self *SidecarBrowsersViewController) GetSnapshotSince(version int64) *SidecarBrowsersSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarBrowsersSnapshot{
		Version: nowVersion, Read: now.read.snapshot(), Blocked: now.lists.blocked,
		Browsers: NewSidecarBrowserList(), Waiting: NewSidecarBrowserList(), Stores: NewSidecarBrowserStoreList(),
	}
	for _, store := range sidecarBrowserStores {
		row := *store
		snapshot.Stores.Add(&row)
	}
	if now.read.hidden != "" {
		return snapshot
	}
	for _, rows := range []struct {
		from []*SidecarBrowser
		to   *SidecarBrowserList
	}{{now.lists.browsers, snapshot.Browsers}, {now.lists.waiting, snapshot.Waiting}} {
		for _, browser := range rows.from {
			row, last := *browser, now.tasks[browser.Id]
			row.Name = sidecarMailLine(browser.Name)
			row.Act, row.Task, row.CanAct = last.act, last.task.snapshot(), !last.task.running()
			rows.to.Add(&row)
		}
	}
	return snapshot
}

// The extension's pages in the browsers' stores.
var sidecarBrowserStores = []*SidecarBrowserStore{
	{Name: "Chrome", Url: "https://chromewebstore.google.com/detail/urnetwork/kpnklgbgjkihebbieiggfeokkddjbkfb"},
	{Name: "Edge", Url: "https://microsoftedge.microsoft.com/addons/detail/urnetwork/jegjndonglfogpmldpmokincfecdombi"},
	{Name: "Firefox", Url: "https://addons.mozilla.org/firefox/addon/urnetwork/"},
}
