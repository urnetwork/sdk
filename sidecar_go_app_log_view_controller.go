//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_app_log_view_controller.go -- what a Go app printed, on one device:
// the end of it on its page, and all of it with a search (DESIGN-UI T76). The
// newest line is the last. The core keeps the log; the controller holds a window
// of it, however much is printed. The log of another device comes through the
// person's vault: it is asked for while the page is shown, and a device that is off
// has left the end of the log behind (AsOfMillis).

import (
	"cmp"
	"context"
	"sync"
	"time"
)

// How many lines the Go app's own page shows of its log.
const sidecarGoAppLogTailCount = 12

// How often a shown log of another device is read again without news: the device
// goes on telling while somebody looks.
const sidecarGoAppLogLookInterval = 45 * time.Second

// Who wrote a line (SidecarGoAppLogRow.StreamId).
const (
	// the Go app, by either of its outputs: the core keeps them as one
	SidecarGoAppLogOut = "out"
	// this app, about the Go app: show it as the app's own words, so that no Go app
	// can print one like it
	SidecarGoAppLogApp = "app"
)

type SidecarGoAppLogChangeListener interface {
	GoAppLogChanged()
}

// A line of the log. Immutable.
type SidecarGoAppLogRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// rises with each line of its device's log, over every run
	Number   int64 `json:"number"`
	AtMillis int64 `json:"at_millis"`
	// a SidecarGoAppLog* value
	StreamId string `json:"stream_id"`
	// untrusted
	Text string `json:"text"`
}

func (self *SidecarGoAppLogRow) rowKey() string {
	return self.Key
}

func (self *SidecarGoAppLogRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarGoAppLogRowList struct {
	exportedList[*SidecarGoAppLogRow]
}

func NewSidecarGoAppLogRowList() *SidecarGoAppLogRowList {
	return &SidecarGoAppLogRowList{
		exportedList: *newExportedList[*SidecarGoAppLogRow](),
	}
}

// The log as it is now. Immutable.
type SidecarGoAppLogSnapshot struct {
	Version int64 `json:"version"`
	// Empty: it has printed nothing yet, or with a search nothing that holds it.
	// Unavailable: the log is on a device that is off, and nothing of it was left
	// behind
	Read *SidecarReadState `json:"read"`
	// the device whose log it is, "" for this one
	DeviceId string `json:"device_id"`
	// that device is off: this is its log as it was then. 0 for the log as it is
	AsOfMillis int64 `json:"as_of_millis"`

	// how many of the last rows the Go app's own page shows
	TailCount int `json:"tail_count"`
	// there is more than that, so offer all of it
	HasMore bool `json:"has_more"`
	// offer a search, and what is looked for
	CanSearch bool   `json:"can_search"`
	Search    string `json:"search"`

	List *SidecarListWindow      `json:"list"`
	Rows *SidecarGoAppLogRowList `json:"rows"`
}

type sidecarGoAppLogState struct {
	read     sidecarRead
	window   sidecarWindow[SidecarGoAppLogRow]
	deviceId string
	search   string

	asOfMillis int64
}

// The pages of one search of one device's log. Safe for concurrent use.
type sidecarGoAppLogPages struct {
	source sidecarGoAppsSource
	key    string

	stateLock sync.Mutex
	deviceId  string
	search    string
}

func (self *sidecarGoAppLogPages) set(deviceId string, search string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deviceId, self.search = deviceId, search
}

func (self *sidecarGoAppLogPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarGoAppLogRow]) (*sidecarPage[SidecarGoAppLogRow], error) {
	deviceId, search := func() (string, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.deviceId, self.search
	}()
	page, err := self.source.logPage(ctx, self.key, deviceId, search, request)
	if err != nil || page == nil {
		return nil, err
	}
	for _, row := range page.rows {
		row.Text = sidecarShownText(row.Text)
	}
	return page, nil
}

type SidecarGoAppLogViewController struct {
	*sidecarView[sidecarGoAppLogState]
	pages *sidecarGoAppLogPages

	// the goroutine's own
	list  *sidecarList[sidecarGoAppLogState, SidecarGoAppLogRow]
	looks sidecarViewAsks
}

