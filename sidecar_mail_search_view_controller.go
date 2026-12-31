//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_search_view_controller.go -- searching the mail (DESIGN-UI.md B5):
// what the person typed, where and since when, the matches as the core ranked
// them, older mail, and who searches it.
//
// The core searches repos and names a message by its place in one. Which repo is
// the person's own mailbox, and at which address a message landed, it does not
// say: that is read once from the newest mail, a bounded way back, whatever is
// typed. A match that could not be placed is left out of an inbox's results, and
// Limited says that there may be more, so "no matches" is never claimed of mail
// that was not looked at.
//
// Older mail is searched only when the person asks, on a metered network only
// after they allowed the very download that shows, and by another person's
// device only after they answered the notice that names it. What was typed goes
// to the core alone, and is never kept or logged. It stays while the screen is
// behind another, so the way back from a message is to the same matches, and
// Clear forgets it.
//
// On a device paired with the one that receives the mail, that one searches, over
// the pairing, and no other device is asked. While it is away, what this device
// kept of its mail is searched, and the snapshot says who is offline (Q-UI-82).

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Since when (SetTime). Keep these untyped so gomobile exports them on every app
// platform.
const (
	SidecarMailSearchAnyTime = ""
	SidecarMailSearchWeek    = "week"
	SidecarMailSearchMonth   = "month"
	SidecarMailSearchYear    = "year"
)

// Called when the search changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailSearchListener interface {
	MailSearchChanged()
}

// One message that matches. Never logged.
type SidecarMailMatch struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// what the message's screen opens
	MessageId string `json:"message_id"`
	// the sender's own claim, "" where it gives none, and the address beside it
	SenderName    string `json:"sender_name"`
	SenderAddress string `json:"sender_address"`
	SenderInitial string `json:"sender_initial"`
	SenderColor   int    `json:"sender_color"`
	Subject       string `json:"subject"`
	Snippet       string `json:"snippet"`
	TimeMillis    int64  `json:"time_millis"`
	// the inbox it landed in as it is called, "" where that is not known or is the
	// one searched
	InboxName string `json:"inbox_name"`
	// a SidecarSearchHit* state: verified, confirmed, possible or near; "" for one
	// not known
	State string `json:"state"`
	// near: the word it has in place of the one typed
	Correction string `json:"correction"`
	// the device that verified it, "" for this one
	By string `json:"by"`
}

func (self *SidecarMailMatch) rowKey() string {
	return self.Key
}

func (self *SidecarMailMatch) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailMatchList struct {
	exportedList[*SidecarMailMatch]
}

func NewSidecarMailMatchList() *SidecarMailMatchList {
	return &SidecarMailMatchList{
		exportedList: *newExportedList[*SidecarMailMatch](),
	}
}

// A place that can be searched alone.
type SidecarMailSearchScope struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// what SetScope is given
	Address     string `json:"address"`
	GroupRepoId string `json:"group_repo_id"`
	Category    string `json:"category"`
	// as it is called
	Name string `json:"name"`
}

func (self *SidecarMailSearchScope) rowKey() string {
	return self.Key
}

func (self *SidecarMailSearchScope) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailSearchScopeList struct {
	exportedList[*SidecarMailSearchScope]
}

func NewSidecarMailSearchScopeList() *SidecarMailSearchScopeList {
	return &SidecarMailSearchScopeList{
		exportedList: *newExportedList[*SidecarMailSearchScope](),
	}
}

// Another person's device would search the older mail: it is asked only once the
// person allowed it.
type SidecarMailSearchNotice struct {
	// what AnswerNotice is given
	Number int64 `json:"number"`
	// the device, its member, and the one shared inbox it would search
	Device string `json:"device"`
	Member string `json:"member"`
	Inbox  string `json:"inbox"`
	// all three are known. Without them only "Only my devices" is offered
	CanAllow bool             `json:"can_allow"`
	Task     *SidecarMailTask `json:"task"`
}

// Older mail waits to be downloaded on a metered network.
type SidecarMailSearchDownload struct {
	// what AllowDownload is given
	Number    int64 `json:"number"`
	ByteCount int64 `json:"byte_count"`
}

type SidecarMailSearchSnapshot struct {
	Version int64 `json:"version"`
	// of what a search needs first: unavailable where this device has none
	Read *SidecarReadState `json:"read"`

	Text string `json:"text"`
	// where: "" for everywhere
	Address     string `json:"address"`
	GroupRepoId string `json:"group_repo_id"`
	Category    string `json:"category"`
	// as that is called, "" for everywhere
	ScopeName string `json:"scope_name"`
	// a SidecarMailSearch* time
	Time string `json:"time"`
	// the places it can be narrowed to
	ScopeList *SidecarListWindow          `json:"scope_list"`
	Scopes    *SidecarMailSearchScopeList `json:"scopes"`
	// the categories that match by their name or a site's, above the mail, and the
	// logins with no category: ShowCategory opens a row's Category
	Categories *SidecarMailSearchScopeList `json:"categories"`

	List    *SidecarListWindow    `json:"list"`
	Matches *SidecarMailMatchList `json:"matches"`
	// the matches are in the order of their inboxes, one after another
	Grouped bool `json:"grouped"`
	// something is still to come for what was typed
	Searching bool `json:"searching"`
	// every page came
	Done bool `json:"done"`
	// LoadMore has more
	CanLoadMore bool `json:"can_load_more"`
	// older mail is searched too, or can be
	Older          bool `json:"older"`
	CanSearchOlder bool `json:"can_search_older"`
	// there may be matches that are not here, so none here is not "no matches"
	Limited bool `json:"limited"`
	// the group is no longer there, or no longer this person's
	GroupUnavailable bool `json:"group_unavailable"`
	// "", offline or update: what the search waits for
	Waiting  string                     `json:"waiting"`
	Download *SidecarMailSearchDownload `json:"download"`
	// "", asking, answered, partial, fallback or off: what became of asking
	// another device, and which
	Remote   string `json:"remote"`
	RemoteBy string `json:"remote_by"`
	// The devices that would search older mail are away, or the one that receives
	// the mail of this paired device is, so only what this device kept is searched:
	// one by name, "" where that is not known
	IndexerOffline     bool   `json:"indexer_offline"`
	IndexerOfflineName string `json:"indexer_offline_name"`
	// the devices that read a message this one had as possible and found no match
	UnmatchedBy *StringList              `json:"unmatched_by"`
	Notice      *SidecarMailSearchNotice `json:"notice"`
	// why the search stopped short, a SEARCH_ code; "" for no reason. Retry runs
	// it again
	ErrorId string `json:"error_id"`
}

