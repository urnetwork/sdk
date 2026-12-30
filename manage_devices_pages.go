//go:build !ios_extension && !sidecar_page

package sdk

// manage_devices_pages.go -- the devices page of a network of any size: search,
// the filter, the counts and the pages (manage_devices_view_controller.go holds
// the page's other state).
//
// The server searches, orders and counts (GET /network/clients with
// `order=recent`): connected devices first, then by when they were last seen.
// The controller holds a window of the rows, never all of them. A list that is
// scrolled on past the window drops rows at the other end, and LoadBefore reads
// those again. This device is read by itself, so it is first wherever the
// window is.
//
// The hosted proxies come whole from their own list, and are searched, filtered
// and put in their place here. One whose place is past the window waits until
// the window gets there.
//
// An answer for an earlier search or filter is dropped.
//
// A device that was read again keeps its newest row alone, wherever that is: it
// can move while the pages are read.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	ManageDevicesFilterAll = "all"
	// the ones that take a slot now
	ManageDevicesFilterConnected = "connected"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// there are rows, or the list is not loaded
	ManageDevicesEmptyNone      = ""
	ManageDevicesEmptyNoDevices = "no_devices"
	// nothing matches the search
	ManageDevicesEmptyNoMatch = "no_match"
	// no search, and nothing is connected
	ManageDevicesEmptyNoneConnected = "none_connected"
)

// the next rows could not be loaded, and the rows before stay; LoadMore or
// LoadBefore tries again
const ManageDevicesErrorLoadMoreFailed = "load_more_failed"

// manageDevicesPageSettings tunes the pages.
type manageDevicesPageSettings struct {
	// the rows that one read asks for
	PageLimit int
	// a page is read on until it has this many rows, or the list ends: a search
	// in a very large network can come back with few of them, or none
	PageMinRowCount int
	// the pages that the window holds
	WindowPageCount int
	// the page shows its search from this many devices on
	SearchMinDeviceCount int
	// how long the typing rests before the server is asked
	SearchDelay time.Duration
	// the delay of SearchDelay; time.After, replaced only by tests
	searchAfter func(timeout time.Duration) <-chan time.Time
}

func defaultManageDevicesPageSettings() *manageDevicesPageSettings {
	return &manageDevicesPageSettings{
		PageLimit:            networkClientsPageLimit,
		PageMinRowCount:      20,
		WindowPageCount:      5,
		SearchMinDeviceCount: 10,
		SearchDelay:          300 * time.Millisecond,
		searchAfter:          time.After,
	}
}

// One device or hosted proxy as it was read.
type managedDeviceRow struct {
	ManagedDevice
	// a search looks here too, where the row shows the name
	description string
}

func managedDeviceRowsOf(clients *NetworkClientInfoList, kind string, thisClientId *Id) (rows []*managedDeviceRow) {
	if clients == nil {
		return
	}
	for _, client := range clients.getAll() {
		if client == nil || client.ClientId == nil {
			continue
		}
		name := client.DeviceName
		if name == "" {
			name = client.DeviceDescription
		}
		var lastSeenTime int64
		if client.AuthTime != nil {
			lastSeenTime = client.AuthTime.UnixMilli()
		}
		rows = append(rows, &managedDeviceRow{
			ManagedDevice: ManagedDevice{
				ClientId:     client.ClientId,
				Kind:         kind,
				Name:         name,
				Spec:         client.DeviceSpec,
				ThisDevice:   thisClientId != nil && *thisClientId == *client.ClientId,
				Connected:    client.Connections != nil && 0 < client.Connections.Len(),
				LastSeenTime: lastSeenTime,
			},
			description: client.DeviceDescription,
		})
	}
	return
}

// Whether the list has a before b, in the server's order: the connected ones
// first, then the last signed in, then by client id, the later one first.
func managedDeviceRowBefore(a *managedDeviceRow, b *managedDeviceRow) bool {
	switch {
	case a.Connected != b.Connected:
		return a.Connected
	case a.LastSeenTime != b.LastSeenTime:
		return b.LastSeenTime < a.LastSeenTime
	default:
		return 0 < a.ClientId.Cmp(b.ClientId)
	}
}