// Opens the log of the Go app with key, a row's or its page's,
// on this device.
func (self *Sidecar) OpenGoAppLogViewController(api *Api, key string) *SidecarGoAppLogViewController {
	return newSidecarGoAppLogViewController(self.ctx, newSidecarGoAppsSource(self, api), key, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func newSidecarGoAppLogViewController(
	ownerCtx context.Context,
	source sidecarGoAppsSource,
	key string,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarGoAppLogViewController {
	self := &SidecarGoAppLogViewController{
		pages: &sidecarGoAppLogPages{source: source, key: key},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarGoAppLogState{}, sidecarViewHooks[sidecarGoAppLogState]{
		member: source,
		left: func(state *sidecarGoAppLogState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.keep(source.follow(func(changed string, logOnly bool) {
				if changed == "" || changed == key {
					// the list paces the reads of news by itself
					self.do(func() { self.list.refresh(false) })
				}
			}))
			self.list.open()
			self.look()
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarGoAppLogState, SidecarGoAppLogRow]{
		source:   self.pages,
		settings: listSettings,
		windowOf: func(state *sidecarGoAppLogState) *sidecarWindow[SidecarGoAppLogRow] { return &state.window },
		readOf:   func(state *sidecarGoAppLogState) *sidecarRead { return &state.read },
		compare: func(a *SidecarGoAppLogRow, b *SidecarGoAppLogRow) int {
			return cmp.Compare(a.Number, b.Number)
		},
		setFacts: func(state *sidecarGoAppLogState, facts any) {
			state.asOfMillis, _ = facts.(int64)
		},
	})
	return self
}

// Reads another device's log again now and then while it is shown.
func (self *SidecarGoAppLogViewController) look() {
	sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, sidecarViewWait(ctx, sidecarGoAppLogLookInterval)
	}, func(_ struct{}, err error) {
		if err != nil {
			return
		}
		if self.current().deviceId != "" {
			self.list.refresh(false)
		}
		self.look()
	})
}

func (self *SidecarGoAppLogViewController) AddListener(listener SidecarGoAppLogChangeListener) Sub {
	return self.listen(listener.GoAppLogChanged)
}

func (self *SidecarGoAppLogViewController) GetSnapshot() *SidecarGoAppLogSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, its rows as what changed since the version the app holds.
func (self *SidecarGoAppLogViewController) GetSnapshotSince(version int64) *SidecarGoAppLogSnapshot {
	state, nowVersion, held := self.since(version)
	snapshot := &SidecarGoAppLogSnapshot{
		Version:  nowVersion,
		Read:     state.read.snapshot(),
		DeviceId: state.deviceId, AsOfMillis: state.asOfMillis,
		TailCount: min(sidecarGoAppLogTailCount, len(state.window.rows)),
		HasMore:   sidecarGoAppLogTailCount < len(state.window.rows) || state.window.hasOlder,
		CanSearch: sidecarSizeMediumCount < max(state.window.totalCount, len(state.window.rows)) || state.search != "",
		Search:    state.search,
		Rows:      NewSidecarGoAppLogRowList(),
	}
	var heldWindow *sidecarWindow[SidecarGoAppLogRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, func(row *SidecarGoAppLogRow) {
		snapshot.Rows.Add(row)
	})
	return snapshot
}

// Reads what is shown again: the person's pull or Retry.
func (self *SidecarGoAppLogViewController) Refresh() {
	self.do(func() {
		if !self.stopped {
			self.list.refresh(true)
		}
	})
}

// Shows the log of another device it runs on, "" for this one.
func (self *SidecarGoAppLogViewController) SetDevice(deviceId string) {
	deviceId = idTextOf(deviceId)
	self.do(func() { self.show(deviceId, self.current().search) })
}

// Finds the lines with search in them; "" for all. It goes to the newest.
func (self *SidecarGoAppLogViewController) SetSearch(search string) {
	self.do(func() { self.show(self.current().deviceId, search) })
}

func (self *SidecarGoAppLogViewController) show(deviceId string, search string) {
	state := self.current()
	if state.deviceId == deviceId && state.search == search {
		return
	}
	self.pages.set(deviceId, search)
	self.change(func(state *sidecarGoAppLogState) {
		if state.deviceId != deviceId {
			// another log: none of these rows is of it
			state.window, state.read, state.asOfMillis = sidecarWindow[SidecarGoAppLogRow]{}, sidecarRead{}, 0
		}
		state.deviceId, state.search = deviceId, search
	})
	if self.list.opened {
		self.list.openNewest()
	}
}

// Goes to the newest line, from wherever the person is.
func (self *SidecarGoAppLogViewController) OpenNewest() {
	self.do(self.list.openNewest)
}

// Further up the log, near the start of the rows held.
func (self *SidecarGoAppLogViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Further down.
func (self *SidecarGoAppLogViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the person is at the end of the log, where new lines come in.
func (self *SidecarGoAppLogViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}