// One search as the core is asked it.
type sidecarDeskSearchQuery struct {
	text string
	// empty only where it is paired: every repo of the member's mail
	repoIds []string
	// the device that receives the mail searches it, over the pairing
	paired       bool
	older        bool
	sinceMillis  int64
	allowMetered bool
	pageCount    int
}

type sidecarDeskHit struct {
	repoId string
	// as a list names it, "" for a hit that is no message
	messageId  string
	timeMillis int64
	title      string
	from       string
	snippet    string
	state      string
	correction string
	by         string
}

// One state of a search's current page, in place of the one before.
type sidecarDeskSearchPage struct {
	hits []*sidecarDeskHit
	// the hits it had, those that are no message with them
	hitCount       int
	uncoveredCount int
	waiting        string
	fetchByteCount int64
	remote         string
	remoteBy       *sidecarDeskSearchIndexer
	fallback       string
	code           string
	done           bool
	// there may be more
	limited bool
	// the device that receives the mail is away: what this one kept was searched
	kept bool
}

type sidecarMailSearchSource interface {
	readMail(ctx context.Context, request *sidecarDeskMailRequest) (*sidecarDeskMailPage, error)
	// Runs a search until ctx ends. Its pages come one after another, on any
	// goroutine; more asks for the next.
	search(ctx context.Context, query *sidecarDeskSearchQuery, page func(page *sidecarDeskSearchPage)) (more func(), err error)
	readSearchIndexers(ctx context.Context) ([]*sidecarDeskSearchIndexer, error)
	// on, own, off, or "" for not known
	readSearchMode(ctx context.Context) (string, error)
	allowSearch(ctx context.Context, memberId string, allow bool) error
}

type sidecarMailSearchSettings struct {
	View *sidecarViewSettings
	// How long typing rests before a search runs: 300 ms.
	TypingRest time.Duration
	// The longest text taken, in characters: 512, the most bytes the core takes.
	TextMaxCount int
	// The matches asked for at a time: 50, and the most held: 500.
	PageCount     int
	MatchMaxCount int
	// Where recent mail landed: 500 at a time, at most 8 times, or back 62 days,
	// past what a phone keeps to search.
	LandingPageCount    int
	LandingPageMaxCount int
	LandingAge          time.Duration
	// The categories shown above the mail: 3, and as many logins with none.
	CategoryMaxCount int
	// From this many matches on they are grouped by inbox, and from the second no
	// longer (DESIGN-UI.md, Size-adaptive display).
	MediumCount int
	LargeCount  int
	// How often who searches is read again while shown, since no source tells of a
	// change: 60 s.
	IndexerInterval time.Duration
}

func defaultSidecarMailSearchSettings() *sidecarMailSearchSettings {
	return &sidecarMailSearchSettings{
		View:                defaultSidecarViewSettings(),
		TypingRest:          300 * time.Millisecond,
		TextMaxCount:        512,
		PageCount:           50,
		MatchMaxCount:       500,
		LandingPageCount:    500,
		LandingPageMaxCount: 8,
		LandingAge:          62 * 24 * time.Hour,
		CategoryMaxCount:    3,
		MediumCount:         13,
		LargeCount:          101,
		IndexerInterval:     60 * time.Second,
	}
}

type sidecarMailSearchState struct {
	read  sidecarRead
	text  string
	scope sidecarMailSearchScope
	time  string
	older bool

	scopeName  string
	scopes     sidecarWindow[SidecarMailSearchScope]
	categories []*SidecarMailSearchScope
	matches    sidecarWindow[SidecarMailMatch]
	grouped    bool

	searching        bool
	done             bool
	canLoadMore      bool
	canSearchOlder   bool
	limited          bool
	groupUnavailable bool
	waiting          string
	download         *SidecarMailSearchDownload
	remote           string
	remoteBy         string
	indexerOffline   bool
	offlineName      string
	unmatchedBy      []string
	notice           *SidecarMailSearchNotice
	errorId          string
}

// Where is searched. The zero value is everywhere.
type sidecarMailSearchScope struct {
	address string
	// the group itself: its address can be another's later
	repoId   string
	category string
}

// Where a message landed.
type sidecarMailLanding struct {
	address  string
	category string
}

