//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agents_feed_view_controller.go -- what the member's agents do and say (DESIGN-UI.md's T5), and the message
// to them, with its mentions (T6).
//
//   - The agents across the top, the active ones, and on request the offline and retired ones after them.
//   - The feed, newest first: each new state, each summary, each agent another one started, and the threads the person
//     sees. What was heard while the screen shows stays, though a later read of the agents has only their newest state.
//   - The message goes to every agent unless it mentions some, then to each of those, in a thread of its own. It is sent
//     once. The words are kept where they reached no one, and let go of otherwise, so sending again repeats nothing.
//
// Every text of an agent is its own words, with who stands behind them beside it: none is the app's to say. What agents
// ask to be approved is SidecarAgentApprovalsViewController's, whole, at the head of the feed.

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
)

// The tunables of the agents' feed.
type sidecarAgentsFeedSettings struct {
	// The most items held, the newest. A thousand is weeks of a member's agents; the threads of one are on its page.
	ItemCount int
	// The most states and summaries of one agent kept from what was heard, the newest.
	HeardCount int
	// The most messages of one thread held: the first and the newest. The row shows ReplyCount of them, the open one all.
	MessageCount int
	ReplyCount   int
	// How far apart the person's messages with the same words to several agents may be, to show as the one that was sent.
	TogetherInterval time.Duration
	// The most text of an item and of a reply in a row, in bytes: a screen of words. The open item has the whole.
	TextByteCount int
	// The most a message holds, the core's SkillSettings.BodyByteCount.
	MessageByteCount int
	// The most agents offered for a mention. Typing more of the name narrows them.
	MentionCount int
	// How long after the updates ended they are begun again.
	FollowRetryInterval time.Duration
	List                *sidecarListSettings
	View                *sidecarViewSettings
}

func defaultSidecarAgentsFeedSettings() *sidecarAgentsFeedSettings {
	return &sidecarAgentsFeedSettings{
		ItemCount:           1000,
		HeardCount:          20,
		MessageCount:        200,
		ReplyCount:          2,
		TogetherInterval:    60 * time.Second,
		TextByteCount:       2000,
		MessageByteCount:    32 * 1024,
		MentionCount:        50,
		FollowRetryInterval: 15 * time.Second,
		List:                defaultSidecarListSettings(),
		View:                defaultSidecarViewSettings(),
	}
}

// What came of the last message (SidecarAgentsFeedSnapshot.SendOutcome). Keep these untyped so gomobile exports them on
// every app platform.
const (
	SidecarFeedSendNone = ""
	// it did not reach SendNames, "" among them for every agent
	SidecarFeedSendFailed = "failed"
	// the answer was lost: whether it reached SendNames is not known, and the feed shows it if it did
	SidecarFeedSendUnsure = "unsure"
)

// One agent of the strip, or of those a mention may mean. Immutable.
type SidecarFeedAgent struct {
	// its name, which the member's agents have once
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// where it runs, by the name of the device or client
	HostName string `json:"host_name"`
	Harness  string `json:"harness"`
	Model    string `json:"model"`
	// the model as every screen names it, "" where Model is
	ModelName string `json:"model_name"`
	// a SidecarAgentState* value
	State    string `json:"state"`
	Activity string `json:"activity"`
	Task     string `json:"task"`
	// the run its state is of, "" for none
	RunId   string `json:"run_id"`
	Active  bool   `json:"active"`
	Retired bool   `json:"retired"`
	// it was stopped: a message starts no turn of it, and it reads what waits at its next prompt. Shown in place of its
	// state
	Stopped bool `json:"stopped"`
	// End agent may be offered: it works on this device. Never on the person's own, a retired one or another device's
	CanEnd bool `json:"can_end"`
	// its words are of a writer this device trusts
	Trusted         bool  `json:"trusted"`
	UpdatedAtMillis int64 `json:"updated_at_millis"`
}

func (self *SidecarFeedAgent) rowKey() string {
	return self.Key
}

func (self *SidecarFeedAgent) rowVersion() *int64 {
	return &self.Version
}

type SidecarFeedAgentList struct {
	exportedList[*SidecarFeedAgent]
}

func NewSidecarFeedAgentList() *SidecarFeedAgentList {
	return &SidecarFeedAgentList{
		exportedList: *newExportedList[*SidecarFeedAgent](),
	}
}

// One reply of a thread. Immutable.
type SidecarFeedReply struct {
	Key string `json:"key"`
	// the agent that wrote it, "" for the person
	AgentName string `json:"agent_name"`
	Person    bool   `json:"person"`
	// a SidecarAgentTrust* value, and whether the sender is who it says
	Trust    string `json:"trust"`
	Verified bool   `json:"verified"`
	// "" when it is withheld
	Text     string `json:"text"`
	TextCut  bool   `json:"text_cut"`
	Withheld bool   `json:"withheld"`
	AtMillis int64  `json:"at_millis"`
}

type SidecarFeedReplyList struct {
	exportedList[*SidecarFeedReply]
}

func NewSidecarFeedReplyList() *SidecarFeedReplyList {
	return &SidecarFeedReplyList{
		exportedList: *newExportedList[*SidecarFeedReply](),
	}
}

