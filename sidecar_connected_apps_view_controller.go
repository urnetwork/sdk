//go:build !ios_extension

package sdk

// sidecar_connected_apps_view_controller.go -- the sites the person signed in to
// with URnetwork (DESIGN-UI.md's A5), those that may charge the person's balance
// first, and taking a payment or a sign-in back.
//
//   - A site is shown by its canonical address alone. An answer that has one that
//     is none is not shown at all: no address is made to look like another.
//   - A site's page has what it may charge, what it used and what can be taken
//     back; its row is one line of it.
//   - Taking something back names the site it is of, is confirmed, and is sent
//     once, for what was shown. An answer that is no plain yes is not confirmed,
//     and is read again, never sent again.
//   - A payment ends by itself at its hour, which the page follows without a tick.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Where a site is in the list (SidecarConnectedAppRow.SectionId), in order.
const (
	// the person's balance pays for it while connected
	SidecarConnectedAppsPaying  = "paying"
	SidecarConnectedAppsSignIns = "sign_ins"
)

// What is taken back (SidecarConnectedAppsChange.ActId).
const (
	// the payment, and the sign-in stays
	SidecarConnectedAppsRevoke = "revoke"
	// the sign-in, with its payment
	SidecarConnectedAppsForget = "forget"
)

// Where a change is (SidecarConnectedAppsChange.StateId).
const (
	SidecarConnectedAppsConfirm = "confirm"
	SidecarConnectedAppsWorking = "working"
	SidecarConnectedAppsDone    = "done"
	// it is not known whether it was made. The list is read again
	SidecarConnectedAppsUnconfirmed = "unconfirmed"
)

// Why the sites are not shown, beside a read's own ids.
const (
	SidecarConnectedAppsSignedOut    = "signed_out"
	SidecarConnectedAppsWrongNetwork = "wrong_network"
)

type sidecarConnectedAppsViewSettings struct {
	List *sidecarListSettings
	// how long a search waits for the next letter
	QueryWait time.Duration
	// the most characters of a search
	QueryRuneCount int
}

