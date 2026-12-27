//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_applications_view_controller.go -- the applications that a person let use their account or their network's
// sidecar at ur.io's consent page (sidecar DESIGN.md §7.8), and the end of one, for Account › Connected apps. A site that
// the person signed in to with URnetwork is no application (sidecar_connected_apps_view_controller.go).
//
//   - It asks with the person's own sign-in alone, so it needs no device of the network and no sidecar.
//   - An application gave itself its name. Only one that URnetwork registered is Verified; any other's row has the host
//     that the server tied it to, which the screen shows with the name.
//   - A Team's Owners and Admins see everybody's, each with who allowed it.
//   - An end is asked first and names whose application it is. The server ends it again as often as it is asked, so one
//     whose answer didn't come is confirmed again by the person, never by itself.
//   - What the end doesn't reach is in the answer (SidecarApplicationEnd): it is said and never left out.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	apiApplicationsPath      = "/oauth/applications"
	apiApplicationRevokePath = "/oauth/application-revoke"
)

// Where approving an application sent the person (SidecarApplicationRow.AddressTypeId).
const (
	SidecarApplicationAddressNone = ""
	// a site, by its host
	SidecarApplicationAddressWeb = "web"
	// a program on the person's own computer
	SidecarApplicationAddressLoopback = "loopback"
	// an app, by its private address scheme
	SidecarApplicationAddressApp = "app"
)

// Where an end is (SidecarApplicationEnd.StateId).
const (
	SidecarApplicationEndConfirm = "confirm"
	SidecarApplicationEndWorking = "working"
	SidecarApplicationEndDone    = "done"
	// the answer didn't come, so it may still have access. ConfirmEnd asks again
	SidecarApplicationEndUnconfirmed = "unconfirmed"
	// the person may not end somebody else's
	SidecarApplicationEndNotAllowed = "not_allowed"
)

// The most of an answer that is read into rows.
const sidecarApplicationsMax = 10000

// GET /oauth/applications.
type apiApplicationsResult struct {
	Applications []*apiApplication `json:"applications"`
	AllMembers   bool              `json:"all_members"`
}

type apiApplication struct {
	ClientId     string     `json:"client_id"`
	ClientName   string     `json:"client_name"`
	ClientUri    string     `json:"client_uri"`
	Verified     bool       `json:"verified"`
	RedirectHost string     `json:"redirect_host"`
	RedirectType string     `json:"redirect_type"`
	Scopes       []string   `json:"scopes"`
	ApproveTime  time.Time  `json:"approve_time"`
	RenewTime    *time.Time `json:"renew_time"`
	UserId       *Id        `json:"user_id"`
	Email        string     `json:"email"`
	Own          bool       `json:"own"`
}

// POST /oauth/application-revoke.
type apiApplicationRevokeArgs struct {
	ClientId string `json:"client_id"`
	UserId   *Id    `json:"user_id"`
}