// One item of the feed. Immutable.
type SidecarFeedRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarFeedKind* value
	Kind     string `json:"kind"`
	AtMillis int64  `json:"at_millis"`
	// whose it is, "" for the person's own thread, and where that agent runs, "" when it is not known
	AgentName string `json:"agent_name"`
	HostName  string `json:"host_name"`
	// a status's SidecarAgentState* value
	State string `json:"state"`
	// what it does, its summary, its task, or the thread's first message
	Text string `json:"text"`
	// there is more of the text or the replies: OpenItem has the whole
	TextCut bool `json:"text_cut"`
	// the agent that started a launched one
	ParentName string `json:"parent_name"`

	// of a thread: the person began it, a SidecarAgentTrust* value, and whether the sender is who it says
	Person   bool   `json:"person"`
	Trust    string `json:"trust"`
	Verified bool   `json:"verified"`
	// the agents it went to, none for every agent
	ToNames  *StringList `json:"to_names"`
	Withheld bool        `json:"withheld"`
	Closed   bool        `json:"closed"`
	// the newest replies, and how many there are
	Replies    *SidecarFeedReplyList `json:"replies"`
	ReplyCount int64                 `json:"reply_count"`
}

func (self *SidecarFeedRow) rowKey() string {
	return self.Key
}

func (self *SidecarFeedRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarFeedRowList struct {
	exportedList[*SidecarFeedRow]
}

func NewSidecarFeedRowList() *SidecarFeedRowList {
	return &SidecarFeedRowList{
		exportedList: *newExportedList[*SidecarFeedRow](),
	}
}

// Where some of the items are from, for the filter.
type SidecarFeedHost struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type SidecarFeedHostList struct {
	exportedList[*SidecarFeedHost]
}

func NewSidecarFeedHostList() *SidecarFeedHostList {
	return &SidecarFeedHostList{
		exportedList: *newExportedList[*SidecarFeedHost](),
	}
}

// Whom the message goes to as it is written, said beside the field.
type SidecarFeedRecipients struct {
	// a SidecarFeedTo* value
	Kind string `json:"kind"`
	// the agents it goes to, or those the mentions that stop it name
	Names *StringList `json:"names"`
}

// What the feed draws.
type SidecarAgentsFeedSnapshot struct {
	Version int64 `json:"version"`
	// the agents of the strip
	AgentsRead *SidecarReadState     `json:"agents_read"`
	AgentList  *SidecarListWindow    `json:"agent_list"`
	Agents     *SidecarFeedAgentList `json:"agents"`
	// how many sessions are active, however many agents each has, and how many agents there are that the read did not name
	ActiveCount   int64 `json:"active_count"`
	UnlistedCount int64 `json:"unlisted_count"`
	// the offline and the retired ones are shown too, and whether the retired ones could not be read
	ShowAll       bool `json:"show_all"`
	RetiredFailed bool `json:"retired_failed"`

	// the items, narrowed by the words and the host, newest first
	Read *SidecarReadState   `json:"read"`
	List *SidecarListWindow  `json:"list"`
	Rows *SidecarFeedRowList `json:"rows"`
	// before the words and the host narrow them
	ItemCount int64 `json:"item_count"`
	// where the agents run, and the one chosen, "" for all
	Hosts    *SidecarFeedHostList `json:"hosts"`
	HostName string               `json:"host_name"`
	Query    string               `json:"query"`
	// what changes is not heard now: it is tried again, and a read shows it
	LiveEnded bool `json:"live_ended"`

	// the item that is open, whole, nil for none
	Open *SidecarFeedRow `json:"open"`

	// what the composer holds. Its field takes it when it opens and when DraftVersion rises, and is ahead of it otherwise.
	// DraftCursor is where the cursor goes then, in UTF-16 units
	Draft        string `json:"draft"`
	DraftVersion int64  `json:"draft_version"`
	DraftCursor  int    `json:"draft_cursor"`
	// how many bytes too many it has
	DraftOverByteCount int64                  `json:"draft_over_byte_count"`
	Recipients         *SidecarFeedRecipients `json:"recipients"`
	CanSend            bool                   `json:"can_send"`
	Sending            bool                   `json:"sending"`

	// a mention is being typed: those it may mean, how many there are, and whether every agent is one
	Mentioning   bool                  `json:"mentioning"`
	Mentions     *SidecarFeedAgentList `json:"mentions"`
	MentionCount int64                 `json:"mention_count"`
	MentionAll   bool                  `json:"mention_all"`

	// a SidecarFeedSend* value, whom it is about, none for every agent, and whether it reached others
	SendOutcome string      `json:"send_outcome"`
	SendNames   *StringList `json:"send_names"`
	SendReached bool        `json:"send_reached"`
}

// A new snapshot can be read. Several changes are one call.
type SidecarAgentsFeedListener interface {
	AgentsFeedChanged()
}

// The answer to a message was lost.
var errSidecarFeedSendUnsure = errors.New("whether the message arrived is not known")

// What the feed is read from and sent to. Each call may take as long as its ctx lets it.
type sidecarAgentsFeedSource interface {
	// tells of each new message and of each change of the agents until ctx ends, or the updates do. began is called once
	// they are told
	follow(ctx context.Context, began func(), heard func(message sidecarFeedMessage), changed func()) error
	// those not retired
	agents(ctx context.Context) (*sidecarFeedAgents, error)
	retired(ctx context.Context) ([]sidecarFeedAgent, error)
	// the threads the person sees
	threads(ctx context.Context) ([]sidecarFeedThread, error)
	// a message in a thread of its own, toName "" for every agent. errSidecarFeedSendUnsure when it may have arrived
	send(ctx context.Context, toName string, body string) error
}

type sidecarAgentsFeedState struct {
	agentsRead    sidecarRead
	agentList     sidecarWindow[SidecarFeedAgent]
	agentListRead sidecarRead
	activeCount   int64
	unlistedCount int64
	showAll       bool
	retiredRead   sidecarRead

	read      sidecarRead
	list      sidecarWindow[SidecarFeedRow]
	listRead  sidecarRead
	itemCount int64
	hosts     *SidecarFeedHostList
	hostName  string
	query     string
	liveEnded bool

	openKey string
	open    *SidecarFeedRow

	draftVersion   int64
	draftCursor    int
	hasDraft       bool
	draftOver      int64
	recipientsKind string
	recipientNames []string
	sending        bool
	mentioning     bool
	mentions       []sidecarFeedAgent
	mentionCount   int64
	mentionAll     bool

	sendOutcome string
	sendNames   []string
	sendReached bool
}

// The agents of the strip, read from memory: the last one is shown first.
type sidecarFeedAgentPages struct {
	strip atomic.Pointer[[]sidecarFeedAgent]
}

func (self *sidecarFeedAgentPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarFeedAgent]) (*sidecarPage[SidecarFeedAgent], error) {
	page := &sidecarPage[SidecarFeedAgent]{}
	strip := self.strip.Load()
	if strip == nil {
		return page, nil
	}
	index, held := 0, false
	if from := request.from; from != nil {
		index, held = slices.BinarySearchFunc(*strip, sidecarFeedAgent{name: from.Key, state: from.State, retired: from.Retired}, compareSidecarFeedAgents)
	}
	page.totalCount = len(*strip)
	first, end, more := sidecarFeedSpan(len(*strip), index, held, request)
	for i := first; i < end; i += 1 {
		page.rows = append(page.rows, sidecarFeedAgentOf(&(*strip)[i]))
	}
	page.more = more
	return page, nil
}