// Where recent mail landed, as far as it was read.
type sidecarMailLandings struct {
	at map[string]sidecarMailLanding
	// the repos that hold the person's own mail: one, or it is not known
	ownRepoIds map[string]bool
	pageCount  int
	// it went as far back as it goes, or not
	ended      bool
	incomplete bool
	unreadable bool
	failed     bool
}

// One search under way, or done. The view's goroutine's own.
type sidecarMailSearch struct {
	number int64
	scope  sidecarMailSearchScope
	// the repos asked, and the group's address where only one group is among them
	repoIds    []string
	namedGroup string
	cancel     context.CancelFunc
	more       func()

	// the pages before the one that comes in, the first match first
	earlier []*sidecarDeskHit
	page    *sidecarDeskSearchPage
	// the next state of the page is still to come
	waiting    bool
	full       bool
	noticeTask sidecarMailTask
	// it went to the paired device, which was online as far as the book said
	paired         bool
	receiverOnline bool
}

// Search. Its methods return at once and are safe for concurrent use.
type SidecarMailSearchViewController struct {
	*sidecarView[sidecarMailSearchState]
	source   sidecarMailSearchSource
	desk     *sidecarMailDesk
	settings *sidecarMailSearchSettings

	// the view's goroutine's own
	book        *sidecarDeskBook
	bookCurrent bool
	// where mail landed: read at the desk's inbox revision, and not again before
	// the screen shows anew
	landings       *sidecarMailLandings
	landingAsks    sidecarViewAsks
	landingsTaken  bool
	landingsAsking bool
	inboxRevision  int64

	active       *sidecarMailSearch
	searchNumber int64
	typingAsks   sidecarViewAsks
	typing       bool
	// the matches of the text before show until the first of the new ones come
	keepsMatches bool
	// the screen hid while a search was under way
	interrupted bool

	indexers    []*sidecarDeskSearchIndexer
	mode        string
	indexerAsks sidecarViewAsks
	sends       sidecarViewSends

	matchKeeper sidecarRowKeeper[SidecarMailMatch]
	scopeKeeper sidecarRowKeeper[SidecarMailSearchScope]
	// the book the scopes were worked out from
	scopesBook *sidecarDeskBook
}

func newSidecarMailSearchViewController(
	ctx context.Context,
	source sidecarMailSearchSource,
	desk *sidecarMailDesk,
	settings *sidecarMailSearchSettings,
) *SidecarMailSearchViewController {
	self := &SidecarMailSearchViewController{
		source:   source,
		desk:     desk,
		settings: settings,
		landings: &sidecarMailLandings{},
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailSearchState{}, sidecarViewHooks[sidecarMailSearchState]{
		member: desk.source,
		left: func(state *sidecarMailSearchState) {
			state.read.hidden = SidecarReadNotAllowed
			self.do(self.leave)
		},
		start: self.start,
		stop:  self.stop,
	})
	return self
}

func (self *SidecarMailSearchViewController) AddListener(listener SidecarMailSearchListener) Sub {
	return self.listen(listener.MailSearchChanged)
}

// Searches for the text once typing rests, "" for nothing.
func (self *SidecarMailSearchViewController) SetText(text string) {
	runes := []rune(text)
	if self.settings.TextMaxCount < len(runes) {
		text = string(runes[:self.settings.TextMaxCount])
	}
	self.do(func() {
		if self.current().text == text {
			return
		}
		keeps := self.active != nil || self.keepsMatches
		self.cancelSearch()
		self.typing = strings.TrimSpace(text) != ""
		self.keepsMatches = keeps && self.typing
		self.workOut(func(state *sidecarMailSearchState) {
			state.text = text
			state.older = false
		})
		if !self.typing {
			return
		}
		sidecarViewAsk(self.sidecarView, &self.typingAsks, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, self.settings.TypingRest)
		}, func(rested bool, err error) {
			self.typing = false
			self.startSearch(false)
		})
	})
}

// Searches one inbox, one group by its repo as well, or one category by its
// label; "" for each is everywhere.
func (self *SidecarMailSearchViewController) SetScope(address string, groupRepoId string, category string) {
	groupRepoId = idTextOf(groupRepoId)
	scope := sidecarMailSearchScope{address: address, repoId: groupRepoId, category: category}
	self.narrow(func(state *sidecarMailSearchState) bool {
		changed := state.scope != scope
		state.scope = scope
		return changed
	})
}

// Searches mail of a SidecarMailSearch* time alone.
func (self *SidecarMailSearchViewController) SetTime(time string) {
	self.narrow(func(state *sidecarMailSearchState) bool {
		changed := state.time != time
		state.time = time
		return changed
	})
}

func (self *SidecarMailSearchViewController) narrow(change func(state *sidecarMailSearchState) bool) {
	self.do(func() {
		next := *self.current()
		if !change(&next) {
			return
		}
		self.cancelSearch()
		self.typingAsks.drop()
		self.typing = false
		self.change(func(state *sidecarMailSearchState) {
			change(state)
			state.older = false
		})
		self.startSearch(false)
	})
}

// Searches older mail too, which another device may do.
func (self *SidecarMailSearchViewController) SearchOlder() {
	self.do(func() {
		if !self.current().canSearchOlder {
			return
		}
		self.change(func(state *sidecarMailSearchState) {
			state.older = true
		})
		self.startSearch(false)
	})
}

// The person allowed the download that shows, by its number and size.
func (self *SidecarMailSearchViewController) AllowDownload(number int64, byteCount int64) {
	self.do(func() {
		download := self.current().download
		if download != nil && download.Number == number && download.ByteCount == byteCount {
			self.startSearch(true)
		}
	})
}