// Whether the query lists a row, by the server's rule for its own.
func (self networkClientsQuery) lists(row *managedDeviceRow) bool {
	if self.filterId == ManageDevicesFilterConnected && !row.Connected {
		return false
	}
	if self.search == "" || strings.EqualFold(self.search, row.ClientId.String()) {
		return true
	}
	search := strings.ToLower(self.search)
	return slices.ContainsFunc([]string{row.Name, row.description, row.Spec}, func(text string) bool {
		return strings.Contains(strings.ToLower(text), search)
	})
}

// Rows of the window that are read again, and dropped, together.
type manageDevicesPage struct {
	// what they were read after, and what the rows after them are read after;
	// "" for the list's start, and for its end
	cursor string
	next   string
	rows   []*managedDeviceRow
	// the server's answer is the network's newest devices alone
	newestDevicesOnly bool
}

// The list as it was read for one query.
type manageDevicesList struct {
	query networkClientsQuery
	// never empty once the list is loaded
	pages []*manageDevicesPage
	// the cursors of the pages that the window left, the nearest last
	before []string
	counts networkClientsCounts
	// nil where there is none, or it isn't in the network
	thisDevice *managedDeviceRow
	proxies    []*managedDeviceRow
	// see ManageDevicesSnapshot.NewestDevicesOnly
	newestDevicesOnly bool
}

func (self *manageDevicesList) hasMore() bool {
	return 0 < len(self.pages) && self.pages[len(self.pages)-1].next != ""
}

func (self *manageDevicesList) hasBefore() bool {
	return 0 < len(self.before)
}

// Adds a page at the window's end, or before its first one. Its rows are the
// newest of their devices.
func (self *manageDevicesList) add(page *manageDevicesPage, before bool) {
	page.rows = slices.DeleteFunc(page.rows, func(row *managedDeviceRow) bool {
		if row.ThisDevice {
			self.thisDevice = row
		}
		return row.ThisDevice
	})
	clientIds := map[Id]bool{}
	page.rows = slices.DeleteFunc(page.rows, func(row *managedDeviceRow) bool {
		listed := clientIds[*row.ClientId]
		clientIds[*row.ClientId] = true
		return listed
	})
	for _, other := range self.pages {
		other.rows = slices.DeleteFunc(other.rows, func(row *managedDeviceRow) bool {
			return clientIds[*row.ClientId]
		})
	}
	if before {
		self.pages = slices.Insert(self.pages, 0, page)
	} else {
		self.pages = append(self.pages, page)
	}
}

// Drops the pages that are too many, at the other end than the one that grew.
func (self *manageDevicesList) trim(pageCount int, before bool) {
	for pageCount < len(self.pages) {
		if before {
			self.pages = self.pages[:len(self.pages)-1]
		} else {
			self.before = append(self.before, self.pages[0].cursor)
			self.pages = slices.Delete(self.pages, 0, 1)
		}
	}
}

// Takes a device out that was removed from the network.
func (self *manageDevicesList) remove(clientId *Id) {
	removed := func(row *managedDeviceRow) bool {
		return *row.ClientId == *clientId
	}
	for _, page := range self.pages {
		if i := slices.IndexFunc(page.rows, removed); 0 <= i {
			self.counts.Total = max(0, self.counts.Total-1)
			self.counts.Matching = max(0, self.counts.Matching-1)
			if page.rows[i].Connected {
				self.counts.Connected = max(0, self.counts.Connected-1)
			}
			page.rows = slices.Delete(page.rows, i, i+1)
		}
	}
	self.proxies = slices.DeleteFunc(self.proxies, removed)
}