func defaultSidecarConnectedAppsViewSettings() *sidecarConnectedAppsViewSettings {
	list := defaultSidecarListSettings()
	// the rows come from memory, once for each read
	list.RefreshInterval = 0
	return &sidecarConnectedAppsViewSettings{List: list, QueryWait: 200 * time.Millisecond, QueryRuneCount: 200}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarConnectedAppsViewListener interface {
	ConnectedAppsViewChanged()
}

// One site.
type SidecarConnectedAppRow struct {
	// the site's origin
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// SidecarConnectedAppsPaying or SidecarConnectedAppsSignIns
	SectionId string `json:"section_id"`
	// its host, with its port unless that is 443
	Address string `json:"address"`
	// the last sign-in, unix milliseconds, 0 for none held
	SignedInMillis int64 `json:"signed_in_millis"`
	// the device it was from, by its name, "" for not known
	DeviceName string `json:"device_name"`
	// the site may charge the person's balance while connected
	Paying bool `json:"paying"`
	// what the site may do is being read again
	Refreshing bool `json:"refreshing"`
	// what it used of the balance in a month
	HasUsage  bool  `json:"has_usage"`
	ByteCount int64 `json:"byte_count"`
	UsageYear int64 `json:"usage_year"`
	// 1 to 12
	UsageMonth int64 `json:"usage_month"`
	CanRevoke  bool  `json:"can_revoke"`
	CanForget  bool  `json:"can_forget"`
}

func (self *SidecarConnectedAppRow) rowKey() string {
	return self.Key
}

func (self *SidecarConnectedAppRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarConnectedAppRowList struct {
	exportedList[*SidecarConnectedAppRow]
}

// Taking a payment or a sign-in back.
type SidecarConnectedAppsChange struct {
	Id      int64  `json:"id"`
	Key     string `json:"key"`
	Address string `json:"address"`
	// SidecarConnectedAppsRevoke or SidecarConnectedAppsForget
	ActId string `json:"act_id"`
	// SidecarConnectedAppsConfirm and on
	StateId string `json:"state_id"`
}

// The page as it is now.
type SidecarConnectedAppsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// of all, before the search
	SiteCount   int64 `json:"site_count"`
	PayingCount int64 `json:"paying_count"`
	// SidecarSizeSmall and on, for the form of the list
	SizeId string                      `json:"size_id"`
	Query  string                      `json:"query"`
	List   *SidecarListWindow          `json:"list"`
	Rows   *SidecarConnectedAppRowList `json:"rows"`
	// the site whose page is open, by its key, "" for none
	SiteKey string `json:"site_key"`
	// as it is now, nil once it is not listed any more. Its Version is 0
	Site   *SidecarConnectedAppRow     `json:"site"`
	Change *SidecarConnectedAppsChange `json:"change"`
}

// The source. The calls that change something wait on the network, and answer
// with its own code; an error is an outcome that is not known.
type sidecarConnectedAppsSource interface {
	// The sites as last read. From memory.
	sites() ([]byte, error)
	listen(changed func()) Sub
	refresh()
	// The names of the network's devices, by their client ids.
	deviceNames(ctx context.Context) (map[string]string, error)
	// Takes back what was shown under scope.
	revoke(ctx context.Context, scope string, grantId string) error
	forget(ctx context.Context, scope string, origin string) error
}

// A site in the state. Two are the same when they are equal.
type sidecarConnectedAppSite struct {
	origin         string
	address        string
	signedInMillis int64
	clientId       string
	acceptsCharge  bool
	refreshing     bool
	grantId        string
	expireMillis   int64
	revoked        bool
	hasUsage       bool
	byteCount      int64
	usageYear      int64
	usageMonth     int64
}

func (self *sidecarConnectedAppSite) charging(nowMillis int64) bool {
	return !self.refreshing && !self.revoked && nowMillis < self.expireMillis
}

// Whether the site may charge the person's balance: by a payment that runs, or by
// the person's remembered choice, which starts one at the next sign-in.
func (self *sidecarConnectedAppSite) paying(nowMillis int64) bool {
	return !self.refreshing && (self.acceptsCharge || self.charging(nowMillis))
}

func (self *sidecarConnectedAppSite) offers(act string, nowMillis int64) bool {
	switch act {
	case SidecarConnectedAppsRevoke:
		return self.charging(nowMillis) && self.grantId != ""
	case SidecarConnectedAppsForget:
		return self.signedInMillis != 0
	}
	return false
}

// What the source answered. Immutable.
type sidecarConnectedAppsAnswer struct {
	// names what is shown in a change of it, "" where nothing may be changed
	scope string
	sites []sidecarConnectedAppSite
}

// Decodes the state of the core. Nil with no error for one that is not read yet.
func sidecarConnectedAppsAnswerOf(stateJson []byte) (*sidecarConnectedAppsAnswer, error) {
	state := &struct {
		Scope    string `json:"confirmation_scope"`
		SignedIn bool   `json:"signed_in"`
		Sites    []*struct {
			Origin        string `json:"origin"`
			Host          string `json:"host"`
			Port          int64  `json:"port"`
			FirstSignInMs int64  `json:"first_sign_in_ms"`
			LastSignInMs  int64  `json:"last_sign_in_ms"`
			// an id that is none leaves its site with no device
			ClientId     json.RawMessage `json:"client_id"`
			AcceptCharge bool            `json:"accept_charge"`
			Refreshing   bool            `json:"charge_refreshing"`
			Charge       *struct {
				GrantId        string `json:"grant_id"`
				ExpireMs       int64  `json:"expire_ms"`
				Revoked        bool   `json:"revoked"`
				MonthStart     string `json:"month_start"`
				MonthByteCount int64  `json:"month_byte_count"`
			} `json:"charge"`
		} `json:"sites"`
		Unavailable []struct {
			Part string `json:"part"`
			Code string `json:"code"`
		} `json:"unavailable"`
	}{}
	if err := json.Unmarshal(stateJson, state); err != nil {
		return nil, err
	}
	for _, unavailable := range state.Unavailable {
		if unavailable.Part == "sites" {
			return nil, sidecarConnectedAppsError(unavailable.Code)
		}
	}
	if !state.SignedIn {
		if len(state.Sites) == 0 && len(state.Unavailable) == 0 {
			return nil, nil
		}
		return nil, errors.New("connected apps: sites of no sign-in")
	}
	answer := &sidecarConnectedAppsAnswer{}
	if len(state.Unavailable) == 0 {
		answer.scope = state.Scope
	}
	seen := map[string]bool{}
	for _, each := range state.Sites {
		if each == nil {
			return nil, errors.New("connected apps: no site")
		}
		address, ok := sidecarConnectedAppAddress(each.Origin, each.Host, each.Port)
		if !ok || seen[each.Origin] {
			return nil, errors.New("connected apps: a site that cannot be shown")
		}
		seen[each.Origin] = true
		site := sidecarConnectedAppSite{
			origin: each.Origin, address: address, signedInMillis: max(cmp.Or(each.LastSignInMs, each.FirstSignInMs), 0),
			clientId: sidecarConnectedAppsClientId(each.ClientId), acceptsCharge: each.AcceptCharge, refreshing: each.Refreshing,
		}
		if charge := each.Charge; charge != nil {
			month, err := time.Parse(time.DateOnly, charge.MonthStart)
			if err != nil || month.Day() != 1 || charge.MonthByteCount < 0 {
				return nil, errors.New("connected apps: a payment that cannot be shown")
			}
			site.expireMillis, site.revoked = charge.ExpireMs, charge.Revoked
			if id, err := ParseId(charge.GrantId); err == nil && id.String() == charge.GrantId && id.id != [16]byte{} {
				site.grantId = charge.GrantId
			}
			if !site.refreshing {
				site.hasUsage, site.byteCount, site.usageYear, site.usageMonth = true, charge.MonthByteCount, int64(month.Year()), int64(month.Month())
			}
		}
		answer.sites = append(answer.sites, site)
	}
	return answer, nil
}

// Why the sites could not be read.
func sidecarConnectedAppsError(code string) error {
	switch code {
	case "credential", "signed_out":
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarConnectedAppsSignedOut}
	case "wrong_network":
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarConnectedAppsWrongNetwork}
	case "closed", "session_changed", "wrong_member":
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
	case SidecarViewNotBuilt:
		return &sidecarReadError{state: SidecarReadUnavailable, id: code}
	}
	return &sidecarReadError{id: code}
}

