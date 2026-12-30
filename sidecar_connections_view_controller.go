//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_connections_view_controller.go -- Connected services (DESIGN-COMPUTE.md
// §15.3, §25): the accounts the person's agents may use, connecting one, and
// ending one.
//
// A sign-in is the person's, in the system's browser. It goes on when the page
// hides, which it does on a phone while the browser is in front, and leaving the
// browser is no error. Where a service's disclosure was not acknowledged yet,
// nothing begins: DisclosureId names it for the app to show whole, and
// ContinueSignIn goes on once the person did.
//
// In a desktop app `ur daemon` runs the sign-in and the app only opens its page
// (sidecar_page_opener.go). Nobody can tell that a browser window was closed, so
// the page waits, with Cancel and OpenSignInPageAgain, until the sign-in's ten
// minutes are over.
//
// On ur.io no program may open a tab: SignInAddress is a link that the person opens.
// The service sends that tab back to the key origin, whose sheet then asks for their
// yes with the passkey, naming the account (sidecar's oauth_page_sign_in.go). A
// service that ur.io has no client of is signed in to in an app or by ur
// (SignInElsewhere), and is not among Services.
//
// Disconnect shows first what goes with the connection, and ends what was shown.
// No token is ever in a snapshot.
//
// What a removed device could still sign in to is listed beside the connections
// (sidecar_connection_replaces.go): Replace ends the old sign-ins at the service
// and signs in again, DismissReplace is the person's word that they saw to it.

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarConnectionsViewListener interface {
	ConnectionsViewChanged()
}

// How a connection stands (SidecarConnectionRow.StateId).
const (
	SidecarConnectionActive = "active"
	// the service ended it: Reconnect
	SidecarConnectionRejected = "rejected"
	// the service refuses URnetwork's app: nothing to do for the person
	SidecarConnectionSuspended = "suspended"
	// it was made on another device, and works here after UseHere
	SidecarConnectionElsewhere = "elsewhere"
)

// What was asked (SidecarConnectionsSnapshot.ActId).
const (
	SidecarConnectionActNone       = ""
	SidecarConnectionActConnect    = "new"
	SidecarConnectionActAddFeature = "add_feature"
	SidecarConnectionActUseHere    = "use_here"
	SidecarConnectionActReconnect  = "reconnect"
	SidecarConnectionActDisconnect = "disconnect"
	// ends the old sign-ins of a connection a removed device held, and signs in
	// again
	SidecarConnectionActReplace = "replace"
	// the person's word that one need not be replaced
	SidecarConnectionActDismissReplace = "dismiss_replace"
)

// How the last act went (SidecarConnectionsSnapshot.NoticeId).
const (
	SidecarConnectionNoticeNone      = ""
	SidecarConnectionNoticeConnected = "connected"
	// connected, and the service did not allow every feature the person chose
	SidecarConnectionNoticeFeaturesOff = "features_off"
	// ended, and what of it the provider keeps is for the person to remove there:
	// PageUrl
	SidecarConnectionNoticeDisconnected = "disconnected"
	// signed in again, and the service ended the old sign-ins
	SidecarConnectionNoticeReplaced = "replaced"
	// signed in again, at a service that ends no single sign-in: the old one works
	// until the person removed URnetwork there (PageUrl, "" where that is not known)
	SidecarConnectionNoticeReplacedOldStands = "replaced_old_stands"
	// the old sign-ins have ended, and the person did not sign in again: the
	// connection works on none of their devices until they do. NoticeErrorId says
	// why, "" where they left the page or an Android phone's account picker
	SidecarConnectionNoticeReplaceUnfinished = "replace_unfinished"
	// NoticeErrorId and NoticeText say why
	SidecarConnectionNoticeRefused = "refused"
	// it may have been done: what is shown once read again says
	SidecarConnectionNoticeCheck = "check"
)

// Refusals the app has words for (SidecarConnectionsSnapshot.NoticeErrorId).
const (
	SidecarConnectionErrorDisclosure = "disclosure_required"
	// the person left the sign-in: nothing is said of it
	SidecarConnectionErrorDeclined = "declined"
	SidecarConnectionErrorExpired  = "expired"
	SidecarConnectionErrorMaxCount = "max_count"
	// what the person confirmed is not what stands now
	SidecarConnectionErrorChanged = "changed"
	// a token could not be ended at its provider
	SidecarConnectionErrorNotRevoked = "not_revoked"
	// no browser here to sign in with
	SidecarConnectionErrorNoBrowser = "no_browser"
	// another sign-in was begun on this device, which ended this one. Beside it
	// SidecarErrorOtherMember, where this computer's ur is another member's, and
	// SidecarErrorUnsupported, where it is older than this
	SidecarConnectionErrorReplaced = "replaced"
	// this device's connected services do not run, or no ur answers
	SidecarConnectionErrorUnavailable = "unavailable"
)