// The rows that are shown, in their order.
func (self *manageDevicesList) shown() []*managedDeviceRow {
	shown := []*managedDeviceRow{}
	if self.thisDevice != nil && self.query.lists(self.thisDevice) {
		shown = append(shown, self.thisDevice)
	}
	proxies := []*managedDeviceRow{}
	for _, proxy := range self.proxies {
		if self.query.lists(proxy) {
			proxies = append(proxies, proxy)
		}
	}
	first := true
	for _, page := range self.pages {
		for _, row := range page.rows {
			for 0 < len(proxies) && managedDeviceRowBefore(proxies[0], row) {
				// one before the window's first row is with the rows that
				// the window left
				if !first || !self.hasBefore() {
					shown = append(shown, proxies[0])
				}
				proxies = proxies[1:]
			}
			shown = append(shown, row)
			first = false
		}
	}
	if !self.hasMore() && (!first || !self.hasBefore()) {
		shown = append(shown, proxies...)
	}
	return shown
}

// Fills the snapshot's part of the list. The controller's lock is held.
func (self *ManageDevicesViewController) listSnapshotWithLock(snapshot *ManageDevicesSnapshot) {
	snapshot.Search = self.search
	snapshot.FilterId = self.query.filterId
	snapshot.Loading = self.loading || self.searchWaits
	snapshot.LoadingMore = self.reading
	list := self.list
	for _, row := range list.shown() {
		device := row.ManagedDevice
		snapshot.Devices.Add(&device)
	}
	snapshot.NewestDevicesOnly = list.newestDevicesOnly
	snapshot.HasMore = list.hasMore()
	snapshot.HasBefore = list.hasBefore()
	snapshot.TotalCount = list.counts.Total + len(list.proxies)
	snapshot.ConnectedCount = list.counts.Connected
	snapshot.MatchCount = list.counts.Matching
	snapshot.CountsMore = list.counts.More
	for _, proxy := range list.proxies {
		if proxy.Connected {
			snapshot.ConnectedCount += 1
		}
		if list.query.lists(proxy) {
			snapshot.MatchCount += 1
		}
	}
	snapshot.ShowsSearch = self.settings.pages.SearchMinDeviceCount <= snapshot.TotalCount ||
		self.search != "" || self.query.filterId != ManageDevicesFilterAll
	if self.loaded && list.query == self.query && snapshot.Devices.Len() == 0 && !snapshot.HasMore {
		switch {
		case self.query.search != "":
			snapshot.EmptyId = ManageDevicesEmptyNoMatch
		case self.query.filterId == ManageDevicesFilterConnected:
			snapshot.EmptyId = ManageDevicesEmptyNoneConnected
		default:
			snapshot.EmptyId = ManageDevicesEmptyNoDevices
		}
	}
}

// One read of the whole window, for a refresh or another query.
type manageDevicesLoad struct {
	generation   uint64
	networkByJwt string
	thisClientId *Id
	query        networkClientsQuery
	// where the window starts, and how many pages it has
	cursor    string
	pageCount int
	before    []string
	// reads the proxies and this device too, which another query doesn't change
	all        bool
	thisDevice *managedDeviceRow
}

// What a load read; no list where it failed.
type manageDevicesLoaded struct {
	list    *manageDevicesList
	errorId string
	// with load.all: the proxies' answer, nil where they could not be read
	proxies *NetworkClientsResult
}

// Reads the list for the query that is wanted, in the place of a read in
// flight. The window stays where it is unless the query is another one.
func (self *ManageDevicesViewController) startLoad(all bool) {
	networkByJwt := self.networkByJwt()
	var thisClientId *Id
	if self.device != nil {
		thisClientId = self.device.GetClientId()
	}
	load, ctx := func() (*manageDevicesLoad, context.Context) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil {
			return nil, nil
		}
		self.loadGeneration += 1
		if self.cancelLoad != nil {
			self.cancelLoad()
			self.cancelLoad = nil
		}
		self.searchWaits = false
		self.moreWaits = self.moreWaits || self.reading && !self.readingBefore
		self.reading = false
		if networkByJwt == "" {
			self.loading = false
			self.moreWaits = false
			self.errorId = ManageDevicesErrorSignInRequired
			return nil, nil
		}
		self.loading = true
		// a read of all that was replaced is still owed
		self.allWaits = self.allWaits || all || !self.loaded
		load := &manageDevicesLoad{
			generation:   self.loadGeneration,
			networkByJwt: networkByJwt,
			thisClientId: thisClientId,
			query:        self.query,
			pageCount:    1,
			all:          self.allWaits,
			thisDevice:   self.list.thisDevice,
		}
		if self.loaded && self.query == self.list.query {
			load.cursor = self.list.pages[0].cursor
			load.pageCount = len(self.list.pages)
			load.before = slices.Clone(self.list.before)
		} else {
			self.moreWaits = false
		}
		ctx, cancel := context.WithCancel(self.ctx)
		self.cancelLoad = cancel
		return load, ctx
	}()
	self.publish()
	if load == nil {
		return
	}
	go connect.HandleError(func() {
		self.loadDone(load, self.load(ctx, load))
	})
}