func sidecarConnectedAppsClientId(idJson json.RawMessage) string {
	text := ""
	if len(idJson) == 0 || json.Unmarshal(idJson, &text) != nil {
		return ""
	}
	id, err := ParseId(text)
	if err != nil || id.id == [16]byte{} || id.String() != text {
		return ""
	}
	return text
}

// How a site's address is shown: its host, with its port unless that is 443. False
// for an origin that is not exactly that of a DNS name.
func sidecarConnectedAppAddress(origin string, host string, port int64) (string, bool) {
	if port < 1 || 65535 < port || !sidecarConnectedAppHost(host) {
		return "", false
	}
	address := host
	if port != 443 {
		address = host + ":" + strconv.FormatInt(port, 10)
	}
	return address, origin == "https://"+address
}

// Whether host is a DNS name in lowercase, as an origin has it.
func sidecarConnectedAppHost(host string) bool {
	if host == "" || 253 < len(host) {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || 63 < len(label) || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.ContainsFunc(label, func(r rune) bool { return !('a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '-') }) {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

type sidecarConnectedAppsChange struct {
	id    int64
	site  sidecarConnectedAppSite
	scope string
	act   string
	step  string
}

type sidecarConnectedAppsViewState struct {
	read   sidecarRead
	answer *sidecarConnectedAppsAnswer
	// by the client id
	deviceNames map[string]string
	// the instant what is shown is of, which moves as a payment ends
	nowMillis int64

	query    string
	listRead sidecarRead
	list     sidecarWindow[SidecarConnectedAppRow]
	// the site whose page is open
	siteKey string
	change  *sidecarConnectedAppsChange
}

// What the list reads its pages from: set on the view's goroutine, read off it.
type sidecarConnectedAppsPages struct {
	stateLock sync.Mutex
	rows      []*SidecarConnectedAppRow
	// each row's place among all, whatever the search
	placeOf     map[string]int
	placeBefore map[string]int
}

func (self *sidecarConnectedAppsPages) set(rows []*SidecarConnectedAppRow, placeOf map[string]int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows, self.placeOf, self.placeBefore = rows, placeOf, self.placeOf
}

func (self *sidecarConnectedAppsPages) place(key string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if place, ok := self.placeOf[key]; ok {
		return place
	}
	if place, ok := self.placeBefore[key]; ok {
		return place
	}
	return len(self.placeOf)
}

func (self *sidecarConnectedAppsPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarConnectedAppRow]) (*sidecarPage[SidecarConnectedAppRow], error) {
	rows := func() []*SidecarConnectedAppRow {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.rows
	}()
	return sidecarPageAt(len(rows), request, func(i int, from *SidecarConnectedAppRow) int {
		return self.place(rows[i].Key) - self.place(from.Key)
	}, func(i int) *SidecarConnectedAppRow {
		row := *rows[i]
		return &row
	}), nil
}

// The controller. Safe for concurrent use.
type SidecarConnectedAppsViewController struct {
	*sidecarView[sidecarConnectedAppsViewState]
	source   sidecarConnectedAppsSource
	settings *sidecarConnectedAppsViewSettings
	pages    *sidecarConnectedAppsPages

	// the goroutine's own
	list       *sidecarList[sidecarConnectedAppsViewState, SidecarConnectedAppRow]
	answeredAt time.Time
	nameAsks   sidecarViewAsks
	expiryAsks sidecarViewAsks
	queryAsks  sidecarViewAsks
	sends      sidecarViewSends
	nextId     int64
}

// The sites of the person signed in to api. Close it with the screen.
func (self *Sidecar) OpenConnectedAppsViewController(api *Api) *SidecarConnectedAppsViewController {
	return newSidecarConnectedAppsViewController(self.ctx, newSidecarConnectedAppsViewSource(self, api), newSidecarViewPersonMember(self, api), defaultSidecarConnectedAppsViewSettings())
}

// The same page on a device where no Sidecar runs: a site that charges the
// person is stopped with their sign-in alone.
func NewSidecarConnectedAppsViewController(api *Api) *SidecarConnectedAppsViewController {
	ctx := context.Background()
	if api != nil {
		ctx = api.ctx
	}
	source, member, end := newSidecarConnectedAppsApiSource(ctx, api)
	self := newSidecarConnectedAppsViewController(ctx, source, member, defaultSidecarConnectedAppsViewSettings())
	context.AfterFunc(self.ctx, func() { connect.HandleError(end) })
	return self
}

func newSidecarConnectedAppsViewController(ctx context.Context, source sidecarConnectedAppsSource, member sidecarViewMember, settings *sidecarConnectedAppsViewSettings) *SidecarConnectedAppsViewController {
	self := &SidecarConnectedAppsViewController{source: source, settings: settings, pages: &sidecarConnectedAppsPages{}}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarConnectedAppsViewState{}, sidecarViewHooks[sidecarConnectedAppsViewState]{
		member: member,
		left: func(state *sidecarConnectedAppsViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}, time.Time{})
		},
		start: func() {
			self.change(func(state *sidecarConnectedAppsViewState) {
				state.read.begin(false)
			})
			self.keep(self.source.listen(func() {
				self.do(self.readSites)
			}))
			self.readSites()
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarConnectedAppsViewState, SidecarConnectedAppRow]{
		source:   self.pages,
		settings: settings.List,
		windowOf: func(state *sidecarConnectedAppsViewState) *sidecarWindow[SidecarConnectedAppRow] { return &state.list },
		readOf:   func(state *sidecarConnectedAppsViewState) *sidecarRead { return &state.listRead },
		compare: func(a *SidecarConnectedAppRow, b *SidecarConnectedAppRow) int {
			return self.pages.place(b.Key) - self.pages.place(a.Key)
		},
		newestFirst: true,
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarConnectedAppsViewController) AddListener(listener SidecarConnectedAppsViewListener) Sub {
	return self.listen(listener.ConnectedAppsViewChanged)
}

// Reads the sites again, as the person asked.
func (self *SidecarConnectedAppsViewController) Refresh() {
	self.do(func() {
		self.change(func(state *sidecarConnectedAppsViewState) {
			state.read.begin(true)
		})
		self.source.refresh()
		self.readSites()
	})
}

func (self *SidecarConnectedAppsViewController) readSites() {
	stateJson, err := self.source.sites()
	var answer *sidecarConnectedAppsAnswer
	if err == nil {
		answer, err = sidecarConnectedAppsAnswerOf(stateJson)
	}
	if err != nil {
		hidden := false
		self.change(func(state *sidecarConnectedAppsViewState) {
			if hidden = state.read.fail(err, self.answeredAt); hidden {
				state.answer, state.deviceNames, state.change = nil, nil, nil
				state.list = sidecarWindow[SidecarConnectedAppRow]{}
				return
			}
			if state.answer != nil && state.answer.scope != "" {
				// what is shown is an earlier answer, of which nothing is taken back
				old := *state.answer
				old.scope = ""
				state.answer = &old
			}
			state.closeStale()
		})
		if hidden {
			self.pages.set(nil, nil)
		} else {
			self.showRows()
		}
		return
	}
	if answer == nil {
		// nothing was read yet
		return
	}
	self.answeredAt = time.Now()
	self.change(func(state *sidecarConnectedAppsViewState) {
		sidecarReadAnswered(state, func(state *sidecarConnectedAppsViewState) *sidecarRead { return &state.read }, self.answeredAt, func() bool {
			state.answer = answer
			return len(answer.sites) == 0
		})
		state.closeStale()
	})
	self.showRows()
	self.readNames()
}

// Closes a change that is asked about and is not of what is shown any more.
func (self *sidecarConnectedAppsViewState) closeStale() {
	if self.change != nil && self.change.step == SidecarConnectedAppsConfirm && !self.stands(self.change) {
		self.change = nil
	}
}

func (self *sidecarConnectedAppsViewState) stands(change *sidecarConnectedAppsChange) bool {
	site := self.site(change.site.origin)
	return site != nil && self.answer.scope != "" && self.answer.scope == change.scope && site.sameTerms(&change.site) &&
		site.offers(change.act, time.Now().UnixMilli())
}

// Whether all but what was used is the same. A site uses the balance while the
// person reads the question.
func (self *sidecarConnectedAppSite) sameTerms(other *sidecarConnectedAppSite) bool {
	terms := *other
	terms.hasUsage, terms.byteCount, terms.usageYear, terms.usageMonth = self.hasUsage, self.byteCount, self.usageYear, self.usageMonth
	return *self == terms
}

// Reads the names of the devices once there is one to name that is not known.
func (self *SidecarConnectedAppsViewController) readNames() {
	state := self.current()
	// the person can sign out while a change is being made, and its end reads again
	if state.answer == nil || self.nameAsks.asking() || !slices.ContainsFunc(state.answer.sites, func(site sidecarConnectedAppSite) bool {
		_, known := state.deviceNames[site.clientId]
		return site.clientId != "" && !known
	}) {
		return
	}
	sites := state.answer.sites
	sidecarViewAsk(self.sidecarView, &self.nameAsks, self.source.deviceNames, func(names map[string]string, err error) {
		if err != nil {
			// the date says enough. The next change asks again
			return
		}
		held := map[string]string{}
		for _, site := range sites {
			if site.clientId != "" {
				// a device that has gone has no name, and is not asked for again
				held[site.clientId] = sidecarViewLine(names[site.clientId])
			}
		}
		self.change(func(state *sidecarConnectedAppsViewState) {
			state.deviceNames = held
		})
		self.showRows()
	})
}

// Makes the rows of what is held, in their order, and shows those that are new or
// changed. Again when the next payment ends.
func (self *SidecarConnectedAppsViewController) showRows() {
	nowMillis := time.Now().UnixMilli()
	self.change(func(state *sidecarConnectedAppsViewState) {
		state.nowMillis = nowMillis
	})
	state := self.current()
	rows := []*SidecarConnectedAppRow{}
	placeOf := map[string]int{}
	nextMillis := int64(0)
	query := strings.ToLower(strings.TrimSpace(state.query))
	if state.answer != nil {
		for _, section := range []string{SidecarConnectedAppsPaying, SidecarConnectedAppsSignIns} {
			for i := range state.answer.sites {
				site := &state.answer.sites[i]
				row := site.row(nowMillis, state.answer.scope != "", state.deviceNames[site.clientId])
				if row.SectionId != section {
					continue
				}
				placeOf[row.Key] = len(placeOf)
				if site.charging(nowMillis) && (nextMillis == 0 || site.expireMillis < nextMillis) {
					nextMillis = site.expireMillis
				}
				if query == "" || strings.Contains(row.Address, query) || strings.Contains(strings.ToLower(row.DeviceName), query) {
					rows = append(rows, row)
				}
			}
		}
	}
	self.pages.set(rows, placeOf)
	self.list.open()
	self.expiryAsks.drop()
	if nextMillis != 0 {
		sidecarViewAsk(self.sidecarView, &self.expiryAsks, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, time.Duration(nextMillis-nowMillis)*time.Millisecond)
		}, func(_ bool, err error) {
			self.change((*sidecarConnectedAppsViewState).closeStale)
			self.showRows()
		})
	}
}

func (self *sidecarConnectedAppSite) row(nowMillis int64, changeable bool, deviceName string) *SidecarConnectedAppRow {
	row := &SidecarConnectedAppRow{
		Key: self.origin, SectionId: SidecarConnectedAppsSignIns, Address: self.address, SignedInMillis: self.signedInMillis, DeviceName: deviceName,
		Paying: self.paying(nowMillis), Refreshing: self.refreshing, HasUsage: self.hasUsage, ByteCount: self.byteCount, UsageYear: self.usageYear, UsageMonth: self.usageMonth,
		CanRevoke: changeable && self.offers(SidecarConnectedAppsRevoke, nowMillis), CanForget: changeable && self.offers(SidecarConnectedAppsForget, nowMillis),
	}
	if row.Paying || self.refreshing {
		// it stays where it was until what it may do is known
		row.SectionId = SidecarConnectedAppsPaying
	}
	return row
}

// Searches the sites by address and device.
func (self *SidecarConnectedAppsViewController) SetQuery(query string) {
	self.do(func() {
		if runes := []rune(query); self.settings.QueryRuneCount < len(runes) {
			query = string(runes[:self.settings.QueryRuneCount])
		}
		if query == self.current().query {
			return
		}
		self.change(func(state *sidecarConnectedAppsViewState) {
			state.query = query
		})
		sidecarViewAsk(self.sidecarView, &self.queryAsks, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, self.settings.QueryWait)
		}, func(_ bool, err error) {
			self.showRows()
			self.list.openNewest()
		})
	})
}