// One thing a connection may be used for.
type SidecarConnectionFeature struct {
	Id string `json:"id"`
	// what it lets an agent do, in the policy's words, "" when not known
	Words string `json:"words"`
	// on: the service allowed it, and it works on this device. Of a service that
	// is being connected, the person chose it
	On bool `json:"on"`
	// the connection does not have it: AddFeature
	CanAdd bool `json:"can_add"`
}

type SidecarConnectionFeatureList struct {
	exportedList[*SidecarConnectionFeature]
}

func NewSidecarConnectionFeatureList() *SidecarConnectionFeatureList {
	return &SidecarConnectionFeatureList{
		exportedList: *newExportedList[*SidecarConnectionFeature](),
	}
}

// One connection. Immutable.
type SidecarConnectionRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the person's name for it, the service's id at first
	Label     string `json:"label"`
	ServiceId string `json:"service_id"`
	// "" where the network's policy lists the service no more
	ServiceName string `json:"service_name"`
	AccountName string `json:"account_name"`
	// a SidecarConnection* state
	StateId string `json:"state_id"`
	// why it was rejected or suspended: invalid_grant, unauthorized, refresh_lost
	// or client_refused, "" for none
	ReasonId string                        `json:"reason_id"`
	Features *SidecarConnectionFeatureList `json:"features"`
	// it goes out by the person's own address, not by URnetwork
	Direct bool `json:"direct"`
	// 0 when not known
	ConnectedAtMillis int64 `json:"connected_at_millis"`
	// the last time the service renewed it
	RefreshedAtMillis int64 `json:"refreshed_at_millis"`
	// on ur.io: the service is only signed in to in an app or by ur, so no feature is
	// added here and Reconnect does nothing
	SignInElsewhere bool `json:"sign_in_elsewhere"`
}

type SidecarConnectionRowList struct {
	exportedList[*SidecarConnectionRow]
}

func NewSidecarConnectionRowList() *SidecarConnectionRowList {
	return &SidecarConnectionRowList{
		exportedList: *newExportedList[*SidecarConnectionRow](),
	}
}

// See sidecarListRow.
func (self *SidecarConnectionRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarConnectionRow) rowVersion() *int64 {
	return &self.Version
}

// The first made is the first shown: a connection keeps its place as another is
// added.
func compareSidecarConnectionRows(a *SidecarConnectionRow, b *SidecarConnectionRow) int {
	return cmp.Compare(b.ConnectedAtMillis, a.ConnectedAtMillis)
}

// A service that can be connected. Immutable.
type SidecarConnectService struct {
	Id       string                        `json:"id"`
	Name     string                        `json:"name"`
	Features *SidecarConnectionFeatureList `json:"features"`
	// what the service sees, in one line, "" when this device cannot say
	Summary string `json:"summary"`
	// the disclosure that says it whole
	DisclosureId string `json:"disclosure_id"`

	// it is known for its connections' names alone: no sign-in to it begins here
	elsewhere bool
}

type SidecarConnectServiceList struct {
	exportedList[*SidecarConnectService]
}

func NewSidecarConnectServiceList() *SidecarConnectServiceList {
	return &SidecarConnectServiceList{
		exportedList: *newExportedList[*SidecarConnectService](),
	}
}

// What ending a connection does, for the person to confirm.
type SidecarConnectionEnding struct {
	// Disconnect names it. 0 while it is read
	Version     int64  `json:"version"`
	Key         string `json:"key"`
	Label       string `json:"label"`
	AccountName string `json:"account_name"`
	// the calendars that go with it
	CalendarNames *StringList `json:"calendar_names"`
	// it could not be read: Retry, by AskDisconnect
	Failed bool `json:"failed"`
	// a token could not be ended at the provider. The connection is off, and
	// Disconnect with anyway deletes what is kept of it here
	NotRevoked bool `json:"not_revoked"`
}

// The page as it is now.
type SidecarConnectionsSnapshot struct {
	Version int64                     `json:"version"`
	Read    *SidecarReadState         `json:"read"`
	List    *SidecarListWindow        `json:"list"`
	Rows    *SidecarConnectionRowList `json:"rows"`

	// this app can run a sign-in. Without it the page says where to connect
	CanConnect bool `json:"can_connect"`
	// what can be connected, and how its read went
	ServicesRead *SidecarReadState          `json:"services_read"`
	Services     *SidecarConnectServiceList `json:"services"`
	// the service that is being connected, with the person's choices in its
	// features; nil for none
	Service *SidecarConnectService `json:"service"`

	// what is being asked, a SidecarConnectionAct* value, and of which row
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// a SidecarSignInPage* value
	SignInPageId string `json:"sign_in_page_id"`
	// on ur.io the service's page, for a link that the person opens in a tab of its own,
	// "" while none waits and in every app
	SignInAddress string `json:"sign_in_address"`
	// the disclosure to show before the sign-in goes on, "" for none
	DisclosureId string `json:"disclosure_id"`
	// nil while none is being ended
	Ending *SidecarConnectionEnding `json:"ending"`

	// what removed devices could still sign in to, connections and calendars, and
	// how its read went. Without an answer it is not known, and not empty
	ReplacesRead *SidecarReadState             `json:"replaces_read"`
	Replaces     *SidecarConnectionReplaceList `json:"replaces"`

	// a SidecarConnectionNotice* value, with whose it is
	NoticeId      string `json:"notice_id"`
	NoticeName    string `json:"notice_name"`
	NoticeErrorId string `json:"notice_error_id"`
	NoticeText    string `json:"notice_text"`
	PageUrl       string `json:"page_url"`
}