func (self *ManageDevicesViewController) loadDone(load *manageDevicesLoad, loaded *manageDevicesLoaded) {
	applied, more := func() (applied bool, more bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if load.generation != self.loadGeneration || self.ctx.Err() != nil {
			return false, false
		}
		self.loading = false
		self.cancelLoad()
		self.cancelLoad = nil
		if load.query != self.query {
			// the search went on, and is read once the typing rests
			return true, false
		}
		more = self.moreWaits
		self.moreWaits = false
		self.errorId = loaded.errorId
		if loaded.list == nil {
			return true, false
		}
		if load.all {
			self.allWaits = false
			loaded.list.proxies = managedProxyRowsOf(loaded.proxies)
			self.proFeatures = ProFeaturesStatusFor(loaded.proxies)
			self.smtpWarning = hostedSmtpWarningFor(loaded.proxies, self.settings.now())
		} else {
			loaded.list.proxies = self.list.proxies
		}
		self.list = loaded.list
		self.loaded = true
		return true, more
	}()
	if !applied {
		return
	}
	self.publish()
	if more {
		self.LoadMore()
	}
}

// The hosted proxies in the list's order, their credentials dropped.
func managedProxyRowsOf(result *NetworkClientsResult) []*managedDeviceRow {
	if result == nil {
		return nil
	}
	proxies := managedDeviceRowsOf(result.Clients, ManagedDeviceKindProxy, nil)
	slices.SortStableFunc(proxies, func(a *managedDeviceRow, b *managedDeviceRow) int {
		switch {
		case managedDeviceRowBefore(a, b):
			return -1
		case managedDeviceRowBefore(b, a):
			return 1
		default:
			return 0
		}
	})
	return proxies
}

// Reads the pages of the window, then this device where they don't have it, and
// the proxies. A failed read of the proxies leaves the devices listed: a server
// before the list, or a network that it is refused to; the Pro features then
// have no prompt, and no smtp warning shows.
func (self *ManageDevicesViewController) load(ctx context.Context, load *manageDevicesLoad) *manageDevicesLoaded {
	failed := func(err error) *manageDevicesLoaded {
		return &manageDevicesLoaded{errorId: manageDevicesErrorFor(err, ManageDevicesErrorLoadFailed)}
	}
	list, err := self.loadWindow(ctx, load)
	if err != nil {
		return failed(err)
	}
	if load.thisClientId != nil && list.thisDevice == nil {
		list.thisDevice = load.thisDevice
		// the whole network was read, and it isn't there
		whole := list.query == networkClientsQuery{filterId: ManageDevicesFilterAll} && !list.hasMore() && !list.hasBefore() &&
			!list.newestDevicesOnly
		if whole {
			list.thisDevice = nil
		} else if load.all || load.thisDevice == nil || *load.thisDevice.ClientId != *load.thisClientId {
			if thisDevice, err := self.loadThisDevice(ctx, load); err == nil {
				list.thisDevice = thisDevice
			}
		}
	}
	loaded := &manageDevicesLoaded{list: list, errorId: ManageDevicesErrorNone}
	if load.all {
		ctx, cancel := context.WithTimeout(ctx, self.settings.RequestTimeout)
		defer cancel()
		proxies, err := connect.HttpGetWithRawFunction(
			ctx,
			self.api.getHttpGetRaw(),
			fmt.Sprintf("%s/network/proxies", self.api.apiUrl),
			load.networkByJwt,
			&NetworkClientsResult{},
			connect.NewNoopApiCallback[*NetworkClientsResult](),
		)
		if err == nil {
			loaded.proxies = proxies
		}
	}
	return loaded
}