// As compareSidecarFeedAgents.
func compareSidecarFeedAgentRows(a *SidecarFeedAgent, b *SidecarFeedAgent) int {
	return cmp.Or(
		cmp.Compare(sidecarFeedRank(b.State, b.Retired), sidecarFeedRank(a.State, a.Retired)),
		cmp.Compare(b.Key, a.Key),
	)
}

func sidecarFeedAgentOf(agent *sidecarFeedAgent) *SidecarFeedAgent {
	return &SidecarFeedAgent{
		Key:             agent.name,
		HostName:        agent.hostName,
		Harness:         agent.harness,
		Model:           agent.model,
		ModelName:       sidecarModelShownName(nil, agent.model),
		State:           agent.state,
		Activity:        agent.activity,
		Task:            agent.task,
		RunId:           agent.runId,
		Active:          agent.active(),
		Retired:         agent.retired,
		Stopped:         agent.stopped,
		CanEnd:          agent.here,
		Trusted:         agent.trusted,
		UpdatedAtMillis: agent.updatedMillis,
	}
}

// The feed's items as they are shown. It is never written once made.
type sidecarFeedShown struct {
	// the older one first
	items         []*sidecarFeedItem
	textByteCount int
}

type sidecarFeedPages struct {
	shown atomic.Pointer[sidecarFeedShown]
}

func (self *sidecarFeedPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarFeedRow]) (*sidecarPage[SidecarFeedRow], error) {
	shown := self.shown.Load()
	if shown == nil {
		return &sidecarPage[SidecarFeedRow]{}, nil
	}
	index, held := 0, false
	if from := request.from; from != nil {
		index, held = slices.BinarySearchFunc(shown.items, &sidecarFeedItem{key: from.Key, atMillis: from.AtMillis}, compareSidecarFeedItems)
	}
	first, end, more := sidecarFeedSpan(len(shown.items), index, held, request)
	page := &sidecarPage[SidecarFeedRow]{more: more, totalCount: len(shown.items)}
	for _, item := range shown.items[first:end] {
		page.rows = append(page.rows, item.row(shown.textByteCount, false))
	}
	return page, nil
}

// By time and then by key, as the items are.
func compareSidecarFeedRows(a *SidecarFeedRow, b *SidecarFeedRow) int {
	return cmp.Or(cmp.Compare(a.AtMillis, b.AtMillis), cmp.Compare(a.Key, b.Key))
}

// The item as a row, its texts whole or no longer than textByteCount.
func (self *sidecarFeedItem) row(textByteCount int, isWhole bool) *SidecarFeedRow {
	cut := func(text string) (string, bool) {
		if isWhole {
			return text, false
		}
		return sidecarFeedCut(text, textByteCount)
	}
	row := &SidecarFeedRow{
		Key:        self.key,
		Kind:       self.kind,
		AtMillis:   self.atMillis,
		AgentName:  self.agentName,
		HostName:   self.hostName,
		State:      self.state,
		ParentName: self.parentName,
		Person:     self.person,
		Trust:      self.trust,
		Verified:   self.verified,
		ToNames:    NewStringList(),
		Withheld:   self.withheld,
		Closed:     self.closed,
		Replies:    NewSidecarFeedReplyList(),
		ReplyCount: int64(self.repliesCount),
	}
	row.Text, row.TextCut = cut(self.text)
	row.ToNames.addAll(self.toNames...)
	for _, message := range self.replies {
		reply := &SidecarFeedReply{
			Key:       message.id,
			AgentName: message.fromName,
			Person:    message.person,
			Trust:     message.trust,
			Verified:  message.verified,
			Withheld:  message.withheld,
			AtMillis:  message.createdMillis,
		}
		reply.Text, reply.TextCut = cut(message.body)
		row.Replies.Add(reply)
	}
	return row
}