// Loads the next sites, as the app nears the end.
func (self *SidecarConnectedAppsViewController) LoadMore() {
	self.do(self.list.loadOlder)
}

// Loads the sites before those shown, as the app nears the beginning.
func (self *SidecarConnectedAppsViewController) LoadEarlier() {
	self.do(self.list.loadNewer)
}

// Whether the list is at its beginning, as the app's scrolling says.
func (self *SidecarConnectedAppsViewController) SetAtStart(atStart bool) {
	self.do(func() { self.list.setAtNewest(atStart) })
}

// Opens the page of a site, in place of the one that is open.
func (self *SidecarConnectedAppsViewController) OpenSite(key string) {
	self.do(func() {
		if self.current().site(key) == nil {
			return
		}
		self.change(func(state *sidecarConnectedAppsViewState) {
			state.siteKey = key
		})
	})
}

func (self *SidecarConnectedAppsViewController) CloseSite() {
	self.do(func() {
		self.change(func(state *sidecarConnectedAppsViewState) {
			state.siteKey = ""
		})
	})
}

// The site of an origin, nil for one that is not listed.
func (self *sidecarConnectedAppsViewState) site(origin string) *sidecarConnectedAppSite {
	if self.answer == nil {
		return nil
	}
	i := slices.IndexFunc(self.answer.sites, func(site sidecarConnectedAppSite) bool { return site.origin == origin })
	if i < 0 {
		return nil
	}
	return &self.answer.sites[i]
}