func (self *ManageDevicesViewController) loadThisDevice(ctx context.Context, load *manageDevicesLoad) (*managedDeviceRow, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.RequestTimeout)
	defer cancel()
	result, err := self.api.readNetworkClient(ctx, load.networkByJwt, load.thisClientId)
	if err != nil {
		return nil, err
	}
	for _, row := range managedDeviceRowsOf(result.Clients, ManagedDeviceKindDevice, load.thisClientId) {
		return row, nil
	}
	return nil, nil
}

func (self *ManageDevicesViewController) loadWindow(ctx context.Context, load *manageDevicesLoad) (*manageDevicesList, error) {
	list := &manageDevicesList{query: load.query, before: load.before}
	var counts *networkClientsCounts
	rowCount := 0
	cursor := load.cursor
	for range max(1, load.pageCount) {
		page, pageCounts, err := self.readPage(ctx, load, cursor, nil)
		if err != nil {
			return nil, err
		}
		if pageCounts != nil {
			counts = pageCounts
		}
		rowCount += len(page.rows)
		list.newestDevicesOnly = list.newestDevicesOnly || page.newestDevicesOnly
		list.add(page, false)
		cursor = page.next
		if cursor == "" {
			break
		}
	}
	if load.cursor != "" {
		if rowCount == 0 {
			// the list ends before the window now
			start := *load
			start.cursor, start.pageCount, start.before = "", 1, nil
			return self.loadWindow(ctx, &start)
		}
		// the counts come with the list's start alone
		page, err := self.readClients(ctx, load, "", 1)
		if err != nil {
			return nil, err
		}
		counts = page.Counts
	}
	if counts != nil {
		list.counts = *counts
	}
	return list, nil
}

// One request of the list.
func (self *ManageDevicesViewController) readClients(ctx context.Context, load *manageDevicesLoad, cursor string, limit int) (*recentNetworkClientsPage, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.RequestTimeout)
	defer cancel()
	return self.api.readRecentNetworkClients(ctx, load.networkByJwt, load.query, cursor, limit)
}

var errManageDevicesCursorRepeats = errors.New("the devices list doesn't go on")

// Reads the page after cursor. With following, the page that comes after it in
// the window, it goes on until it meets that one, since devices may have moved
// in between since both were read.
func (self *ManageDevicesViewController) readPage(ctx context.Context, load *manageDevicesLoad, cursor string, following *manageDevicesPage) (page *manageDevicesPage, counts *networkClientsCounts, err error) {
	settings := self.settings.pages
	page = &manageDevicesPage{cursor: cursor, next: cursor}
	readCursors := map[string]bool{cursor: true}
	followingClientIds := map[Id]bool{}
	if following != nil {
		for _, row := range following.rows {
			followingClientIds[*row.ClientId] = true
		}
	}
	for {
		read, err := self.readClients(ctx, load, page.next, settings.PageLimit)
		if err != nil {
			return nil, nil, err
		}
		if counts == nil {
			counts = read.Counts
		}
		rows := managedDeviceRowsOf(read.Clients, ManagedDeviceKindDevice, load.thisClientId)
		page.rows = append(page.rows, rows...)
		page.newestDevicesOnly = page.newestDevicesOnly || read.NewestDevicesOnly
		page.next = read.NextCursor
		if following != nil {
			met := page.next == "" || page.next == following.cursor || 2*settings.PageLimit <= len(page.rows) ||
				slices.ContainsFunc(rows, func(row *managedDeviceRow) bool {
					return followingClientIds[*row.ClientId]
				})
			if met {
				page.next = following.cursor
				return page, counts, nil
			}
		} else if page.next == "" || settings.PageMinRowCount <= len(page.rows) {
			return page, counts, nil
		}
		if readCursors[page.next] {
			return nil, nil, errManageDevicesCursorRepeats
		}
		readCursors[page.next] = true
	}
}