// The feed's controller. Safe for concurrent use.
type SidecarAgentsFeedViewController struct {
	*sidecarView[sidecarAgentsFeedState]
	source     sidecarAgentsFeedSource
	settings   *sidecarAgentsFeedSettings
	agentPages *sidecarFeedAgentPages
	pages      *sidecarFeedPages

	// what the composer holds, and where its cursor is in bytes. Only what it means is in the state
	draftLock   sync.Mutex
	draft       string
	draftCursor int

	// the rest is the view's goroutine's
	isStarted    bool
	news         sidecarViewPace
	agentReads   sidecarReader[sidecarAgentsFeedState, *sidecarFeedAgents]
	retiredReads sidecarReader[sidecarAgentsFeedState, []sidecarFeedAgent]
	threadReads  sidecarReader[sidecarAgentsFeedState, []sidecarFeedThread]
	agentList    *sidecarList[sidecarAgentsFeedState, SidecarFeedAgent]
	list         *sidecarList[sidecarAgentsFeedState, SidecarFeedRow]
	sends        sidecarViewSends

	held     *sidecarFeedAgents
	heldGone []sidecarFeedAgent
	// what each agent was heard to do, by its name
	heard   map[string]*sidecarFeedHeardAgent
	threads map[string]*sidecarFeedThread
	// the items are made anew once the actions that wait have run
	isShowing bool
	itemsNow  []*sidecarFeedItem
	// the time of the newest item the full feed let go of, 0 for none
	droppedMillis int64
}

// What one agent was heard to do, in the order it was heard, and its last state and activity.
type sidecarFeedHeardAgent struct {
	state    string
	activity string
	items    []*sidecarFeedItem
}

func newSidecarAgentsFeedViewController(
	ownerCtx context.Context,
	source sidecarAgentsFeedSource,
	member sidecarViewMember,
	settings *sidecarAgentsFeedSettings,
) *SidecarAgentsFeedViewController {
	self := &SidecarAgentsFeedViewController{
		source:     source,
		settings:   settings,
		agentPages: &sidecarFeedAgentPages{},
		pages:      &sidecarFeedPages{},
		heard:      map[string]*sidecarFeedHeardAgent{},
		threads:    map[string]*sidecarFeedThread{},
	}
	opening := sidecarAgentsFeedState{hosts: NewSidecarFeedHostList(), recipientsKind: SidecarFeedToAll}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, opening, sidecarViewHooks[sidecarAgentsFeedState]{
		member: member,
		left: func(state *sidecarAgentsFeedState) {
			state.agentsRead = sidecarRead{hidden: SidecarReadNotAllowed}
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
			self.holdDraft("", 0)
		},
		start: self.start,
		stop: func() {
			if !self.isStarted {
				return
			}
			self.isStarted = false
			self.agentReads.drop()
			self.retiredReads.drop()
			self.threadReads.drop()
		},
	})
	self.agentReads = sidecarReader[sidecarAgentsFeedState, *sidecarFeedAgents]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentsFeedState) *sidecarRead { return &state.agentsRead },
		read:   source.agents,
		set:    self.agentsCame,
		done: func(err error) {
			if self.current().agentsRead.hidden != "" {
				self.held = nil
			}
			self.showStrip(false)
			self.showSoon()
		},
	}
	self.retiredReads = sidecarReader[sidecarAgentsFeedState, []sidecarFeedAgent]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentsFeedState) *sidecarRead { return &state.retiredRead },
		read:   source.retired,
		set: func(state *sidecarAgentsFeedState, retired []sidecarFeedAgent) bool {
			self.heldGone = retired
			return len(retired) == 0
		},
		done: func(err error) { self.showStrip(false) },
	}
	self.threadReads = sidecarReader[sidecarAgentsFeedState, []sidecarFeedThread]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentsFeedState) *sidecarRead { return &state.read },
		read:   source.threads,
		set:    self.threadsCame,
		done: func(err error) {
			if self.current().read.hidden != "" {
				clear(self.threads)
			}
			self.showSoon()
		},
	}
	self.agentList = newSidecarList(self.sidecarView, sidecarListConfig[sidecarAgentsFeedState, SidecarFeedAgent]{
		source:      self.agentPages,
		settings:    settings.List,
		windowOf:    func(state *sidecarAgentsFeedState) *sidecarWindow[SidecarFeedAgent] { return &state.agentList },
		readOf:      func(state *sidecarAgentsFeedState) *sidecarRead { return &state.agentListRead },
		compare:     compareSidecarFeedAgentRows,
		newestFirst: true,
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarAgentsFeedState, SidecarFeedRow]{
		source:      self.pages,
		settings:    settings.List,
		windowOf:    func(state *sidecarAgentsFeedState) *sidecarWindow[SidecarFeedRow] { return &state.list },
		readOf:      func(state *sidecarAgentsFeedState) *sidecarRead { return &state.listRead },
		compare:     compareSidecarFeedRows,
		newestFirst: true,
	})
	return self
}