// A connection as the source gives it. Its features are those the person chose.
type sidecarConnection struct {
	row      SidecarConnectionRow
	features []SidecarConnectionFeature
}

// A sign-in as the source runs it.
type sidecarSignInAsk struct {
	// a SidecarConnectionAct* value
	actId string
	// a new connection's service, or the connection
	serviceId string
	key       string
	// of a new connection those the person chose, else the one added
	featureIds []string
	// an Android app takes the redirect by its verified App Link
	appLink bool
	// for the page: whose it is
	name string
	// of a replacement: the service ends no sign-in, so the person ends the old one
	// there, at pageUrl where that is known
	keepsOld bool
	pageUrl  string
	// hears of a page that the app's browser was given, or refused, and that open
	// gives it again: the same sign-in's, never another. On any goroutine
	paged func(open func() bool, opened bool)
	// hears of a page that only the person's own press may open, on ur.io. On any
	// goroutine
	linked func(address string)
}

// Whether running it ends the sign-ins there were, at the service.
func (self *sidecarSignInAsk) endsOld() bool {
	return self.actId == SidecarConnectionActReplace && !self.keepsOld
}

// How it ended for the person who left it, ended and err being what the source came
// back with: declined, with what had ended by then. Where an old sign-in may have
// ended and that is not known, it stays so.
func (self *sidecarSignInAsk) left(ended *sidecarConnectionEnd, err error) (*sidecarConnectionEnd, error) {
	switch {
	case err != nil:
		if self.endsOld() {
			return nil, err
		}
		return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined}, nil
	case ended.refusalId == "" || ended.refusalId == SidecarConnectionErrorNotRevoked:
		return ended, nil
	}
	return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined, oldEnded: ended.oldEnded}, nil
}

// How a sign-in or an ending went.
type sidecarConnectionEnd struct {
	label           string
	featuresOff     bool
	refusalId       string
	text            string
	disclosureId    string
	providerPageUrl string
	// of a replacement: the service has ended every old sign-in, whatever became of
	// the new one
	oldEnded bool
}

// What ending a connection does, as the source read it.
type sidecarConnectionPlan struct {
	key           string
	calendarNames []string
	// the calendars' ids, which the act names
	calendarIds []string
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarConnectionsViewSource interface {
	connections(ctx context.Context) ([]*sidecarConnection, error)
	// what the person can connect. Reading it has this device fetch a newer signed
	// list of them, once
	services(ctx context.Context) ([]*SidecarConnectService, error)
	// hears that a newer list is here, until the answer closes; nil where none comes
	listenServices(changed func()) Sub
	// whether the app gave a browser to sign in with
	connects() bool
	// runs one sign-in to its end, which is the person's time. An error says that
	// how it ended is not known
	signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error)
	plan(ctx context.Context, row *SidecarConnectionRow) (*sidecarConnectionPlan, error)
	disconnect(ctx context.Context, plan *sidecarConnectionPlan, anyway bool) (*sidecarConnectionEnd, error)
	// what removed devices could still sign in to
	replaces(ctx context.Context) ([]*SidecarConnectionReplace, error)
	// tells of each change of it until ctx ends
	followReplaces(ctx context.Context, changed func())
	dismissReplace(ctx context.Context, key string) (*sidecarConnectionEnd, error)
}

// The rows of the answer that is shown as their list's source. Safe for
// concurrent use.
type sidecarConnectionPages struct {
	stateLock sync.Mutex
	rows      []*SidecarConnectionRow
}