func (self *SidecarMailSearchViewController) LoadMore() {
	self.do(func() {
		search := self.active
		if search == nil || !search.canLoadMore() {
			return
		}
		search.earlier = search.hits(self.settings.MatchMaxCount)
		search.page = &sidecarDeskSearchPage{remote: search.page.remote, remoteBy: search.page.remoteBy}
		search.waiting = true
		search.full = false
		self.workOut(nil)
		search.more()
	})
}

// The person answered the notice with number: allow, or only their own devices.
func (self *SidecarMailSearchViewController) AnswerNotice(number int64, allow bool) {
	self.do(func() {
		search := self.active
		notice := self.current().notice
		if search == nil || notice == nil || notice.Number != number || search.noticeTask.running() || allow && !notice.CanAllow {
			return
		}
		memberId := search.page.remoteBy.memberId
		search.noticeTask = sidecarMailTask{state: SidecarMailTaskRunning}
		self.workOut(nil)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.allowSearch(ctx, memberId, allow)
		}, func(answered bool, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.readIndexers()
			if self.active != search {
				return
			}
			if err != nil {
				search.noticeTask = sidecarMailTaskOf(err)
				self.workOut(nil)
				return
			}
			self.startSearch(false)
		})
	})
}

// Reads what failed again, or searches again.
func (self *SidecarMailSearchViewController) Refresh() {
	self.do(func() {
		if self.book == nil || self.desk.current().bookRead.failed {
			self.desk.retry()
		}
		if self.landings.failed {
			self.readLandings()
			return
		}
		self.startSearch(false)
	})
}

// Forgets what was typed and found, for Cancel and for the app's lock.
func (self *SidecarMailSearchViewController) Clear() {
	self.do(func() {
		self.cancelSearch()
		self.typingAsks.drop()
		self.typing = false
		self.interrupted = false
		self.workOut(func(state *sidecarMailSearchState) {
			state.text = ""
			state.time = SidecarMailSearchAnyTime
			state.older = false
		})
		// nothing of it stays among what the app was given
		self.forgetState()
	})
}

func (self *SidecarMailSearchViewController) start() {
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	desk := self.desk.current()
	if self.landingsTaken && desk.inboxRevision != self.inboxRevision {
		// mail came and went while it did not show
		self.landingsTaken = false
	}
	self.inboxRevision = desk.inboxRevision
	self.followDesk()
	self.readIndexers()
	if self.interrupted {
		self.interrupted = false
		self.startSearch(false)
	}
}

// A search that is done, or that rests until more is asked, stays. One that is
// still at it is begun again.
func (self *SidecarMailSearchViewController) stop() {
	self.landingsAsking = false
	if self.typing || self.active != nil && self.active.waiting {
		self.typing = false
		self.interrupted = true
		self.cancelSearch()
	}
}

// The member changed: what was found, and where, is nobody else's.
func (self *SidecarMailSearchViewController) leave() {
	self.cancelSearch()
	self.typingAsks.drop()
	self.landingAsks.drop()
	self.indexerAsks.drop()
	self.typing = false
	self.interrupted = false
	self.book = nil
	self.landings = &sidecarMailLandings{}
	self.landingsTaken = false
	self.landingsAsking = false
	self.indexers = nil
	self.scopesBook = nil
}

func (self *SidecarMailSearchViewController) followDesk() {
	desk := self.desk.current()
	self.book = desk.book
	self.bookCurrent = desk.bookCurrent
	if self.book != nil && !self.landingsTaken && !self.landingsAsking {
		self.readLandings()
	}
	if self.current().scope.repoId != "" && !self.bookCurrent {
		// whether the group is still this person's is asked again first
		self.cancelSearch()
	}
	self.searchPlaces()
}

// Reads where recent mail landed, page after page.
func (self *SidecarMailSearchViewController) readLandings() {
	self.landingsAsking = true
	// the ones held show until all of the new ones are read
	first := !self.landings.ended
	landings := &sidecarMailLandings{at: map[string]sidecarMailLanding{}, ownRepoIds: map[string]bool{}}
	oldestMillis := time.Now().Add(-self.settings.LandingAge).UnixMilli()
	var read func(cursor string)
	read = func(cursor string) {
		sidecarViewAsk(self.sidecarView, &self.landingAsks, func(ctx context.Context) (*sidecarDeskMailPage, error) {
			return self.source.readMail(ctx, &sidecarDeskMailRequest{folder: sidecarDeskFolderAll, cursor: cursor, limit: self.settings.LandingPageCount})
		}, func(page *sidecarDeskMailPage, err error) {
			if first {
				self.landings = landings
			}
			if err != nil {
				self.landingsAsking = false
				if !first {
					return
				}
				landings.failed = true
				landings.incomplete = true
				landings.ended = true
				self.change(func(state *sidecarMailSearchState) {
					state.read.fail(err, time.Time{})
				})
				self.searchPlaces()
				return
			}
			landings.take(page, self.book)
			reachedOldMail := false
			if 0 < len(page.mails) {
				lastMillis := page.mails[len(page.mails)-1].timeMillis
				reachedOldMail = 0 < lastMillis && lastMillis <= oldestMillis
			}
			if page.cursor != "" && page.cursor != cursor && !reachedOldMail && landings.pageCount < self.settings.LandingPageMaxCount {
				self.searchPlaces()
				read(page.cursor)
				return
			}
			landings.incomplete = page.cursor != ""
			landings.ended = true
			self.landings = landings
			self.landingsAsking = false
			self.landingsTaken = true
			self.searchPlaces()
		})
	}
	read("")
}