// Adds a listener for a changed snapshot.
func (self *SidecarAgentsFeedViewController) AddListener(listener SidecarAgentsFeedListener) Sub {
	return self.listen(listener.AgentsFeedChanged)
}

// The screen now, whole.
func (self *SidecarAgentsFeedViewController) GetSnapshot() *SidecarAgentsFeedSnapshot {
	return self.GetSnapshotSince(0)
}

// The screen now, its lists as what changed since the snapshot of version.
func (self *SidecarAgentsFeedViewController) GetSnapshotSince(version int64) *SidecarAgentsFeedSnapshot {
	now, nowVersion, held := self.since(version)
	draft, _ := self.heldDraft()
	snapshot := &SidecarAgentsFeedSnapshot{
		Version:            nowVersion,
		AgentsRead:         now.agentsRead.snapshot(),
		Agents:             NewSidecarFeedAgentList(),
		ActiveCount:        now.activeCount,
		UnlistedCount:      now.unlistedCount,
		ShowAll:            now.showAll,
		RetiredFailed:      now.retiredRead.failed,
		Read:               now.read.snapshot(),
		Rows:               NewSidecarFeedRowList(),
		ItemCount:          now.itemCount,
		Hosts:              now.hosts,
		HostName:           now.hostName,
		Query:              now.query,
		LiveEnded:          now.liveEnded,
		Open:               now.open,
		Draft:              draft,
		DraftVersion:       now.draftVersion,
		DraftCursor:        now.draftCursor,
		DraftOverByteCount: now.draftOver,
		Recipients:         &SidecarFeedRecipients{Kind: now.recipientsKind, Names: NewStringList()},
		CanSend:            now.canSend(),
		Sending:            now.sending,
		Mentioning:         now.mentioning,
		Mentions:           NewSidecarFeedAgentList(),
		MentionCount:       now.mentionCount,
		MentionAll:         now.mentionAll,
		SendOutcome:        now.sendOutcome,
		SendNames:          NewStringList(),
		SendReached:        now.sendReached,
	}
	snapshot.Recipients.Names.addAll(now.recipientNames...)
	snapshot.SendNames.addAll(now.sendNames...)
	for i := range now.mentions {
		snapshot.Mentions.Add(sidecarFeedAgentOf(&now.mentions[i]))
	}
	if now.agentsRead.answered && !now.agentListRead.answered {
		// the agents were read, and their first page is on its way
		snapshot.AgentsRead.State = SidecarReadLoading
	}
	if now.read.answered && !now.listRead.answered {
		snapshot.Read.State = SidecarReadLoading
	}
	var heldAgents *sidecarWindow[SidecarFeedAgent]
	var heldRows *sidecarWindow[SidecarFeedRow]
	if held != nil {
		heldAgents, heldRows = &held.agentList, &held.list
	}
	snapshot.AgentList = sidecarListWindowOf(&now.agentList, heldAgents, snapshot.Agents.Add)
	snapshot.List = sidecarListWindowOf(&now.list, heldRows, snapshot.Rows.Add)
	return snapshot
}

func (self *sidecarAgentsFeedState) canSend() bool {
	return self.hasDraft && self.draftOver == 0 && !self.sending && !self.agentsRead.offline &&
		(self.recipientsKind == SidecarFeedToAll || self.recipientsKind == SidecarFeedToNamed)
}

// Reads everything again, for the person's Retry or pull.
func (self *SidecarAgentsFeedViewController) Retry() {
	self.do(func() {
		self.agentReads.ask(true)
		self.threadReads.ask(true)
		if self.current().showAll {
			self.retiredReads.ask(true)
		}
	})
}