func (self *sidecarConnectionPages) set(rows []*SidecarConnectionRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

// See sidecarListSource.
func (self *sidecarConnectionPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarConnectionRow]) (*sidecarPage[SidecarConnectionRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarPageOf(self.rows, request, compareSidecarConnectionRows), nil
}

type sidecarConnectionsViewState struct {
	read     sidecarRead
	rowsRead sidecarRead
	window   sidecarWindow[SidecarConnectionRow]
	connects bool

	servicesRead sidecarRead
	services     []*SidecarConnectService
	// the service being connected, "" for none, and the features chosen
	serviceId        string
	chosenFeatureIds []string
	// ChooseAsked chose them before the services were read
	isAsked bool

	actId         string
	actKey        string
	signInPageId  string
	signInAddress string
	disclosureId  string

	endingKey     string
	endingLabel   string
	endingAccount string
	// nil until it is read
	endingPlan       *sidecarConnectionPlan
	endingVersion    int64
	endingFailed     bool
	endingNotRevoked bool

	replacesRead sidecarRead
	replaces     []*SidecarConnectionReplace

	noticeId      string
	noticeName    string
	noticeErrorId string
	noticeText    string
	pageUrl       string
}

func (self *sidecarConnectionsViewState) dropNotice() {
	self.noticeId, self.noticeName, self.noticeErrorId, self.noticeText, self.pageUrl = "", "", "", "", ""
}

func (self *sidecarConnectionsViewState) dropEnding() {
	self.endingKey, self.endingLabel, self.endingAccount, self.endingPlan = "", "", "", nil
	self.endingFailed, self.endingNotRevoked = false, false
}

type SidecarConnectionsViewController struct {
	*sidecarView[sidecarConnectionsViewState]
	source sidecarConnectionsViewSource

	// the goroutine's own
	reader   *sidecarReader[sidecarConnectionsViewState, []*sidecarConnection]
	services *sidecarReader[sidecarConnectionsViewState, []*SidecarConnectService]
	replaces *sidecarReader[sidecarConnectionsViewState, []*SidecarConnectionReplace]
	pages    *sidecarConnectionPages
	list     *sidecarList[sidecarConnectionsViewState, SidecarConnectionRow]
	// the last answer, and whether there is one: a row's words come from the
	// services beside it
	connections []*sidecarConnection
	answered    bool
	plans       sidecarViewAsks
	acts        sidecarViewSends
	appLink     bool
	// the sign-in that runs or that waits for its disclosure, nil for none, and
	// what ends one that runs
	signIn       *sidecarSignInAsk
	cancelSignIn context.CancelFunc
	// opens the page of the one that runs again, nil while it has none
	openSignInPage func() bool
}

func newSidecarConnectionsViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarConnectionsViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarConnectionsViewController {
	self := &SidecarConnectionsViewController{
		source: source,
		pages:  &sidecarConnectionPages{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarConnectionsViewState{}, sidecarViewHooks[sidecarConnectionsViewState]{
		member: member,
		left: func(state *sidecarConnectionsViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.servicesRead.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.replacesRead.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			ctx, cancel := context.WithCancel(self.ctx)
			self.keep(newSub(cancel))
			go self.source.followReplaces(ctx, func() {
				self.do(func() { self.replaces.ask(false) })
			})
			if sub := self.source.listenServices(func() {
				self.do(func() { self.services.ask(false) })
			}); sub != nil {
				self.keep(sub)
			}
			self.refresh(false)
		},
		stop: func() {
			self.pages.set(nil)
			self.connections, self.answered = nil, false
		},
		forget: func(state *sidecarConnectionsViewState) {
			// what is being ended is asked again
			if state.actId == SidecarConnectionActNone {
				state.dropEnding()
			}
			if state.read.hidden != "" {
				state.window = sidecarWindow[SidecarConnectionRow]{}
				state.services = nil
				state.replaces = nil
				state.serviceId, state.chosenFeatureIds, state.disclosureId = "", nil, ""
				state.dropEnding()
			}
		},
	})
	self.reader = &sidecarReader[sidecarConnectionsViewState, []*sidecarConnection]{
		view:   self.sidecarView,
		readOf: func(state *sidecarConnectionsViewState) *sidecarRead { return &state.read },
		read:   source.connections,
		set: func(state *sidecarConnectionsViewState, answer []*sidecarConnection) bool {
			self.connections, self.answered = answer, true
			self.do(self.showRows)
			return len(answer) == 0
		},
	}
	self.services = &sidecarReader[sidecarConnectionsViewState, []*SidecarConnectService]{
		view:   self.sidecarView,
		readOf: func(state *sidecarConnectionsViewState) *sidecarRead { return &state.servicesRead },
		read:   source.services,
		set: func(state *sidecarConnectionsViewState, answer []*SidecarConnectService) bool {
			state.services = answer
			state.fitAsked()
			self.do(self.showRows)
			return len(answer) == 0
		},
	}
	self.replaces = &sidecarReader[sidecarConnectionsViewState, []*SidecarConnectionReplace]{
		view:   self.sidecarView,
		readOf: func(state *sidecarConnectionsViewState) *sidecarRead { return &state.replacesRead },
		read:   source.replaces,
		set: func(state *sidecarConnectionsViewState, answer []*SidecarConnectionReplace) bool {
			state.replaces = answer
			return len(answer) == 0
		},
	}
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarConnectionsViewState, SidecarConnectionRow]{
		source:      self.pages,
		settings:    listSettings,
		windowOf:    func(state *sidecarConnectionsViewState) *sidecarWindow[SidecarConnectionRow] { return &state.window },
		readOf:      func(state *sidecarConnectionsViewState) *sidecarRead { return &state.rowsRead },
		compare:     compareSidecarConnectionRows,
		newestFirst: true,
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarConnectionsViewController) AddListener(listener SidecarConnectionsViewListener) Sub {
	return self.listen(listener.ConnectionsViewChanged)
}

func (self *SidecarConnectionsViewController) refresh(asked bool) {
	connects := self.source.connects()
	self.change(func(state *sidecarConnectionsViewState) { state.connects = connects })
	self.reader.ask(asked)
	self.services.ask(asked)
	self.replaces.ask(asked)
}

// Reads the page again: the person's Retry or pull.
func (self *SidecarConnectionsViewController) Refresh() {
	self.do(func() { self.refresh(true) })
}

func (self *SidecarConnectionsViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarConnectionsViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

func sidecarConnectServiceOf(services []*SidecarConnectService, id string) *SidecarConnectService {
	i := slices.IndexFunc(services, func(service *SidecarConnectService) bool { return service.Id == id })
	if id == "" || i < 0 {
		return nil
	}
	return services[i]
}

// Makes the rows of the last answers: a connection with its service's words, and
// with the features it could still have.
func (self *SidecarConnectionsViewController) showRows() {
	if !self.answered {
		return
	}
	state := self.current()
	rows := make([]*SidecarConnectionRow, 0, len(self.connections))
	for _, connection := range self.connections {
		row := connection.row
		service := sidecarConnectServiceOf(state.services, row.ServiceId)
		words := map[string]string{}
		if service != nil {
			row.ServiceName = service.Name
			for _, feature := range service.Features.getAll() {
				words[feature.Id] = feature.Words
			}
		}
		row.SignInElsewhere = service != nil && service.elsewhere
		row.Features = NewSidecarConnectionFeatureList()
		on := false
		for _, feature := range connection.features {
			shown := feature
			shown.Words = words[feature.Id]
			delete(words, feature.Id)
			on = on || feature.On
			row.Features.Add(&shown)
		}
		if row.StateId == SidecarConnectionActive && !on && len(connection.features) != 0 {
			row.StateId = SidecarConnectionElsewhere
		}
		if service != nil && !service.elsewhere && row.StateId == SidecarConnectionActive {
			for _, feature := range service.Features.getAll() {
				if _, missing := words[feature.Id]; missing {
					row.Features.Add(&SidecarConnectionFeature{Id: feature.Id, Words: feature.Words, CanAdd: true})
				}
			}
		}
		rows = append(rows, &row)
	}
	self.pages.set(rows)
	self.list.refresh(false)
}

// The connection of key as it is shown, nil for none.
func (self *SidecarConnectionsViewController) rowOf(key string) *SidecarConnectionRow {
	if self.current().read.hidden != "" {
		return nil
	}
	return self.list.row(key)
}

// Says that an Android app's Auth Tab holds the verified App Link a sign-in comes
// back by. Until then a sign-in comes back by the app's own scheme.
func (self *SidecarConnectionsViewController) SetAppLinkHeld(held bool) {
	self.do(func() { self.appLink = held })
}

// Opens a service to connect it, with nothing chosen.
func (self *SidecarConnectionsViewController) ChooseService(serviceId string) {
	self.do(func() {
		if service := sidecarConnectServiceOf(self.current().services, serviceId); service == nil || service.elsewhere {
			return
		}
		self.change(func(state *sidecarConnectionsViewState) {
			if state.serviceId != serviceId {
				state.serviceId, state.chosenFeatureIds = serviceId, nil
			}
			state.dropNotice()
		})
	})
}

// Closes the service without connecting it.
func (self *SidecarConnectionsViewController) CloseService() {
	self.do(func() {
		self.change(func(state *sidecarConnectionsViewState) {
			if state.actId == SidecarConnectionActNone {
				state.serviceId, state.chosenFeatureIds, state.disclosureId = "", nil, ""
			}
		})
	})
}

// Chooses a feature of the service that is open, or takes it back.
func (self *SidecarConnectionsViewController) SetFeatureOn(featureId string, on bool) {
	self.do(func() {
		service := sidecarConnectServiceOf(self.current().services, self.current().serviceId)
		if service == nil || self.current().actId != "" ||
			!slices.ContainsFunc(service.Features.getAll(), func(feature *SidecarConnectionFeature) bool { return feature.Id == featureId }) {
			return
		}
		self.change(func(state *sidecarConnectionsViewState) {
			chosen := slices.DeleteFunc(slices.Clone(state.chosenFeatureIds), func(id string) bool { return id == featureId })
			if on {
				chosen = append(chosen, featureId)
				slices.Sort(chosen)
			}
			if len(chosen) == 0 {
				chosen = nil
			}
			state.chosenFeatureIds = chosen
		})
	})
}

// Connects the service that is open with the features chosen, one at least.
func (self *SidecarConnectionsViewController) Connect(serviceId string) {
	self.do(func() {
		state := self.current()
		service := sidecarConnectServiceOf(state.services, serviceId)
		if service == nil || state.serviceId != serviceId || len(state.chosenFeatureIds) == 0 {
			return
		}
		self.begin(&sidecarSignInAsk{actId: SidecarConnectionActConnect, serviceId: serviceId, featureIds: slices.Clone(state.chosenFeatureIds), name: service.Name})
	})
}

// Adds one feature to the connection of key, by a sign-in.
func (self *SidecarConnectionsViewController) AddFeature(key string, featureId string) {
	self.do(func() {
		row := self.rowOf(key)
		if row == nil || !slices.ContainsFunc(row.Features.getAll(), func(feature *SidecarConnectionFeature) bool { return feature.Id == featureId && feature.CanAdd }) {
			return
		}
		self.begin(&sidecarSignInAsk{actId: SidecarConnectionActAddFeature, key: key, featureIds: []string{featureId}, name: row.Label})
	})
}

// Makes a connection of another device work on this one, by a sign-in.
func (self *SidecarConnectionsViewController) UseHere(key string) {
	self.do(func() {
		if row := self.rowOf(key); row != nil && row.StateId == SidecarConnectionElsewhere && !row.SignInElsewhere {
			self.begin(&sidecarSignInAsk{actId: SidecarConnectionActUseHere, key: key, name: row.Label})
		}
	})
}

// Signs in again to a connection the service ended.
func (self *SidecarConnectionsViewController) Reconnect(key string) {
	self.do(func() {
		if row := self.rowOf(key); row != nil && row.StateId == SidecarConnectionRejected && !row.SignInElsewhere {
			self.begin(&sidecarSignInAsk{actId: SidecarConnectionActReconnect, key: key, name: row.Label})
		}
	})
}

// What removed devices could still sign in to under key, nil for none.
func (self *SidecarConnectionsViewController) replaceOf(key string) *SidecarConnectionReplace {
	state := self.current()
	i := slices.IndexFunc(state.replaces, func(replace *SidecarConnectionReplace) bool { return replace.Key == key })
	if state.read.hidden != "" || i < 0 {
		return nil
	}
	return state.replaces[i]
}

// Ends the old sign-ins of the connection of key at its service, on every device,
// and signs in again as the same account. Where the service ends none (KeepsOld),
// the person removed URnetwork there first. The app confirms it first.
func (self *SidecarConnectionsViewController) Replace(key string) {
	self.do(func() {
		replace := self.replaceOf(key)
		if replace == nil || replace.KindId != SidecarReplaceConnection || !replace.CanReplace {
			return
		}
		self.begin(&sidecarSignInAsk{actId: SidecarConnectionActReplace, key: key, name: replace.Label, keepsOld: replace.KeepsOld, pageUrl: replace.PageUrl})
	})
}

// The person's word that what stands under key need not be replaced, or that they
// ended the old password or sign-in themselves: it is listed on this device no more.
// Only their own press calls it.
func (self *SidecarConnectionsViewController) DismissReplace(key string) {
	self.do(func() {
		replace := self.replaceOf(key)
		if replace == nil || self.current().actId != "" {
			return
		}
		self.change(func(state *sidecarConnectionsViewState) {
			state.dropNotice()
			state.actId, state.actKey = SidecarConnectionActDismissReplace, key
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarConnectionEnd, error) {
			return self.source.dismissReplace(ctx, key)
		}, func(ended *sidecarConnectionEnd, err error) {
			self.change(func(state *sidecarConnectionsViewState) {
				state.actId, state.actKey = "", ""
				switch {
				case err != nil:
					state.noticeId, state.noticeName = SidecarConnectionNoticeCheck, replace.Label
				case ended.refusalId != "":
					state.noticeId, state.noticeName = SidecarConnectionNoticeRefused, replace.Label
					state.noticeErrorId, state.noticeText = ended.refusalId, sidecarShownText(ended.text)
				}
			})
			self.replaces.ask(false)
		})
	})
}

// Goes on with the sign-in that waited for its disclosure, once the person
// acknowledged it.
func (self *SidecarConnectionsViewController) ContinueSignIn() {
	self.do(func() {
		if self.current().disclosureId != "" && self.signIn != nil {
			self.begin(self.signIn)
		}
	})
}

// Ends the sign-in that runs or waits: the person thought better of it.
func (self *SidecarConnectionsViewController) CancelSignIn() {
	self.do(func() {
		if self.cancelSignIn != nil {
			self.cancelSignIn()
			return
		}
		self.signIn = nil
		self.change(func(state *sidecarConnectionsViewState) { state.disclosureId = "" })
	})
}

// Opens the page of the sign-in that runs once more, for a person who closed it or
// whose browser never showed it.
func (self *SidecarConnectionsViewController) OpenSignInPageAgain() {
	self.do(func() {
		open, ask := self.openSignInPage, self.signIn
		if open == nil {
			return
		}
		go func() {
			ask.paged(open, open())
		}()
	})
}

func (self *SidecarConnectionsViewController) begin(ask *sidecarSignInAsk) {
	if self.current().actId != "" {
		return
	}
	if !self.source.connects() {
		self.change(func(state *sidecarConnectionsViewState) {
			state.connects = false
			state.noticeId, state.noticeErrorId = SidecarConnectionNoticeRefused, SidecarConnectionErrorNoBrowser
		})
		return
	}
	ask.appLink = self.appLink
	ask.paged = func(open func() bool, opened bool) {
		self.do(func() {
			if self.signIn != ask || self.cancelSignIn == nil {
				return
			}
			self.openSignInPage = open
			self.change(func(state *sidecarConnectionsViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
		})
	}
	ask.linked = func(address string) {
		self.do(func() {
			if self.signIn == ask && self.cancelSignIn != nil {
				self.change(func(state *sidecarConnectionsViewState) { state.signInAddress = address })
			}
		})
	}
	self.signIn = ask
	// goes on after the page closes: the connection it makes is the core's to keep, and the next page lists it
	left, cancel := context.WithCancel(context.Background())
	self.cancelSignIn = cancel
	self.change(func(state *sidecarConnectionsViewState) {
		state.dropNotice()
		state.disclosureId = ""
		state.actId, state.actKey = ask.actId, ask.key
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarConnectionEnd, error) {
		ctx, end := context.WithCancel(ctx)
		defer end()
		defer context.AfterFunc(left, end)()
		return self.source.signIn(ctx, ask)
	}, func(ended *sidecarConnectionEnd, err error) {
		if left.Err() != nil {
			ended, err = ask.left(ended, err)
		}
		cancel()
		self.cancelSignIn, self.openSignInPage = nil, nil
		if err != nil || ended.disclosureId == "" {
			self.signIn = nil
		}
		self.change(func(state *sidecarConnectionsViewState) { state.signInEnded(ask, ended, err) })
		self.reader.ask(false)
		if ask.actId == SidecarConnectionActReplace {
			self.replaces.ask(false)
		}
	})
}

// Shows how a sign-in ended. One that the person left says nothing, unless what
// they had has ended by then.
func (self *sidecarConnectionsViewState) signInEnded(ask *sidecarSignInAsk, ended *sidecarConnectionEnd, err error) {
	self.actId, self.actKey, self.signInPageId, self.signInAddress = "", "", SidecarSignInPageNone, ""
	self.noticeName = ask.name
	switch {
	case err != nil:
		self.noticeId = SidecarConnectionNoticeCheck
	case ended.oldEnded && ended.refusalId != "":
		self.noticeId, self.noticeText = SidecarConnectionNoticeReplaceUnfinished, sidecarShownText(ended.text)
		if ended.refusalId != SidecarConnectionErrorDeclined {
			self.noticeErrorId = ended.refusalId
		}
	case ended.disclosureId != "":
		self.disclosureId = ended.disclosureId
	case ended.refusalId == SidecarConnectionErrorDeclined:
	case ended.refusalId != "":
		self.noticeId, self.noticeErrorId, self.noticeText = SidecarConnectionNoticeRefused, ended.refusalId, sidecarShownText(ended.text)
	case ask.actId == SidecarConnectionActReplace:
		self.noticeId = SidecarConnectionNoticeReplaced
		if !ended.oldEnded {
			self.noticeId, self.pageUrl = SidecarConnectionNoticeReplacedOldStands, ask.pageUrl
		}
	default:
		self.noticeId = SidecarConnectionNoticeConnected
		if ended.featuresOff {
			self.noticeId = SidecarConnectionNoticeFeaturesOff
		}
		self.serviceId, self.chosenFeatureIds = "", nil
	}
}

// Reads what ending the connection of key does, for the person to confirm.
func (self *SidecarConnectionsViewController) AskDisconnect(key string) {
	self.do(func() {
		row := self.rowOf(key)
		if row == nil || self.current().actId != "" {
			return
		}
		self.change(func(state *sidecarConnectionsViewState) {
			state.dropNotice()
			state.dropEnding()
			state.endingKey, state.endingLabel, state.endingAccount = key, row.Label, row.AccountName
		})
		sidecarViewAsk(self.sidecarView, &self.plans, func(ctx context.Context) (*sidecarConnectionPlan, error) {
			return self.source.plan(ctx, row)
		}, func(plan *sidecarConnectionPlan, err error) {
			self.change(func(state *sidecarConnectionsViewState) {
				if err != nil {
					state.endingFailed = true
					return
				}
				state.endingPlan = plan
				state.endingVersion += 1
			})
		})
	})
}

// Closes the question without ending anything.
func (self *SidecarConnectionsViewController) KeepConnection() {
	self.do(func() {
		if self.current().actId == "" {
			self.plans.drop()
			self.change(func(state *sidecarConnectionsViewState) { state.dropEnding() })
		}
	})
}

// Ends the connection as endingVersion showed it. anyway goes on though the
// provider keeps a token, which it said before (NotRevoked).
func (self *SidecarConnectionsViewController) Disconnect(endingVersion int64, anyway bool) {
	self.do(func() {
		state := self.current()
		plan := state.endingPlan
		if plan == nil || state.actId != "" || state.endingVersion != endingVersion || anyway && !state.endingNotRevoked {
			return
		}
		self.change(func(state *sidecarConnectionsViewState) {
			state.dropNotice()
			state.actId, state.actKey = SidecarConnectionActDisconnect, plan.key
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarConnectionEnd, error) {
			return self.source.disconnect(ctx, plan, anyway)
		}, func(ended *sidecarConnectionEnd, err error) {
			self.change(func(state *sidecarConnectionsViewState) { state.disconnected(ended, err) })
			self.reader.ask(false)
		})
	})
}

func (self *sidecarConnectionsViewState) disconnected(ended *sidecarConnectionEnd, err error) {
	self.actId, self.actKey = "", ""
	self.noticeName = self.endingLabel
	switch {
	case err != nil:
		self.noticeId = SidecarConnectionNoticeCheck
	case ended.refusalId == SidecarConnectionErrorNotRevoked:
		self.endingNotRevoked = true
		self.endingVersion += 1
		self.pageUrl = ended.providerPageUrl
		return
	case ended.refusalId != "":
		self.noticeId, self.noticeErrorId, self.noticeText = SidecarConnectionNoticeRefused, ended.refusalId, sidecarShownText(ended.text)
	default:
		self.noticeId, self.pageUrl = SidecarConnectionNoticeDisconnected, ended.providerPageUrl
	}
	self.dropEnding()
}

// The notice was seen.
func (self *SidecarConnectionsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarConnectionsViewState) { state.dropNotice() })
	})
}

// The page now, whole.
func (self *SidecarConnectionsViewController) GetSnapshot() *SidecarConnectionsSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its rows as what changed since the version the app holds.
func (self *SidecarConnectionsViewController) GetSnapshotSince(version int64) *SidecarConnectionsSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarConnectionRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot := &SidecarConnectionsSnapshot{
		Version:       nowVersion,
		Read:          sidecarReadWithRows(&state.read, &state.rowsRead).snapshot(),
		Rows:          NewSidecarConnectionRowList(),
		CanConnect:    state.connects,
		ServicesRead:  state.servicesRead.snapshot(),
		Services:      NewSidecarConnectServiceList(),
		ActId:         state.actId,
		ActKey:        state.actKey,
		SignInPageId:  state.signInPageId,
		SignInAddress: state.signInAddress,
		DisclosureId:  state.disclosureId,
		NoticeId:      state.noticeId,
		NoticeName:    state.noticeName,
		NoticeErrorId: state.noticeErrorId,
		NoticeText:    state.noticeText,
		PageUrl:       state.pageUrl,
		ReplacesRead:  state.replacesRead.snapshot(),
		Replaces:      sidecarConnectionReplaceListOf(state.replaces),
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	for _, service := range state.services {
		if !service.elsewhere {
			snapshot.Services.Add(service)
		}
	}
	if service := sidecarConnectServiceOf(state.services, state.serviceId); service != nil {
		open := *service
		open.Features = NewSidecarConnectionFeatureList()
		for _, feature := range service.Features.getAll() {
			open.Features.Add(&SidecarConnectionFeature{Id: feature.Id, Words: feature.Words, On: slices.Contains(state.chosenFeatureIds, feature.Id)})
		}
		snapshot.Service = &open
	}
	if state.endingKey != "" {
		snapshot.Ending = &SidecarConnectionEnding{
			Key:           state.endingKey,
			Label:         state.endingLabel,
			AccountName:   state.endingAccount,
			CalendarNames: NewStringList(),
			Failed:        state.endingFailed,
			NotRevoked:    state.endingNotRevoked,
		}
		if state.endingPlan != nil {
			snapshot.Ending.Version = state.endingVersion
			snapshot.Ending.CalendarNames.addAll(state.endingPlan.calendarNames...)
		}
	}
	return snapshot
}