func (self *sidecarMailLandings) take(page *sidecarDeskMailPage, book *sidecarDeskBook) {
	self.pageCount += 1
	self.unreadable = self.unreadable || 0 < page.unreadableCount
	groupRepoIds := map[string]bool{}
	for _, group := range book.groups {
		groupRepoIds[strings.ToLower(group.repoId)] = true
	}
	for _, mail := range page.mails {
		self.at[mail.repoId+" "+mail.id] = sidecarMailLanding{address: mail.address, category: mail.categoryLabel}
		if mail.repoId != "" && mail.addressKind != sidecarDeskKindGroup && !groupRepoIds[strings.ToLower(mail.repoId)] {
			self.ownRepoIds[mail.repoId] = true
		}
	}
}

// The repo of the person's own mail, "" while it is not known.
func (self *sidecarMailLandings) ownRepoId() string {
	if len(self.ownRepoIds) == 1 {
		for repoId := range self.ownRepoIds {
			return repoId
		}
	}
	return ""
}

// The groups this person is in, and searches.
func (self *SidecarMailSearchViewController) groups() []*sidecarDeskGroup {
	if self.book == nil || self.book.misses(sidecarDeskPartGroups) {
		return nil
	}
	groups := []*sidecarDeskGroup{}
	for _, group := range self.book.groups {
		if group.repoId != "" && group.you() {
			groups = append(groups, group)
		}
	}
	return groups
}

// The repos that a scope is searched in.
type sidecarMailSearchPlaces struct {
	repoIds    []string
	namedGroup string
	// something of the scope is not among them, or cannot be told
	limited          bool
	groupUnavailable bool
}

func (self *SidecarMailSearchViewController) places(state *sidecarMailSearchState) sidecarMailSearchPlaces {
	ownRepoId := self.landings.ownRepoId()
	partial := ownRepoId == "" || !self.landings.ended || self.landings.incomplete || self.landings.unreadable || state.older
	places := sidecarMailSearchPlaces{}
	add := func(repoId string) {
		if repoId != "" && !slices.Contains(places.repoIds, repoId) {
			places.repoIds = append(places.repoIds, repoId)
		}
	}
	groups := self.groups()
	switch scope := state.scope; {
	case scope.repoId != "":
		i := slices.IndexFunc(groups, func(group *sidecarDeskGroup) bool {
			return strings.EqualFold(group.repoId, scope.repoId) && strings.EqualFold(group.address, scope.address)
		})
		if i < 0 || !self.bookCurrent {
			places.limited = true
			places.groupUnavailable = self.bookCurrent
			return places
		}
		places.namedGroup = groups[i].address
		add(groups[i].repoId)
	case scope.category != "":
		places.limited = partial
		add(ownRepoId)
	case scope.address != "":
		places.limited = partial
		if slices.ContainsFunc(self.book.addresses, func(address *sidecarDeskAddress) bool {
			return address.mine && strings.EqualFold(address.address, scope.address)
		}) {
			add(ownRepoId)
		}
	default:
		places.limited = ownRepoId == "" || self.landings.unreadable || self.book.misses(sidecarDeskPartGroups)
		// a paired device asks for all of its mail where it does not know the
		// mailbox's own repo, rather than for the groups alone
		if (0 < self.landings.pageCount || self.landings.failed) && (ownRepoId != "" || self.receiver() == nil) {
			add(ownRepoId)
			for _, group := range groups {
				add(group.repoId)
			}
		}
		if len(groups) == 1 {
			places.namedGroup = groups[0].address
		}
	}
	return places
}

// The device that receives the mail, where this one is paired with it; nil for
// none.
func (self *SidecarMailSearchViewController) receiver() *sidecarDeskPlace {
	if self.book == nil || self.book.place == nil || self.book.place.mode != sidecarDeskPlacePaired {
		return nil
	}
	return self.book.place
}

// Whether anything can be searched: a paired device names no repo where it could
// not read which one its mail lands in, and all of its mail is searched then.
func (self *SidecarMailSearchViewController) searches(state *sidecarMailSearchState, places sidecarMailSearchPlaces) bool {
	return 0 < len(places.repoIds) || self.receiver() != nil && self.landings.ended && state.scope == (sidecarMailSearchScope{})
}

// Searches again where the repos to search are others now, or the device that
// receives the mail came or went.
func (self *SidecarMailSearchViewController) searchPlaces() {
	state := self.current()
	if !self.typing && self.book != nil && strings.TrimSpace(state.text) != "" {
		places := self.places(state)
		receiver := self.receiver()
		if self.active == nil && self.searches(state, places) && !self.interrupted || self.active != nil && (!slices.Equal(self.active.repoIds, places.repoIds) ||
			self.active.paired != (receiver != nil) || receiver != nil && self.active.receiverOnline != receiver.receiverOnline) {
			self.startSearch(false)
			return
		}
	}
	self.workOut(nil)
}

func (self *SidecarMailSearchViewController) cancelSearch() {
	self.keepsMatches = false
	if search := self.active; search != nil {
		self.active = nil
		search.cancel()
	}
}