func (self *SidecarAgentsFeedViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarAgentsFeedViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the feed is scrolled to its start.
func (self *SidecarAgentsFeedViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}

// The next agents of the strip, as its end comes near.
func (self *SidecarAgentsFeedViewController) LoadMoreAgents() {
	self.do(self.agentList.loadOlder)
}

// The agents before those shown, as the strip's start comes near.
func (self *SidecarAgentsFeedViewController) LoadPreviousAgents() {
	self.do(self.agentList.loadNewer)
}

// Whether the strip is scrolled to its start.
func (self *SidecarAgentsFeedViewController) SetAgentsAtStart(atStart bool) {
	self.do(func() { self.agentList.setAtNewest(atStart) })
}

// Shows the offline and the retired agents too, or the active ones alone.
func (self *SidecarAgentsFeedViewController) SetShowAll(showAll bool) {
	self.do(func() {
		if self.current().showAll == showAll {
			return
		}
		self.change(func(state *sidecarAgentsFeedState) {
			state.showAll = showAll
			state.retiredRead = sidecarRead{}
		})
		self.heldGone = nil
		if showAll {
			self.retiredReads.ask(true)
		} else {
			self.retiredReads.drop()
		}
		self.showStrip(true)
	})
}

// Lists what is of the agents of one host alone, "" for all.
func (self *SidecarAgentsFeedViewController) SetHost(hostName string) {
	self.do(func() {
		if self.current().hostName == hostName {
			return
		}
		self.change(func(state *sidecarAgentsFeedState) { state.hostName = hostName })
		self.showItems(true)
	})
}

// Lists the items with these words alone, by agent or by what was said.
func (self *SidecarAgentsFeedViewController) SetQuery(query string) {
	self.do(func() {
		if self.current().query == query {
			return
		}
		self.change(func(state *sidecarAgentsFeedState) { state.query = query })
		self.showItems(true)
	})
}

// Opens the item of key, whole.
func (self *SidecarAgentsFeedViewController) OpenItem(key string) {
	self.do(func() {
		self.change(func(state *sidecarAgentsFeedState) { state.openKey = key })
		self.showOpen()
	})
}

func (self *SidecarAgentsFeedViewController) CloseItem() {
	self.OpenItem("")
}

// The words and the cursor of the composer, in UTF-16 units, as they are typed.
func (self *SidecarAgentsFeedViewController) SetDraft(text string, cursor int) {
	self.do(func() {
		if !self.checkMember() {
			return
		}
		self.holdDraft(text, sidecarFeedByteAt(text, cursor))
		self.change(self.meanDraft)
	})
}

// Puts the mention of an agent, "" for every agent, in place of the one being typed.
func (self *SidecarAgentsFeedViewController) ChooseMention(name string) {
	self.do(func() {
		draft, cursor := self.heldDraft()
		typed := sidecarFeedMentionOf(draft, cursor)
		if name == "" {
			name = sidecarFeedMentionAll
		} else if agent := self.held.agent(name); agent == nil || agent.state == SidecarAgentStateOffline {
			return
		}
		if typed == nil {
			return
		}
		mention := "@" + name + " "
		self.putDraft(draft[:typed.start]+mention+strings.TrimLeft(draft[typed.end:], " "), typed.start+len(mention))
	})
}

// Addresses the message to an agent, before what is written.
func (self *SidecarAgentsFeedViewController) MessageAgent(name string) {
	self.do(func() {
		mention := "@" + name + " "
		draft, _ := self.heldDraft()
		if name == "" || strings.HasPrefix(draft, mention) {
			return
		}
		draft = mention + strings.TrimLeft(draft, " ")
		self.putDraft(draft, len(draft))
	})
}

// Sends the message once: to every agent, or to each that it mentions.
func (self *SidecarAgentsFeedViewController) Send() {
	self.do(func() {
		if !self.current().canSend() {
			return
		}
		draft, _ := self.heldDraft()
		body := strings.TrimSpace(draft)
		names := self.current().recipientNames
		if self.current().recipientsKind == SidecarFeedToAll {
			names = []string{""}
		}
		self.change(func(state *sidecarAgentsFeedState) {
			state.sending = true
			state.sendOutcome, state.sendNames, state.sendReached = SidecarFeedSendNone, nil, false
			state.mentioning, state.mentions, state.mentionCount, state.mentionAll = false, nil, 0, false
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) ([]error, error) {
			errs := []error{}
			for _, name := range names {
				if !self.checkMember() {
					errs = append(errs, errSidecarViewLeft)
					continue
				}
				errs = append(errs, self.source.send(ctx, name, body))
			}
			return errs, nil
		}, func(errs []error, err error) {
			self.sent(draft, names, errs, err)
		})
	})
}

func (self *SidecarAgentsFeedViewController) DismissSendOutcome() {
	self.do(func() {
		self.change(func(state *sidecarAgentsFeedState) {
			state.sendOutcome, state.sendNames, state.sendReached = SidecarFeedSendNone, nil, false
		})
	})
}

func (self *SidecarAgentsFeedViewController) sent(draft string, names []string, errs []error, err error) {
	failed, unsure := []string{}, []string{}
	for i, name := range names {
		switch {
		case len(errs) <= i:
			// the write ended in the middle of it
			unsure = append(unsure, name)
		case errors.Is(errs[i], errSidecarFeedSendUnsure):
			unsure = append(unsure, name)
		case errs[i] != nil:
			failed = append(failed, name)
		}
	}
	if errors.Is(err, errSidecarViewLeft) {
		failed, unsure = names, nil
	}
	reachedNone := len(failed) == len(names)
	self.change(func(state *sidecarAgentsFeedState) {
		state.sending = false
		state.sendReached = len(failed)+len(unsure) < len(names)
		switch {
		case 0 < len(failed):
			state.sendOutcome, state.sendNames = SidecarFeedSendFailed, failed
		case 0 < len(unsure):
			state.sendOutcome, state.sendNames = SidecarFeedSendUnsure, unsure
		}
		state.sendNames = slices.DeleteFunc(state.sendNames, func(name string) bool { return name == "" })
	})
	if held, _ := self.heldDraft(); held == draft && !reachedNone {
		// kept only where they reached no one, so that a second Send repeats no message
		self.putDraft("", 0)
	} else {
		self.change(self.meanDraft)
	}
	if self.isStarted {
		self.threadReads.ask(false)
	}
}

func (self *SidecarAgentsFeedViewController) heldDraft() (text string, cursor int) {
	self.draftLock.Lock()
	defer self.draftLock.Unlock()
	return self.draft, self.draftCursor
}

func (self *SidecarAgentsFeedViewController) holdDraft(text string, cursor int) {
	self.draftLock.Lock()
	defer self.draftLock.Unlock()
	self.draft, self.draftCursor = text, cursor
}

// Changes the draft from here: the field takes it.
func (self *SidecarAgentsFeedViewController) putDraft(text string, cursor int) {
	self.holdDraft(text, cursor)
	self.change(func(state *sidecarAgentsFeedState) {
		state.draftVersion += 1
		state.draftCursor = len(utf16.Encode([]rune(text[:cursor])))
		self.meanDraft(state)
	})
}

// What the draft means among the agents now.
func (self *SidecarAgentsFeedViewController) meanDraft(state *sidecarAgentsFeedState) {
	text, cursor := self.heldDraft()
	trimmed := strings.TrimSpace(text)
	state.hasDraft = trimmed != ""
	state.draftOver = int64(max(0, len(trimmed)-self.settings.MessageByteCount))
	state.recipientsKind, state.recipientNames = sidecarFeedRecipientsOf(text, self.held)
	state.mentioning, state.mentions, state.mentionCount, state.mentionAll = false, nil, 0, false
	if typed := sidecarFeedMentionOf(text, cursor); typed != nil && !state.sending {
		matches := sidecarFeedMentionMatches(self.held, typed.prefix)
		state.mentioning = true
		state.mentionCount = int64(len(matches))
		state.mentions = matches[:min(len(matches), self.settings.MentionCount)]
		state.mentionAll = strings.HasPrefix(sidecarFeedMentionAll, typed.prefix)
	}
}

// Where cursor, in UTF-16 units, is in text in bytes.
func sidecarFeedByteAt(text string, cursor int) int {
	for i, r := range text {
		if cursor <= 0 {
			return i
		}
		cursor -= max(1, utf16.RuneLen(r))
	}
	return len(text)
}

func (self *SidecarAgentsFeedViewController) start() {
	self.isStarted = true
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	told := func(action func()) {
		self.do(func() {
			if ctx.Err() == nil && self.checkMember() {
				action()
			}
		})
	}
	go func() {
		for ctx.Err() == nil {
			begun := newSidecarViewStart(ctx)
			err := self.source.follow(ctx, func() {
				told(func() {
					if self.current().liveEnded {
						// what happened meanwhile was not heard
						self.agentReads.ask(false)
						self.threadReads.ask(false)
					}
					self.setLiveEnded(false)
				})
			}, func(message sidecarFeedMessage) {
				told(func() { self.heardMessage(message) })
			}, func() {
				told(func() {
					sidecarViewPaced(self.sidecarView, &self.news, func() {
						if !self.isStarted {
							return
						}
						self.agentReads.ask(false)
						if self.current().showAll {
							self.retiredReads.ask(false)
						}
						if self.hasUnreadSender() {
							// what verifies a sender may be there now
							self.threadReads.ask(false)
						}
					})
				})
			})
			if begun.note(err); begun.again(ctx) {
				// the device still starts, so nothing was live yet
				continue
			}
			told(func() { self.setLiveEnded(true) })
			if sidecarViewWait(ctx, self.settings.FollowRetryInterval) != nil {
				return
			}
		}
	}()
	self.agentReads.ask(false)
	self.threadReads.ask(false)
	if self.current().showAll {
		self.retiredReads.ask(false)
	}
}

func (self *SidecarAgentsFeedViewController) setLiveEnded(liveEnded bool) {
	if self.current().liveEnded != liveEnded {
		self.change(func(state *sidecarAgentsFeedState) { state.liveEnded = liveEnded })
	}
}

// The agents that are, set in the state as it changes.
func (self *SidecarAgentsFeedViewController) agentsCame(state *sidecarAgentsFeedState, agents *sidecarFeedAgents) bool {
	self.held = agents
	sessions := agents.sessions()
	active := map[string]bool{}
	empty := true
	for i := range agents.agents {
		agent := &agents.agents[i]
		self.hear(agent)
		if !agent.active() {
			continue
		}
		empty = false
		if !agent.subagent {
			active[sessions[i]] = true
		}
	}
	state.activeCount = int64(len(active))
	state.unlistedCount = int64(agents.unlistedCount)
	// whom the message goes to may have changed with them
	self.meanDraft(state)
	return empty
}

// What a read says happened to an agent, beside what was heard before.
func (self *SidecarAgentsFeedViewController) hear(agent *sidecarFeedAgent) {
	items := sidecarFeedHeard(agent, self.held.personName)
	if len(items) == 0 {
		return
	}
	heard := self.heard[agent.name]
	if heard == nil {
		heard = &sidecarFeedHeardAgent{}
		self.heard[agent.name] = heard
	}
	for _, item := range items {
		if item.kind == SidecarFeedKindStatus {
			if heard.state == item.state && heard.activity == item.text {
				// the same, written again
				continue
			}
			heard.state, heard.activity = item.state, item.text
		}
		if item.atMillis < self.droppedMillis {
			// the feed is full of newer ones
			continue
		}
		if !slices.ContainsFunc(heard.items, func(held *sidecarFeedItem) bool { return held.key == item.key }) {
			heard.items = append(heard.items, item)
		}
	}
	heard.items = slices.Delete(heard.items, 0, max(0, len(heard.items)-self.settings.HeardCount))
}

func (self *SidecarAgentsFeedViewController) threadsCame(state *sidecarAgentsFeedState, threads []sidecarFeedThread) bool {
	for i := range threads {
		held := self.thread(threads[i].id)
		held.closed = held.closed || threads[i].closed
		for _, id := range threads[i].refusedIds {
			held.refuse(id)
		}
		for _, message := range threads[i].messages {
			held.add(message, self.settings.MessageCount)
		}
	}
	return state.itemCount == 0
}

// Whether a message shown waits for what verifies its sender.
func (self *SidecarAgentsFeedViewController) hasUnreadSender() bool {
	for _, thread := range self.threads {
		if slices.ContainsFunc(thread.messages, func(message sidecarFeedMessage) bool { return message.senderUnread }) {
			return true
		}
	}
	return false
}

func (self *SidecarAgentsFeedViewController) heardMessage(message sidecarFeedMessage) {
	if self.thread(message.threadId).add(message, self.settings.MessageCount) {
		self.showSoon()
	}
}

func (self *SidecarAgentsFeedViewController) thread(id string) *sidecarFeedThread {
	thread := self.threads[id]
	if thread == nil {
		thread = &sidecarFeedThread{id: id}
		self.threads[id] = thread
	}
	return thread
}

// The strip again. Whether others are in it than before, which begins at its start.
func (self *SidecarAgentsFeedViewController) showStrip(others bool) {
	strip := []sidecarFeedAgent{}
	if self.held != nil {
		strip = sidecarFeedStrip(self.held.agents, self.heldGone, self.current().showAll)
	}
	self.agentPages.strip.Store(&strip)
	if others {
		self.agentList.openNewest()
	} else {
		self.agentList.open()
	}
}

// The items again once the actions that wait have run, so that a burst of messages makes them once.
func (self *SidecarAgentsFeedViewController) showSoon() {
	if self.isShowing {
		return
	}
	self.isShowing = true
	self.do(func() {
		self.isShowing = false
		self.makeItems()
		self.showItems(false)
	})
}

func (self *SidecarAgentsFeedViewController) makeItems() {
	items := sidecarFeedThreads(self.threads, self.settings)
	for _, item := range items {
		if agent := self.held.agent(item.agentName); agent != nil {
			item.hostName = agent.hostName
		}
	}
	for _, heard := range self.heard {
		items = append(items, heard.items...)
	}
	slices.SortFunc(items, compareSidecarFeedItems)
	if dropped := len(items) - self.settings.ItemCount; 0 < dropped {
		// what is no longer shown is let go of
		for _, item := range items[:dropped] {
			for _, id := range item.threadIds {
				delete(self.threads, id)
			}
			if heard := self.heard[item.agentName]; heard != nil {
				heard.items = slices.DeleteFunc(heard.items, func(held *sidecarFeedItem) bool { return held == item })
			}
		}
		self.droppedMillis = items[dropped-1].atMillis
		items = slices.Clone(items[dropped:])
	}
	self.itemsNow = items
}

// Where an item is from: the hosts of the agents it is of or went to.
func (self *SidecarAgentsFeedViewController) hostsOf(item *sidecarFeedItem) []string {
	hostNames := []string{}
	add := func(hostName string) {
		if hostName != "" && !slices.Contains(hostNames, hostName) {
			hostNames = append(hostNames, hostName)
		}
	}
	add(item.hostName)
	for _, name := range item.toNames {
		if agent := self.held.agent(name); agent != nil {
			add(agent.hostName)
		}
	}
	return hostNames
}

// The items that the host and the words leave. Whether they are others than before, which begins at the newest.
func (self *SidecarAgentsFeedViewController) showItems(others bool) {
	hostName, words := self.current().hostName, strings.ToLower(strings.TrimSpace(self.current().query))
	counts := map[string]int{}
	shown := make([]*sidecarFeedItem, 0, len(self.itemsNow))
	for _, item := range self.itemsNow {
		hostNames := self.hostsOf(item)
		for _, name := range hostNames {
			counts[name] += 1
		}
		if (hostName == "" || slices.Contains(hostNames, hostName)) && item.matches(words) {
			shown = append(shown, item)
		}
	}
	hosts := NewSidecarFeedHostList()
	for name, count := range counts {
		hosts.Add(&SidecarFeedHost{Name: name, Count: count})
	}
	slices.SortFunc(hosts.values, func(a *SidecarFeedHost, b *SidecarFeedHost) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	self.pages.shown.Store(&sidecarFeedShown{items: shown, textByteCount: self.settings.TextByteCount})
	self.change(func(state *sidecarAgentsFeedState) {
		state.itemCount = int64(len(self.itemsNow))
		state.read.empty = len(self.itemsNow) == 0
		if 0 < len(self.itemsNow) && state.read.hidden == "" {
			// what the agents do shows before the threads were read, and where they could not be
			state.read.answered = true
		}
		if !reflect.DeepEqual(state.hosts, hosts) {
			state.hosts = hosts
		}
	})
	self.showOpen()
	if others {
		self.list.openNewest()
	} else {
		self.list.open()
	}
}

func (self *SidecarAgentsFeedViewController) showOpen() {
	key := self.current().openKey
	var open *SidecarFeedRow
	for _, item := range self.itemsNow {
		if key != "" && item.key == key {
			whole := *item
			if item.kind == SidecarFeedKindThread {
				// every reply that is held, not the newest alone
				whole = *self.wholeThread(item)
			}
			open = whole.row(0, true)
		}
	}
	if !reflect.DeepEqual(open, self.current().open) {
		self.change(func(state *sidecarAgentsFeedState) { state.open = open })
	}
}

// The item of a thread again, with all its replies.
func (self *SidecarAgentsFeedViewController) wholeThread(item *sidecarFeedItem) *sidecarFeedItem {
	settings := *self.settings
	settings.ReplyCount = settings.MessageCount * max(1, len(item.toNames))
	for _, whole := range sidecarFeedThreads(self.threads, &settings) {
		if whole.key == item.key {
			whole.hostName = item.hostName
			return whole
		}
	}
	return item
}