// Asks to take back the payment or the sign-in of the site whose page is open. The
// change names the site as it is now, and is of that alone.
func (self *SidecarConnectedAppsViewController) OpenChange(actId string) {
	self.do(func() {
		state := self.current()
		site := state.site(state.siteKey)
		if site == nil || state.answer.scope == "" || !site.offers(actId, time.Now().UnixMilli()) ||
			state.change != nil && state.change.step == SidecarConnectedAppsWorking {
			return
		}
		self.nextId += 1
		self.setChange(&sidecarConnectedAppsChange{id: self.nextId, site: *site, scope: state.answer.scope, act: actId, step: SidecarConnectedAppsConfirm})
	})
}

func (self *SidecarConnectedAppsViewController) setChange(change *sidecarConnectedAppsChange) {
	self.change(func(state *sidecarConnectedAppsViewState) {
		state.change = change
	})
}

// Closes a change that is not being made.
func (self *SidecarConnectedAppsViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step != SidecarConnectedAppsWorking {
			self.setChange(nil)
		}
	})
}

// Makes the change that is shown, once, if it still is of what is shown.
func (self *SidecarConnectedAppsViewController) ConfirmChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.id != id || change.step != SidecarConnectedAppsConfirm {
			return
		}
		if !state.stands(change) {
			self.setChange(nil)
			return
		}
		working := *change
		working.step = SidecarConnectedAppsWorking
		self.setChange(&working)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			if working.act == SidecarConnectedAppsRevoke {
				return true, self.source.revoke(ctx, working.scope, working.site.grantId)
			}
			return true, self.source.forget(ctx, working.scope, working.site.origin)
		}, func(_ bool, err error) {
			next := working
			next.step = SidecarConnectedAppsDone
			if err != nil {
				next.step = SidecarConnectedAppsUnconfirmed
				self.source.refresh()
			}
			self.setChange(&next)
			self.readSites()
		})
	})
}