func (self *SidecarMailSearchViewController) startSearch(allowMetered bool) {
	keeps := self.keepsMatches
	self.cancelSearch()
	state := self.current()
	text := strings.TrimSpace(state.text)
	if text == "" || self.book == nil || !self.checkMember() {
		self.workOut(nil)
		return
	}
	places := self.places(state)
	if !self.searches(state, places) {
		self.workOut(nil)
		return
	}
	self.searchNumber += 1
	ctx, cancel := context.WithCancel(self.ctx)
	search := &sidecarMailSearch{
		number: self.searchNumber, scope: state.scope, repoIds: places.repoIds, namedGroup: places.namedGroup, cancel: cancel,
		page: &sidecarDeskSearchPage{}, waiting: true,
	}
	if receiver := self.receiver(); receiver != nil {
		search.paired, search.receiverOnline = true, receiver.receiverOnline
	}
	self.active = search
	self.keepsMatches = keeps
	more, err := self.source.search(ctx, &sidecarDeskSearchQuery{
		text: text, repoIds: places.repoIds, older: state.older, sinceMillis: self.settings.sinceMillis(state.time),
		allowMetered: allowMetered, pageCount: self.settings.PageCount, paired: search.paired,
	}, func(page *sidecarDeskSearchPage) {
		self.do(func() {
			if self.active == search {
				self.takePage(search, page)
			}
		})
	})
	search.more = more
	if err != nil {
		search.waiting = false
		search.page = &sidecarDeskSearchPage{code: sidecarMailErrorIdOf(err), done: true}
		cancel()
	}
	self.workOut(nil)
}

func (self *sidecarMailSearchSettings) sinceMillis(since string) int64 {
	dayCount := map[string]int{SidecarMailSearchWeek: 7, SidecarMailSearchMonth: 30, SidecarMailSearchYear: 365}[since]
	if dayCount == 0 {
		return 0
	}
	return time.Now().Add(-time.Duration(dayCount) * 24 * time.Hour).UnixMilli()
}

func (self *SidecarMailSearchViewController) takePage(search *sidecarMailSearch, page *sidecarDeskSearchPage) {
	if !self.checkMember() {
		self.cancelSearch()
		return
	}
	if page.code == sidecarMailSearchExpired {
		// what was searched is no longer so
		search.earlier = nil
		page.hits = nil
	}
	search.page = page
	search.full = self.settings.PageCount <= page.hitCount
	search.waiting = !page.done && !search.full && page.waiting == ""
	if page.done {
		search.cancel()
	}
	self.workOut(nil)
}

// The code of a search whose index changed under it (sidecar_search_types.go).
const sidecarMailSearchExpired = "SEARCH_EXPIRED"

// What the matches wait for, how another device answered, and why this one
// searched in its place, as the core says it (sidecar_search_types.go).
const (
	sidecarMailSearchMetered        = "metered"
	sidecarMailSearchRemoteNotice   = "notice"
	sidecarMailSearchRemoteFallback = "fallback"
	sidecarMailSearchModeOn         = "on"
	sidecarMailSearchModeOff        = "off"
)

func (self *sidecarMailSearch) canLoadMore() bool {
	return self.more != nil && self.full && !self.waiting && !self.page.done && self.page.waiting == "" && self.page.remote != sidecarMailSearchRemoteNotice
}

// Every match so far, at most maxCount of the last, one for each message.
func (self *sidecarMailSearch) hits(maxCount int) []*sidecarDeskHit {
	places := map[string]int{}
	hits := []*sidecarDeskHit{}
	for _, hit := range slices.Concat(self.earlier, self.page.hits) {
		if hit.messageId == "" || !(len(self.repoIds) == 0 && self.paired) && !slices.Contains(self.repoIds, hit.repoId) {
			continue
		}
		key := hit.repoId + " " + hit.messageId
		if place, ok := places[key]; ok {
			hits[place] = hit
			continue
		}
		places[key] = len(hits)
		hits = append(hits, hit)
	}
	return hits[max(0, len(hits)-maxCount):]
}

// Reads who may search older mail, and again while the screen shows.
func (self *SidecarMailSearchViewController) readIndexers() {
	type answer struct {
		indexers []*sidecarDeskSearchIndexer
		mode     string
	}
	sidecarViewAsk(self.sidecarView, &self.indexerAsks, func(ctx context.Context) (answer, error) {
		indexers, err := self.source.readSearchIndexers(ctx)
		if err != nil {
			return answer{}, err
		}
		mode, err := self.source.readSearchMode(ctx)
		return answer{indexers: indexers, mode: mode}, err
	}, func(read answer, err error) {
		// what is not known is not said to be away
		self.indexers = read.indexers
		self.mode = read.mode
		self.workOut(nil)
		sidecarViewAsk(self.sidecarView, &self.indexerAsks, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, self.settings.IndexerInterval)
		}, func(passed bool, err error) {
			if err == nil {
				self.readIndexers()
			}
		})
	})
}

// Whether every device that would search older mail is away, and the first's name;
// on a paired device, the one that receives the mail.
func (self *SidecarMailSearchViewController) offline() (bool, string) {
	if receiver := self.receiver(); receiver != nil {
		// no indexer is asked for its mail
		kept := self.active != nil && self.active.page.kept
		if receiver.receiverOnline && !kept {
			return false, ""
		}
		return true, sidecarMailLine(receiver.receiver)
	}
	if self.mode == sidecarMailSearchModeOff {
		return false, ""
	}
	name := ""
	count := 0
	for _, indexer := range self.indexers {
		if !indexer.own && !(self.mode == sidecarMailSearchModeOn && indexer.allowed) {
			continue
		}
		if indexer.state != "unreachable" {
			return false, ""
		}
		if count == 0 {
			name = sidecarMailLine(indexer.name)
		}
		count += 1
	}
	return 0 < count, name
}