type apiApplicationRevokeResult struct {
	Ended   *bool `json:"ended"`
	Remains *struct {
		Resources []*struct {
			Resource  string    `json:"resource"`
			UntilTime time.Time `json:"until_time"`
		} `json:"resources"`
		McpEnclave bool `json:"mcp_enclave"`
	} `json:"remains"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarApplicationsViewListener interface {
	ApplicationsViewChanged()
}

// One application as one person allowed it.
type SidecarApplicationRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// what the application calls itself, "" for no name
	Name string `json:"name"`
	// URnetwork registered it
	Verified bool `json:"verified"`
	// the host, or an app's address scheme, that the server tied it to, "" for none
	Address string `json:"address"`
	// a SidecarApplicationAddress* value
	AddressTypeId string `json:"address_type_id"`
	// its own site, for a link, "" for none
	SiteUrl string `json:"site_url"`
	// what it may do, as the consent page listed it (openid, offline_access, mcp:read, ...)
	ScopeIds *StringList `json:"scope_ids"`
	// when it was last allowed, and when it last renewed its access, 0 for one that can't renew it
	AllowedAtMillis int64 `json:"allowed_at_millis"`
	RenewedAtMillis int64 `json:"renewed_at_millis"`
	// the signed-in person allowed it. Else Email says who did, "" for not known
	Own   bool   `json:"own"`
	Email string `json:"email"`

	clientId string
	userId   Id
}

func (self *SidecarApplicationRow) rowKey() string {
	return self.Key
}

func (self *SidecarApplicationRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarApplicationRowList struct {
	exportedList[*SidecarApplicationRow]
}

// Another resource that takes a token which the application already holds, until it lapses.
type SidecarApplicationRemaining struct {
	Address     string `json:"address"`
	UntilMillis int64  `json:"until_millis"`
}

type SidecarApplicationRemainingList struct {
	exportedList[*SidecarApplicationRemaining]
}

// The end of one application's access.
type SidecarApplicationEnd struct {
	Id  int64  `json:"id"`
	Key string `json:"key"`
	// as its row had them when the person asked
	Name     string `json:"name"`
	Verified bool   `json:"verified"`
	Address  string `json:"address"`
	Own      bool   `json:"own"`
	Email    string `json:"email"`
	// a SidecarApplicationEnd* value
	StateId string `json:"state_id"`
	// once done: where it still gets in for a while, and that it may have started the network's MCP enclave, which keeps
	// running, and is billed, until somebody stops it
	Remaining         *SidecarApplicationRemainingList `json:"remaining"`
	McpEnclaveRemains bool                             `json:"mcp_enclave_remains"`
}

// The page as it is now.
type SidecarApplicationsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// of all, before the search
	Count int64 `json:"count"`
	// everybody's in the Team, not the person's own alone
	AllMembers bool `json:"all_members"`
	// SidecarSizeSmall and on, for the form of the list
	SizeId string                     `json:"size_id"`
	Query  string                     `json:"query"`
	List   *SidecarListWindow         `json:"list"`
	Rows   *SidecarApplicationRowList `json:"rows"`
	// the application whose page is open, by its key, "" for none, and as it is now, nil once it is not listed
	ApplicationKey string                 `json:"application_key"`
	Application    *SidecarApplicationRow `json:"application"`
	// nil for none
	End *SidecarApplicationEnd `json:"end"`
}

// The source, on the person's own sign-in.
type sidecarApplicationsSource interface {
	applications(ctx context.Context) (*apiApplicationsResult, error)
	endApplication(ctx context.Context, args *apiApplicationRevokeArgs) (*apiApplicationRevokeResult, error)
}

type sidecarApplicationsApiSource struct {
	api *Api
}

// See sidecarApplicationsSource.
func (self *sidecarApplicationsApiSource) applications(ctx context.Context) (*apiApplicationsResult, error) {
	result := &apiApplicationsResult{}
	if err := self.send(ctx, apiApplicationsPath, nil, result); err != nil {
		return nil, err
	}
	if result.Applications == nil {
		return nil, errors.New("applications: no list")
	}
	return result, nil
}

// See sidecarApplicationsSource.
func (self *sidecarApplicationsApiSource) endApplication(ctx context.Context, args *apiApplicationRevokeArgs) (*apiApplicationRevokeResult, error) {
	result := &apiApplicationRevokeResult{}
	if err := self.send(ctx, apiApplicationRevokePath, args, result); err != nil {
		return nil, err
	}
	return result, nil
}

func (self *sidecarApplicationsApiSource) send(ctx context.Context, path string, args *apiApplicationRevokeArgs, result any) error {
	var body []byte
	if args != nil {
		var err error
		if body, err = json.Marshal(args); err != nil {
			return err
		}
	}
	response, err := self.api.captureTeamMemberSession().send(ctx, self.api.apiUrl+path, body)
	if err != nil {
		return err
	}
	return json.Unmarshal(response, result)
}

// The rows of an answer, the last allowed first. An error for one that can't be shown whole.
func sidecarApplicationRowsOf(result *apiApplicationsResult) ([]*SidecarApplicationRow, error) {
	if sidecarApplicationsMax < len(result.Applications) {
		return nil, errors.New("applications: too many")
	}
	rows := []*SidecarApplicationRow{}
	seen := map[string]bool{}
	for _, application := range result.Applications {
		if application == nil || application.ClientId == "" || application.UserId == nil || application.UserId.id == [16]byte{} || application.ApproveTime.IsZero() {
			return nil, errors.New("applications: one that can't be shown")
		}
		row := &SidecarApplicationRow{
			Key:             application.UserId.String() + " " + application.ClientId,
			Name:            sidecarViewLine(application.ClientName),
			Verified:        application.Verified,
			ScopeIds:        NewStringList(),
			AllowedAtMillis: application.ApproveTime.UnixMilli(),
			Own:             application.Own,
			Email:           sidecarViewLine(application.Email),
			clientId:        application.ClientId,
			userId:          *application.UserId,
		}
		if seen[row.Key] {
			return nil, errors.New("applications: one twice")
		}
		seen[row.Key] = true
		if application.RenewTime != nil {
			row.RenewedAtMillis = application.RenewTime.UnixMilli()
		}
		switch application.RedirectType {
		case SidecarApplicationAddressWeb, SidecarApplicationAddressLoopback, SidecarApplicationAddressApp:
			row.AddressTypeId, row.Address = application.RedirectType, sidecarViewLine(application.RedirectHost)
		}
		if site, err := url.Parse(application.ClientUri); err == nil && site.Scheme == "https" && site.User == nil && site.Hostname() != "" {
			row.SiteUrl = site.String()
		}
		for _, scope := range application.Scopes {
			if scope = sidecarViewLine(scope); scope != "" {
				row.ScopeIds.Add(scope)
			}
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a *SidecarApplicationRow, b *SidecarApplicationRow) int {
		return compareSidecarApplicationRows(b, a)
	})
	return rows, nil
}

// Negative where a was allowed before b.
func compareSidecarApplicationRows(a *SidecarApplicationRow, b *SidecarApplicationRow) int {
	return cmp.Or(cmp.Compare(a.AllowedAtMillis, b.AllowedAtMillis), cmp.Compare(a.Key, b.Key))
}

// Whether what the person reads of it is the same: what it is, whose, and what it may do.
func (self *SidecarApplicationRow) sameTerms(other *SidecarApplicationRow) bool {
	return self.Key == other.Key && self.Name == other.Name && self.Verified == other.Verified && self.Address == other.Address &&
		self.AddressTypeId == other.AddressTypeId && self.Own == other.Own && self.Email == other.Email &&
		self.AllowedAtMillis == other.AllowedAtMillis && slices.Equal(self.ScopeIds.getAll(), other.ScopeIds.getAll())
}

// What the list reads its pages from: set on the view's goroutine, read off it.
type sidecarApplicationPages struct {
	stateLock sync.Mutex
	rows      []*SidecarApplicationRow
}

func (self *sidecarApplicationPages) set(rows []*SidecarApplicationRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

func (self *sidecarApplicationPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarApplicationRow]) (*sidecarPage[SidecarApplicationRow], error) {
	rows := func() []*SidecarApplicationRow {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.rows
	}()
	return sidecarPageAt(len(rows), request, func(i int, from *SidecarApplicationRow) int {
		return compareSidecarApplicationRows(from, rows[i])
	}, func(i int) *SidecarApplicationRow {
		row := *rows[i]
		return &row
	}), nil
}

type sidecarApplicationEnd struct {
	id         int64
	row        *SidecarApplicationRow
	step       string
	remaining  []SidecarApplicationRemaining
	mcpEnclave bool
}

type sidecarApplicationsState struct {
	read sidecarRead
	// all of them, immutable
	rows       []*SidecarApplicationRow
	allMembers bool
	query      string
	listRead   sidecarRead
	window     sidecarWindow[SidecarApplicationRow]
	key        string
	// immutable
	end *sidecarApplicationEnd
}

func (self *sidecarApplicationsState) row(key string) *SidecarApplicationRow {
	i := slices.IndexFunc(self.rows, func(row *SidecarApplicationRow) bool { return row.Key == key })
	if i < 0 {
		return nil
	}
	return self.rows[i]
}

// The controller. Safe for concurrent use.
type SidecarApplicationsViewController struct {
	*sidecarView[sidecarApplicationsState]
	source   sidecarApplicationsSource
	settings *sidecarConnectedAppsViewSettings
	pages    *sidecarApplicationPages

	// the goroutine's own
	reader    *sidecarReader[sidecarApplicationsState, *apiApplicationsResult]
	list      *sidecarList[sidecarApplicationsState, SidecarApplicationRow]
	queryAsks sidecarViewAsks
	sends     sidecarViewSends
	nextId    int64
}

// The applications that the person signed in to this Api allowed. Close it with the screen.
func (self *Api) OpenSidecarApplicationsViewController() *SidecarApplicationsViewController {
	return newSidecarApplicationsViewController(self.ctx, &sidecarApplicationsApiSource{api: self}, newSidecarAccountRowsMember(self), defaultSidecarConnectedAppsViewSettings())
}

func newSidecarApplicationsViewController(ctx context.Context, source sidecarApplicationsSource, member sidecarViewMember, settings *sidecarConnectedAppsViewSettings) *SidecarApplicationsViewController {
	self := &SidecarApplicationsViewController{source: source, settings: settings, pages: &sidecarApplicationPages{}}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarApplicationsState{}, sidecarViewHooks[sidecarApplicationsState]{
		member: member,
		left: func(state *sidecarApplicationsState) {
			*state = sidecarApplicationsState{}
			state.read.fail(&sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}, time.Time{})
		},
		start: func() { self.reader.ask(false) },
	})
	self.reader = &sidecarReader[sidecarApplicationsState, *apiApplicationsResult]{
		view:   self.sidecarView,
		readOf: func(state *sidecarApplicationsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*apiApplicationsResult, error) {
			result, err := source.applications(ctx)
			if status := sidecarApplicationStatus(err); status == http.StatusUnauthorized || status == http.StatusForbidden {
				return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarConnectedAppsSignedOut}
			}
			if err != nil {
				return nil, err
			}
			// an answer that can't be shown whole is no answer
			if _, err := sidecarApplicationRowsOf(result); err != nil {
				return nil, err
			}
			return result, nil
		},
		set: func(state *sidecarApplicationsState, answer *apiApplicationsResult) bool {
			state.rows, _ = sidecarApplicationRowsOf(answer)
			state.allMembers = answer.AllMembers
			state.closeStale()
			self.do(self.showRows)
			return len(state.rows) == 0
		},
	}
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarApplicationsState, SidecarApplicationRow]{
		source:      self.pages,
		settings:    settings.List,
		windowOf:    func(state *sidecarApplicationsState) *sidecarWindow[SidecarApplicationRow] { return &state.window },
		readOf:      func(state *sidecarApplicationsState) *sidecarRead { return &state.listRead },
		compare:     compareSidecarApplicationRows,
		newestFirst: true,
	})
	return self
}

// The status that a request was refused with, 0 for none.
func sidecarApplicationStatus(err error) int {
	var status *connect.HttpStatusError
	if errors.As(err, &status) {
		return status.StatusCode
	}
	return 0
}

// Closes a question about an application that is not as it was asked about any more.
func (self *sidecarApplicationsState) closeStale() {
	if self.end != nil && self.end.step == SidecarApplicationEndConfirm {
		if row := self.row(self.end.row.Key); row == nil || !row.sameTerms(self.end.row) {
			self.end = nil
		}
	}
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarApplicationsViewController) AddListener(listener SidecarApplicationsViewListener) Sub {
	return self.listen(listener.ApplicationsViewChanged)
}

// Reads them again, as the person asked.
func (self *SidecarApplicationsViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

func (self *SidecarApplicationsViewController) showRows() {
	state := self.current()
	query := strings.ToLower(strings.TrimSpace(state.query))
	rows := slices.DeleteFunc(slices.Clone(state.rows), func(row *SidecarApplicationRow) bool {
		return !strings.Contains(strings.ToLower(row.Name), query) && !strings.Contains(strings.ToLower(row.Address), query) &&
			!strings.Contains(strings.ToLower(row.Email), query)
	})
	self.pages.set(rows)
	self.list.open()
}

// Searches them by name, address and who allowed them.
func (self *SidecarApplicationsViewController) SetQuery(query string) {
	self.do(func() {
		if runes := []rune(query); self.settings.QueryRuneCount < len(runes) {
			query = string(runes[:self.settings.QueryRuneCount])
		}
		if query == self.current().query {
			return
		}
		self.change(func(state *sidecarApplicationsState) { state.query = query })
		sidecarViewAsk(self.sidecarView, &self.queryAsks, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, self.settings.QueryWait)
		}, func(_ bool, err error) {
			self.showRows()
			self.list.openNewest()
		})
	})
}

// Loads the next ones, as the app nears the end.
func (self *SidecarApplicationsViewController) LoadMore() {
	self.do(self.list.loadOlder)
}

// Loads the ones before those shown, as the app nears the beginning.
func (self *SidecarApplicationsViewController) LoadEarlier() {
	self.do(self.list.loadNewer)
}

// Whether the list is at its beginning, as the app's scrolling says.
func (self *SidecarApplicationsViewController) SetAtStart(atStart bool) {
	self.do(func() { self.list.setAtNewest(atStart) })
}

// Opens the page of one, in place of the one that is open.
func (self *SidecarApplicationsViewController) OpenApplication(key string) {
	self.do(func() {
		if self.current().row(key) != nil {
			self.change(func(state *sidecarApplicationsState) { state.key = key })
		}
	})
}

func (self *SidecarApplicationsViewController) CloseApplication() {
	self.do(func() {
		self.change(func(state *sidecarApplicationsState) { state.key = "" })
	})
}

// Asks whether to end the access of the application whose page is open. The question is of what is shown, and of that
// alone.
func (self *SidecarApplicationsViewController) OpenEnd() {
	self.do(func() {
		state := self.current()
		row := state.row(state.key)
		if row == nil || state.end != nil && state.end.step == SidecarApplicationEndWorking {
			return
		}
		self.nextId += 1
		self.setEnd(&sidecarApplicationEnd{id: self.nextId, row: row, step: SidecarApplicationEndConfirm})
	})
}

func (self *SidecarApplicationsViewController) setEnd(end *sidecarApplicationEnd) {
	self.change(func(state *sidecarApplicationsState) { state.end = end })
}

// Closes the question or what became of it, once nothing is being sent.
func (self *SidecarApplicationsViewController) CloseEnd(id int64) {
	self.do(func() {
		if end := self.current().end; end != nil && end.id == id && end.step != SidecarApplicationEndWorking {
			self.setEnd(nil)
		}
	})
}

// Ends the access that the question is of. Again after an answer that didn't come.
func (self *SidecarApplicationsViewController) ConfirmEnd(id int64) {
	self.do(func() {
		end := self.current().end
		if end == nil || end.id != id || end.step != SidecarApplicationEndConfirm && end.step != SidecarApplicationEndUnconfirmed {
			return
		}
		working := *end
		working.step = SidecarApplicationEndWorking
		self.setEnd(&working)
		userId := working.row.userId
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*apiApplicationRevokeResult, error) {
			return self.source.endApplication(ctx, &apiApplicationRevokeArgs{ClientId: working.row.clientId, UserId: &userId})
		}, func(result *apiApplicationRevokeResult, err error) {
			next := working
			next.step = SidecarApplicationEndUnconfirmed
			switch {
			case sidecarApplicationStatus(err) == http.StatusForbidden:
				next.step = SidecarApplicationEndNotAllowed
			case err == nil && result.Error != nil && result.Error.Code == "unknown_application":
				// nothing of it is there
				next.step = SidecarApplicationEndDone
			case err == nil && result.Error == nil && result.Ended != nil:
				next.step = SidecarApplicationEndDone
				if remains := result.Remains; remains != nil {
					next.mcpEnclave = remains.McpEnclave
					for _, resource := range remains.Resources {
						if resource != nil {
							next.remaining = append(next.remaining, SidecarApplicationRemaining{
								Address: sidecarApplicationHost(resource.Resource), UntilMillis: resource.UntilTime.UnixMilli(),
							})
						}
					}
				}
			}
			self.setEnd(&next)
			self.reader.ask(false)
		})
	})
}

// The host of a resource's address, for a person, or the whole of what is none.
func sidecarApplicationHost(resource string) string {
	if parsed, err := url.Parse(resource); err == nil && parsed.Host != "" {
		return sidecarViewLine(parsed.Host)
	}
	return sidecarViewLine(resource)
}

// The snapshot now, whole.
func (self *SidecarApplicationsViewController) GetSnapshot() *SidecarApplicationsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows as what changed since the version the app holds.
func (self *SidecarApplicationsViewController) GetSnapshotSince(version int64) *SidecarApplicationsSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarApplicationRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := &SidecarApplicationRowList{}
	snapshot := &SidecarApplicationsSnapshot{
		Version:        nowVersion,
		Read:           state.read.snapshot(),
		Count:          int64(len(state.rows)),
		AllMembers:     state.allMembers,
		SizeId:         sidecarSizeOf(len(state.rows)),
		Query:          state.query,
		List:           sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:           rows,
		ApplicationKey: state.key,
	}
	if row := state.row(state.key); row != nil {
		application := *row
		snapshot.Application = &application
	}
	if end := state.end; end != nil {
		snapshot.End = &SidecarApplicationEnd{
			Id: end.id, Key: end.row.Key, Name: end.row.Name, Verified: end.row.Verified, Address: end.row.Address, Own: end.row.Own, Email: end.row.Email,
			StateId: end.step, Remaining: &SidecarApplicationRemainingList{}, McpEnclaveRemains: end.mcpEnclave,
		}
		for _, remaining := range end.remaining {
			snapshot.End.Remaining.Add(&remaining)
		}
	}
	return snapshot
}