// The snapshot now, whole.
func (self *SidecarConnectedAppsViewController) GetSnapshot() *SidecarConnectedAppsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows as what changed since the version the app holds.
func (self *SidecarConnectedAppsViewController) GetSnapshotSince(version int64) *SidecarConnectedAppsSnapshot {
	state, nowVersion, held := self.since(version)
	var heldList *sidecarWindow[SidecarConnectedAppRow]
	if held != nil {
		heldList = &held.list
	}
	rows := &SidecarConnectedAppRowList{}
	snapshot := &SidecarConnectedAppsSnapshot{
		Version: nowVersion,
		Read:    state.read.snapshot(),
		SizeId:  SidecarSizeSmall,
		Query:   state.query,
		List:    sidecarListWindowOf(&state.list, heldList, rows.Add),
		Rows:    rows,
		SiteKey: state.siteKey,
	}
	if site := state.site(state.siteKey); site != nil {
		snapshot.Site = site.row(state.nowMillis, state.answer.scope != "", state.deviceNames[site.clientId])
	}
	if state.answer != nil {
		snapshot.SiteCount = int64(len(state.answer.sites))
		snapshot.SizeId = sidecarSizeOf(len(state.answer.sites))
		for i := range state.answer.sites {
			if state.answer.sites[i].paying(state.nowMillis) {
				snapshot.PayingCount += 1
			}
		}
	}
	if change := state.change; change != nil {
		snapshot.Change = &SidecarConnectedAppsChange{Id: change.id, Key: change.site.origin, Address: change.site.address, ActId: change.act, StateId: change.step}
	}
	return snapshot
}