// Works out what shows, with a change of what the person set, as one change.
func (self *SidecarMailSearchViewController) workOut(change func(state *sidecarMailSearchState)) {
	sidecarViewSet(self.sidecarView, func(state *sidecarMailSearchState) {
		if change != nil {
			change(state)
		}
		self.workOutScopes(state)
		self.workOutSearch(state)
	})
}

func (self *SidecarMailSearchViewController) workOutScopes(state *sidecarMailSearchState) {
	desk := self.desk.current()
	switch {
	case self.book == nil:
		state.read = desk.bookRead
	case self.landings.failed && self.landings.pageCount == 0 && self.receiver() == nil:
		// it says so itself
	default:
		state.read = sidecarRead{answered: true, updatedAtMillis: desk.bookRead.updatedAtMillis}
	}
	if self.book == nil {
		return
	}
	if self.scopesBook != self.book {
		self.scopesBook = self.book
		scopes := self.scopes()
		state.scopes = self.scopeKeeper.keep(&state.scopes, scopes, len(scopes))
	}
	state.scopeName = state.scope.address + state.scope.category
	for _, scope := range state.scopes.rows {
		if strings.EqualFold(scope.Address, state.scope.address) && strings.EqualFold(scope.GroupRepoId, state.scope.repoId) && scope.Category == state.scope.category {
			state.scopeName = scope.Name
		}
	}
	state.categories = nil
	query := strings.ToLower(strings.TrimSpace(state.text))
	if query == "" || state.scope != (sidecarMailSearchScope{}) {
		return
	}
	for _, category := range self.book.categories {
		if category.matches(query) {
			state.categories = append(state.categories, sidecarMailSearchCategoryOf(category))
		}
		if self.settings.CategoryMaxCount <= len(state.categories) {
			break
		}
	}
	// a login with no category opens as one does, and categories that match don't
	// leave it out
	loginCount := 0
	for _, site := range self.book.entries {
		if site.burned || !site.matches(query) {
			continue
		}
		key := sidecarMailLoginKey + site.entryId
		state.categories = append(state.categories, &SidecarMailSearchScope{Key: key, Category: key, Name: cmp.Or(site.name(), sidecarMailLine(site.username), site.address)})
		loginCount += 1
		if self.settings.CategoryMaxCount <= loginCount {
			return
		}
	}
}

func sidecarMailSearchCategoryOf(category *sidecarDeskCategory) *SidecarMailSearchScope {
	return &SidecarMailSearchScope{Key: "category:" + category.label, Category: category.label, Name: category.name()}
}

// The places the book says can be searched alone.
func (self *SidecarMailSearchViewController) scopes() []*SidecarMailSearchScope {
	scopes := []*SidecarMailSearchScope{}
	if !self.book.misses(sidecarDeskPartAddresses) {
		for _, address := range self.book.addresses {
			if address.mine {
				scopes = append(scopes, &SidecarMailSearchScope{
					Key: "inbox:" + strings.ToLower(address.address), Address: address.address, Name: self.book.inboxName(address.address),
				})
			}
		}
	}
	for _, group := range self.groups() {
		scopes = append(scopes, &SidecarMailSearchScope{
			Key: "group:" + strings.ToLower(group.repoId), Address: group.address, GroupRepoId: group.repoId, Name: self.book.inboxName(group.address),
		})
	}
	if !self.book.misses(sidecarDeskPartCategories) {
		for _, category := range self.book.categories {
			scopes = append(scopes, sidecarMailSearchCategoryOf(category))
		}
	}
	return scopes
}

func (self *SidecarMailSearchViewController) workOutSearch(state *sidecarMailSearchState) {
	hasText := strings.TrimSpace(state.text) != ""
	search := self.active
	places := sidecarMailSearchPlaces{}
	if self.book != nil {
		places = self.places(state)
	}
	page := &sidecarDeskSearchPage{}
	hits := []*sidecarDeskHit{}
	missed := false
	state.unmatchedBy = nil
	if search != nil {
		page = search.page
		for _, hit := range search.hits(self.settings.MatchMaxCount) {
			landing, placed := self.landings.at[hit.repoId+" "+hit.messageId]
			switch scope := search.scope; {
			case scope.repoId != "", scope.address == "" && scope.category == "":
			case scope.category != "" && placed && strings.EqualFold(landing.category, scope.category):
			case scope.category == "" && placed && strings.EqualFold(landing.address, scope.address):
			default:
				missed = missed || !placed
				continue
			}
			if hit.state == "unmatched" {
				// another device read it: it is not a match
				if by := sidecarMailLine(hit.by); by != "" && !slices.Contains(state.unmatchedBy, by) {
					state.unmatchedBy = append(state.unmatchedBy, by)
				}
				continue
			}
			hits = append(hits, hit)
		}
	}
	if !self.keepsMatches || 0 < len(hits) || search != nil && !search.waiting {
		self.keepsMatches = false
		self.workOutMatches(state, hits)
	}

	failed := state.read.failed || state.read.hidden != ""
	state.searching = hasText && !failed && !places.groupUnavailable &&
		(self.typing || search == nil && !self.landings.ended || search != nil && search.waiting)
	state.done = search != nil && page.done
	state.canLoadMore = search != nil && search.canLoadMore()
	state.canSearchOlder = hasText && !state.older && self.searches(state, places)
	state.limited = hasText && (places.limited || !self.searches(state, places) || missed || 0 < page.uncoveredCount || page.limited)
	state.groupUnavailable = places.groupUnavailable
	state.waiting = page.waiting
	state.download = nil
	if page.waiting == sidecarMailSearchMetered && 0 < page.fetchByteCount {
		state.download = &SidecarMailSearchDownload{Number: search.number, ByteCount: page.fetchByteCount}
	}
	state.remote = page.remote
	state.remoteBy = ""
	state.notice = nil
	state.indexerOffline, state.offlineName = self.offline()
	if by := page.remoteBy; by != nil {
		state.remoteBy = sidecarMailLine(by.name)
		if page.remote == sidecarMailSearchRemoteNotice && !by.own && by.memberId != "" {
			state.notice = &SidecarMailSearchNotice{
				Number: search.number, Device: sidecarMailLine(by.name), Member: sidecarMailLine(by.member), Inbox: search.namedGroup,
				Task: search.noticeTask.snapshot(),
			}
			state.notice.CanAllow = state.notice.Device != "" && state.notice.Member != "" && state.notice.Inbox != ""
		}
	}
	if page.fallback == "offline" || page.fallback == "unreachable" {
		state.indexerOffline = true
		if state.remoteBy != "" {
			state.offlineName = state.remoteBy
		}
	}
	state.errorId = page.code
}