// Searches the devices by name, description, system and model, and client id.
// The empty text is the whole list. The answer comes once the typing rests.
func (self *ManageDevicesViewController) SetSearch(search string) {
	generation, wait, changed := func() (generation uint64, wait bool, changed bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || search == self.search {
			return
		}
		self.search = search
		self.query.search = networkClientsSearchOf(search)
		self.searchGeneration += 1
		// nothing to ask where the list is the one for it
		self.searchWaits = !self.loaded || self.loading || self.query != self.list.query
		if !self.searchWaits && self.errorId == ManageDevicesErrorLoadFailed {
			// of a search that is gone
			self.errorId = ManageDevicesErrorNone
		}
		return self.searchGeneration, self.searchWaits, true
	}()
	if !changed {
		return
	}
	self.publish()
	if !wait {
		return
	}
	go connect.HandleError(func() {
		select {
		case <-self.ctx.Done():
			return
		case <-self.settings.pages.searchAfter(self.settings.pages.SearchDelay):
		}
		rested := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.searchWaits && generation == self.searchGeneration
		}()
		if rested {
			self.startLoad(false)
		}
	})
}

// Shows a ManageDevicesFilter* list.
func (self *ManageDevicesViewController) SetFilter(filterId string) {
	if filterId != ManageDevicesFilterAll && filterId != ManageDevicesFilterConnected {
		return
	}
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || filterId == self.query.filterId {
			return false
		}
		self.query.filterId = filterId
		return true
	}()
	if changed {
		self.startLoad(false)
	}
}

// Loads the rows after the last one, where HasMore says that there are some.
func (self *ManageDevicesViewController) LoadMore() {
	self.readRows(false)
}

// Loads the rows before the first one again, where HasBefore says that the
// window left them.
func (self *ManageDevicesViewController) LoadBefore() {
	self.readRows(true)
}

func (self *ManageDevicesViewController) readRows(before bool) {
	networkByJwt := self.networkByJwt()
	var thisClientId *Id
	if self.device != nil {
		thisClientId = self.device.GetClientId()
	}
	var load *manageDevicesLoad
	var following *manageDevicesPage
	again := false
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch {
		case self.ctx.Err() != nil || !self.loaded || self.reading:
			return false
		case self.loading || self.searchWaits:
			// the list is being replaced; the rows after it come behind it
			self.moreWaits = self.moreWaits || !before && self.query == self.list.query
			return false
		case self.query != self.list.query:
			// the read of this query failed
			again = true
			return false
		case before && !self.list.hasBefore() || !before && !self.list.hasMore():
			return false
		case networkByJwt == "":
			self.errorId = ManageDevicesErrorSignInRequired
			return true
		}
		load = &manageDevicesLoad{
			generation:   self.loadGeneration,
			networkByJwt: networkByJwt,
			thisClientId: thisClientId,
			query:        self.list.query,
		}
		if before {
			load.cursor = self.list.before[len(self.list.before)-1]
			following = self.list.pages[0]
			following = &manageDevicesPage{cursor: following.cursor, rows: slices.Clone(following.rows)}
		} else {
			load.cursor = self.list.pages[len(self.list.pages)-1].next
		}
		self.reading = true
		self.readingBefore = before
		if self.errorId == ManageDevicesErrorLoadMoreFailed {
			self.errorId = ManageDevicesErrorNone
		}
		return true
	}()
	if again {
		self.startLoad(false)
		return
	}
	if !changed {
		return
	}
	self.publish()
	if load == nil {
		return
	}
	go connect.HandleError(func() {
		page, _, err := self.readPage(self.ctx, load, load.cursor, following)
		applied := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if load.generation != self.loadGeneration || self.ctx.Err() != nil {
				return false
			}
			self.reading = false
			if err != nil {
				self.errorId = manageDevicesErrorFor(err, ManageDevicesErrorLoadMoreFailed)
				return true
			}
			if before {
				self.list.before = self.list.before[:len(self.list.before)-1]
			}
			self.list.add(page, before)
			self.list.trim(self.settings.pages.WindowPageCount, before)
			return true
		}()
		if applied {
			self.publish()
		}
	})
}