func (self *SidecarMailSearchViewController) workOutMatches(state *sidecarMailSearchState, hits []*sidecarDeskHit) {
	matches := make([]*SidecarMailMatch, 0, len(hits))
	for _, hit := range hits {
		matches = append(matches, self.matchOf(hit, state.scope))
	}
	state.grouped = self.settings.MediumCount <= len(matches) && len(matches) < self.settings.LargeCount && state.scope.address == "" && state.scope.category == ""
	if state.grouped {
		order := map[string]int{}
		for _, match := range matches {
			if _, ok := order[match.InboxName]; !ok {
				order[match.InboxName] = len(order)
			}
		}
		slices.SortStableFunc(matches, func(a *SidecarMailMatch, b *SidecarMailMatch) int {
			return order[a.InboxName] - order[b.InboxName]
		})
	}
	state.matches = self.matchKeeper.keep(&state.matches, matches, len(matches))
}

func (self *SidecarMailSearchViewController) matchOf(hit *sidecarDeskHit, scope sidecarMailSearchScope) *SidecarMailMatch {
	sender := sidecarDeskSenderOf(hit.from)
	match := &SidecarMailMatch{
		Key: hit.repoId + " " + hit.messageId, MessageId: hit.messageId, SenderName: sender.name, SenderAddress: sender.address,
		SenderInitial: sender.initial, SenderColor: sender.color, Subject: sidecarMailLine(hit.title), Snippet: sidecarMailLine(hit.snippet),
		TimeMillis: hit.timeMillis, Correction: sidecarMailLine(hit.correction), By: sidecarMailLine(hit.by),
	}
	switch hit.state {
	case "verified", "confirmed", "possible", "near":
		match.State = hit.state
	}
	if scope.address == "" {
		if landing, ok := self.landings.at[match.Key]; ok {
			match.InboxName = self.book.inboxName(landing.address)
		} else {
			for _, group := range self.groups() {
				if group.repoId == hit.repoId {
					match.InboxName = self.book.inboxName(group.address)
				}
			}
		}
	}
	return match
}

func (self *SidecarMailSearchViewController) GetSnapshot() *SidecarMailSearchSnapshot {
	return self.GetSnapshotSince(0)
}

// The search as it is now, its lists as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailSearchViewController) GetSnapshotSince(version int64) *SidecarMailSearchSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailSearchSnapshot{
		Version:            nowVersion,
		Read:               now.read.snapshot(),
		Text:               now.text,
		Address:            now.scope.address,
		GroupRepoId:        now.scope.repoId,
		Category:           now.scope.category,
		ScopeName:          now.scopeName,
		Time:               now.time,
		Scopes:             NewSidecarMailSearchScopeList(),
		Categories:         NewSidecarMailSearchScopeList(),
		Matches:            NewSidecarMailMatchList(),
		Grouped:            now.grouped,
		Searching:          now.searching,
		Done:               now.done,
		CanLoadMore:        now.canLoadMore,
		Older:              now.older,
		CanSearchOlder:     now.canSearchOlder,
		Limited:            now.limited,
		GroupUnavailable:   now.groupUnavailable,
		Waiting:            now.waiting,
		Download:           now.download,
		Remote:             now.remote,
		RemoteBy:           now.remoteBy,
		IndexerOffline:     now.indexerOffline,
		IndexerOfflineName: now.offlineName,
		UnmatchedBy:        NewStringList(),
		Notice:             now.notice,
		ErrorId:            now.errorId,
	}
	for _, category := range now.categories {
		snapshot.Categories.Add(category)
	}
	for _, name := range now.unmatchedBy {
		snapshot.UnmatchedBy.Add(name)
	}
	var heldScopes *sidecarWindow[SidecarMailSearchScope]
	var heldMatches *sidecarWindow[SidecarMailMatch]
	if held != nil {
		heldScopes = &held.scopes
		heldMatches = &held.matches
	}
	snapshot.ScopeList = sidecarListWindowOf(&now.scopes, heldScopes, snapshot.Scopes.Add)
	snapshot.List = sidecarListWindowOf(&now.matches, heldMatches, snapshot.Matches.Add)
	return snapshot
}
