//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bot_run_view_controller.go -- the bot's run around its thread (DESIGN-UI.md's T1 and T11): the session that is
// shown, its model, its context, the agents and the balance beside it, and the composer with its commands. The thread
// itself is SidecarSessionThreadViewController's, what the run waits for SidecarRunRequestsViewController's and
// SidecarAgentApprovalsViewController's, and the run's card SidecarRunDeadlineViewController's: each is given the agent
// that is shown here.
//
// A message is sent once. The composer keeps it until the run took it. One whose answer was lost may have been taken, so
// it is said, and nothing sends it again but the person. A session attached from another harness is never an ordinary
// model: while one is picked nothing is sent, and what is offered instead is a model that is on this device.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/urnetwork/sidecar"
)

// Whether the session shown can go on (SidecarBotRunSession.State). Keep these untyped so gomobile exports them on every
// app platform.
const (
	SidecarBotSessionOpen = "open"
	// its harness closed, or it was closed. Its thread can still be read
	SidecarBotSessionEnded = "ended"
)

// Who sees what is sent to a model (SidecarBotRunModel.Seen).
const (
	SidecarBotModelSeenUnknown = ""
	// nobody: it runs on this device
	SidecarBotModelSeenDevice = "device"
	// nobody: it runs in a TEE that the call verified
	SidecarBotModelSeenTee = "tee"
	// a provider that is trusted to keep nothing
	SidecarBotModelSeenTrusted = "trusted"
	// the provider can read it
	SidecarBotModelSeenProvider = "provider"
)

// Why nothing is sent to the attached session that is picked (SidecarBotRunModel.HoldReason).
const (
	SidecarBotHoldNone = ""
	// it takes one task at a time, which is reviewed first
	SidecarBotHoldReview = "review"
	// the team's rule is for models in a TEE alone
	SidecarBotHoldTeam = "team"
	// the privacy tier Not private is off, which an attached session always has: by
	// the person, or by the network, whose switch the person can't turn
	SidecarBotHoldTierOff     = "tier_off"
	SidecarBotHoldTeamTierOff = "team_tier_off"
	SidecarBotHoldRefused     = "refused"
)

// How a message goes (SidecarBotRunSnapshot.SendingMode).
const (
	SidecarBotSendNone = ""
	// the first one, which starts an agent
	SidecarBotSendStart = "start"
	// to an agent that is idle
	SidecarBotSendPrompt = "prompt"
	// after the turn that runs
	SidecarBotSendSteer = "steer"
	// after all its work
	SidecarBotSendQueue = "queue"
)

// The composer's commands (SidecarBotRunSnapshot.Commands and RunCommand).
const (
	SidecarBotCommandNew       = "new"
	SidecarBotCommandCompact   = "compact"
	SidecarBotCommandModel     = "model"
	SidecarBotCommandOpen      = "open"
	SidecarBotCommandSkills    = "skills"
	SidecarBotCommandTemplates = "templates"
)

// What "/open" with words after it asks for (SidecarBotRunOpen.Id): the person's file
// of that path or those words, which FileEditorViewController's Show finds. The
// command alone opens the sessions.
const SidecarBotOpenFile = "file"

func sidecarBotCommands() []string {
	return []string{
		SidecarBotCommandNew, SidecarBotCommandCompact, SidecarBotCommandModel, SidecarBotCommandOpen,
		SidecarBotCommandSkills, SidecarBotCommandTemplates,
	}
}

// Why something was not taken, where there is more to say to the person than that it wasn't (FailedId).
const (
	// this device can't read the agents' settings yet. It goes on by itself, so trying again later helps
	SidecarBotFailedNotReady = "not_ready"
	// the person holds no vault to keep those settings in, or this device is one that reads none
	SidecarBotFailedNoVault = "no_vault"
	// the session is short enough: there was nothing to cut
	SidecarBotFailedNothingToCompact = "nothing_to_compact"
	// the person has picked no model, and this device has none of its own to start with: the way on is the model picker
	SidecarBotFailedPickModel = "pick_model"
)

// What is said above the composer (SidecarBotRunNotice.Id).
const (
	// Text is the command that is none of these
	SidecarBotNoticeUnknownCommand = "unknown_command"
	// Text is the model that cannot be picked by that name
	SidecarBotNoticeUnknownModel = "unknown_model"
	// the next session starts on the model of Text
	SidecarBotNoticeNextModel = "next_model"
	// there is no session to do it in
	SidecarBotNoticeNoSession = "no_session"
	// a message was not taken. FailedId says why, where this build knows; Text is the core's own error, in English and for
	// a log: no app shows it
	SidecarBotNoticeSendFailed  = "send_failed"
	SidecarBotNoticeSendOffline = "send_offline"
	// its answer was lost: it may have been taken, which the run shows
	SidecarBotNoticeSendUnsure = "send_unsure"
	SidecarBotNoticeStopFailed = "stop_failed"
)

// Where a change of the session's model stands (SidecarBotRunModelChange.State).
const (
	// what it would cost is being read
	SidecarBotModelChangeReading = "reading"
	// what it costs is shown, and ConfirmModel makes it
	SidecarBotModelChangeReady    = "ready"
	SidecarBotModelChangeChanging = "changing"
	SidecarBotModelChangeFailed   = "failed"
)

// Where the compaction of the session's context stands (SidecarBotRunCompact.State).
const (
	SidecarBotCompactReady = "ready"
	// there is nothing in its context
	SidecarBotCompactEmpty = "empty"
	// its agent is at work, and compacts by itself where it must
	SidecarBotCompactBusy       = "busy"
	SidecarBotCompactCompacting = "compacting"
)

// The tunables of the run.
type sidecarBotRunSettings struct {
	// The most bytes of a message, 16 KiB: a longer one is kept in the composer and cannot be sent. More belongs in a file.
	MessageByteCount int
	// The share of the context at which it is said to be near its end. The core compacts at its own reserve beyond it.
	NearFullPercent int64
	View            *sidecarViewSettings
}

func defaultSidecarBotRunSettings() *sidecarBotRunSettings {
	return &sidecarBotRunSettings{
		MessageByteCount: 16 * 1024,
		NearFullPercent:  90,
		View:             defaultSidecarViewSettings(),
	}
}

// The session shown.
type SidecarBotRunSession struct {
	AgentId string `json:"agent_id"`
	RunId   string `json:"run_id"`
	Name    string `json:"name"`
	// a SidecarBotSession* value
	State string `json:"state"`
	// its agent is at work
	Running bool `json:"running"`
	// the app closed while its agent was at work, and nothing went on since: the page says so and offers GoOn
	CutOff bool `json:"cut_off"`
	// it read content from outside, so what it sends waits for the person
	Tainted bool `json:"tainted"`
	// the task type its model was picked for
	TaskId string `json:"task_id"`
	// strong or weak, as the model was measured, "" where it was not
	StrengthId string `json:"strength_id"`

	ContextTokens int64 `json:"context_tokens"`
	// 0 where it is not known, and then there is no percent
	ContextWindow   int64 `json:"context_window"`
	ContextPercent  int64 `json:"context_percent"`
	ContextNearFull bool  `json:"context_near_full"`
}

// The model that the next message goes to.
type SidecarBotRunModel struct {
	Name string `json:"name"`
	// the model as every screen names it, without its provider and its effort
	ShortName string `json:"short_name"`
	// a SidecarBotModelSeen* value
	Seen string `json:"seen"`
	// its pill (a SidecarModelTier* value), "" where the list says none, such as a model on this device
	TierId string `json:"tier_id"`
	// the company whose plan of the person's own answers, such as "ChatGPT", "" where none does. The app says so beside
	// the model's name (plans_using)
	PlanName string `json:"plan_name"`
	// a SidecarBotHold* value, and the model on this device that can be used instead, "" for none
	HoldReason string `json:"hold_reason"`
	LocalModel string `json:"local_model"`
	// a private model that URnetwork sells: after Stop it may still finish its answer, and the person pays for all it
	// writes. The app says so beside Stop (bot_run_stop_charged)
	StopCharged bool `json:"stop_charged"`
}

// What the next session starts with.
type SidecarBotRunNext struct {
	TaskId string `json:"task_id"`
	// the person's own choice, "" for what the task type has
	Model string `json:"model"`
	// another model that goes on where the first one fails, "" for none
	Fallback string `json:"fallback"`
	// one attempt at a time, where more could run at once
	SingleAttempt bool `json:"single_attempt"`
}

type SidecarBotRunNotice struct {
	// a SidecarBotNotice* value
	Id   string `json:"id"`
	Text string `json:"text"`
	// a SidecarBotFailed* value, "" where this build knows none
	FailedId string `json:"failed_id"`
}

// A change of the session's model, with what it costs.
type SidecarBotRunModelChange struct {
	// rises when anything of it changes; ConfirmModel names it
	Version int64 `json:"version"`
	// a SidecarBotModelChange* value
	State     string `json:"state"`
	FromModel string `json:"from_model"`
	ToModel   string `json:"to_model"`
	// both as every screen names them, "" where they are
	FromModelName string `json:"from_model_name"`
	ToModelName   string `json:"to_model_name"`
	// the context that the new model reads for the first time, what that costs, and what the old one would cost for it,
	// of which it holds this share
	ContextTokens int64 `json:"context_tokens"`
	WriteNanoUsd  int64 `json:"write_nano_usd"`
	ReadNanoUsd   int64 `json:"read_nano_usd"`
	CachedPercent int64 `json:"cached_percent"`
	Offline       bool  `json:"offline"`
	// see SidecarBotRunNotice, and SidecarBotNoticeSendFailed for the text
	FailedId   string `json:"failed_id"`
	FailedText string `json:"failed_text"`
}

// The session's compaction.
type SidecarBotRunCompact struct {
	// a SidecarBotCompact* value
	State         string `json:"state"`
	ContextTokens int64  `json:"context_tokens"`
	ContextWindow int64  `json:"context_window"`
	// what the summary is to keep, as the command said it: the field starts with it
	Focus string `json:"focus"`
	// the last one failed. For the other three see SidecarBotRunModelChange
	Failed     bool   `json:"failed"`
	Offline    bool   `json:"offline"`
	FailedId   string `json:"failed_id"`
	FailedText string `json:"failed_text"`
}

// Another screen that a command asked for: the app opens it and calls ScreenOpened.
type SidecarBotRunOpen struct {
	// SidecarBotCommandModel, Open, Skills or Templates, or SidecarBotOpenFile
	Id string `json:"id"`
	// what is looked for
	Text string `json:"text"`
}

// A first result that is ready: the app notifies the person, with none of its content, and calls FirstPassTold.
type SidecarBotRunFirstPass struct {
	AgentId string `json:"agent_id"`
	RunId   string `json:"run_id"`
}

// The run now. Immutable. Version rises with every change.
type SidecarBotRunSnapshot struct {
	Version int64 `json:"version"`
	// of the harness: loading while it opens
	Read *SidecarReadState `json:"read"`

	// nil for none: the next message starts one
	Session *SidecarBotRunSession `json:"session"`
	// nil while it is not known
	Model *SidecarBotRunModel `json:"model"`
	// for a person who has no model, and no session yet: shown where the composer
	// would name its model, with the ways to one. Nil for everybody else
	NoModel *SidecarNoModel    `json:"no_model"`
	Next    *SidecarBotRunNext `json:"next"`

	// the member's sessions with an agent that is there, and whether one waits for the person
	HasAgentCount bool  `json:"has_agent_count"`
	AgentCount    int64 `json:"agent_count"`
	AgentsWait    bool  `json:"agents_wait"`

	HasBalance     bool  `json:"has_balance"`
	BalanceNanoUsd int64 `json:"balance_nano_usd"`

	// what the composer holds. Its field takes it when it opens and when DraftVersion rises, and is ahead of it otherwise
	Draft        string `json:"draft"`
	DraftVersion int64  `json:"draft_version"`
	// how many bytes of it are past the most a message can have
	DraftOverByteCount int64 `json:"draft_over_byte_count"`
	// the commands that what is typed can become, SidecarBotCommand* values, none while it is a message
	Commands *StringList `json:"commands"`

	CanSend bool `json:"can_send"`
	// the agent is at work, so a message can also wait for all its work, and Stop ends its turn
	CanQueue bool `json:"can_queue"`
	CanStop  bool `json:"can_stop"`
	// the session was cut off and can go on now
	CanGoOn bool `json:"can_go_on"`
	// a message is on its way, a SidecarBotSend* value
	SendingMode string `json:"sending_mode"`

	// each nil for none
	Notice      *SidecarBotRunNotice      `json:"notice"`
	ModelChange *SidecarBotRunModelChange `json:"model_change"`
	Compact     *SidecarBotRunCompact     `json:"compact"`
	Open        *SidecarBotRunOpen        `json:"open"`
	FirstPass   *SidecarBotRunFirstPass   `json:"first_pass"`

	// what became of StopJob and TakeBack (sidecar_run_acts.go)
	Acts *SidecarRunActs `json:"acts"`
}

type SidecarBotRunListener interface {
	BotRunChanged()
}

// One session that is open in the harness.
type sidecarBotRunAgent struct {
	agentId       string
	runId         string
	name          string
	model         string
	task          string
	strengthId    string
	running       bool
	cutOff        bool
	tainted       bool
	contextTokens int64
	contextWindow int64
}

// One model of the catalog.
type sidecarBotRunModelEntry struct {
	name string
	// every name it answers, its alias among them
	names []string
	// what the catalog says of it, which its shown name is made from
	listed *sidecar.InferModelsEntry
	seen   string
	// a session that is open in another harness
	attached bool
	// the person's settings and the catalog let it run now
	usable bool
	// the rule that keeps it out, a SidecarBotHold* value
	refused string
	// it is whole on this device
	ready bool
}

// The person's models.
type sidecarBotRunModels struct {
	entries []*sidecarBotRunModelEntry
	// what a session of a task type starts on, and of any other
	picks        map[string]string
	defaultModel string
	// the model that this device is best for
	recommended string
	// a rule that holds for every model
	teamFloor bool
	// the tier Not private is off, and by the network
	tierOff     bool
	teamTierOff bool
	unreadable  bool
	// nil for a person who has a model
	noModel *SidecarNoModel
}

func (self *sidecarBotRunModels) entry(name string) *sidecarBotRunModelEntry {
	if self == nil || name == "" {
		return nil
	}
	for _, entry := range self.entries {
		if entry.name == name || slices.Contains(entry.names, name) {
			return entry
		}
	}
	return nil
}

// A model on this device that can be used in place of an attached session, "" for none.
func (self *sidecarBotRunModels) localOffer() string {
	if self == nil || self.recommended == "" {
		return ""
	}
	for _, entry := range self.entries {
		if entry.name == self.recommended && entry.usable && entry.ready && entry.seen == SidecarBotModelSeenDevice {
			return entry.name
		}
	}
	return ""
}

// Whether a name is of an attached session, whatever the catalog says.
func sidecarBotAttachedName(name string) bool {
	return strings.HasPrefix(name, "harness/") || strings.HasPrefix(name, "harness:") || strings.HasPrefix(name, "attached+")
}

// The model as every screen names it, without its provider and its effort.
func (self *sidecarBotRunModelEntry) shortNameOf(name string) string {
	if self == nil {
		return sidecarModelShownName(nil, name)
	}
	return sidecarModelShownName(self.listed, name)
}

type sidecarBotRunActivity struct {
	agentCount int64
	wait       bool
}

// As much of a session's first message as its name is made from.
const sidecarBotFirstWordsRunes = 200

func sidecarBotFirstWords(text string) string {
	runes := 0
	for i := range text {
		if runes == sidecarBotFirstWordsRunes {
			return text[:i]
		}
		runes += 1
	}
	return text
}

// What a new session starts with.
type sidecarBotRunSpec struct {
	model         string
	task          string
	fallback      string
	singleAttempt bool
}

type sidecarBotRunSwitch struct {
	fromModel     string
	toModel       string
	contextTokens int64
	cachedPercent int64
	writeNanoUsd  int64
	readNanoUsd   int64
}

// What a source tells. Any goroutine may call them.
type sidecarBotRunWatch struct {
	// the sessions changed: one started, ended, went to work or is idle, or its context is another size
	agents func()
	// the models, their settings or the files of one
	models func()
	// the member's agents
	activity func()
	balance  func()
	// the first result of a run may be ready: a hint, which firstPass answers
	firstPass func(agentId string, runId string)
}

// A write was sent, and its answer did not come: it may have been made.
var errSidecarBotRunUnsure = errors.New("the answer did not come")

// Where the run is. Safe for concurrent use.
type sidecarBotRunSource interface {
	// opens the harness of the bot, or finds it open
	open(ctx context.Context) error
	setForeground(foreground bool)
	// tells of each change until ctx ends. The harness is open
	follow(ctx context.Context, watch *sidecarBotRunWatch)

	agents(ctx context.Context) ([]*sidecarBotRunAgent, error)
	models(ctx context.Context) (*sidecarBotRunModels, error)
	activity(ctx context.Context) (*sidecarBotRunActivity, error)
	balance(ctx context.Context) (int64, error)
	// whether the first result of the run was just delivered and may be told
	firstPass(ctx context.Context, agentId string, runId string) (bool, error)

	// starts an agent with a message; the agent's id comes with an error where only the message was not taken
	start(ctx context.Context, spec *sidecarBotRunSpec, text string) (string, error)
	send(ctx context.Context, agentId string, mode string, text string) error
	stop(ctx context.Context, agentId string) error
	switchCost(ctx context.Context, agentId string, model string) (*sidecarBotRunSwitch, error)
	setModel(ctx context.Context, agentId string, model string) error
	compact(ctx context.Context, agentId string, focus string) error
}

type sidecarBotRunState struct {
	read sidecarRead

	// the session shown, "" for none, and it as the harness last had it
	agentId string
	session *sidecarBotRunAgent
	ended   bool
	next    SidecarBotRunNext

	models *sidecarBotRunModels
	// the models are as they were last told of: an attached session is refused until they are
	modelsCurrent bool
	activity      *sidecarBotRunActivity
	// nil until it was read
	balance *int64
	// how those reads stand. One that failed leaves what is held, and the run itself says that it cannot be reached
	agentRead, modelRead, activityRead, balanceRead sidecarRead

	draftVersion int64
	hasDraft     bool
	draftOver    int64
	commands     string

	sendingMode string
	notice      SidecarBotRunNotice
	change      *SidecarBotRunModelChange
	compact     *sidecarBotRunCompactState
	open        SidecarBotRunOpen
	firstPasses []SidecarBotRunFirstPass
	acts        sidecarRunActsState
}

type sidecarBotRunCompactState struct {
	focus      string
	compacting bool
	failed     bool
	offline    bool
	failedId   string
	failedText string
}

// The run's controller. Safe for concurrent use.
type SidecarBotRunViewController struct {
	*sidecarView[sidecarBotRunState]
	source   sidecarBotRunSource
	settings *sidecarBotRunSettings

	// the rest is the view's goroutine's
	isStarted bool
	isOpen    bool
	// what the composer holds. Only what it means is in the state, so typing is no change of it
	draftLock sync.Mutex
	draft     string
	// rises with each session shown: an answer for an earlier one is dropped
	sessionGeneration uint64
	changeVersion     int64

	opens        sidecarViewAsks
	agentNews    sidecarViewPace
	modelNews    sidecarViewPace
	activityNews sidecarViewPace
	balanceNews  sidecarViewPace
	agentReads   sidecarReader[sidecarBotRunState, []*sidecarBotRunAgent]
	modelReads   sidecarReader[sidecarBotRunState, *sidecarBotRunModels]
	activities   sidecarReader[sidecarBotRunState, *sidecarBotRunActivity]
	balances     sidecarReader[sidecarBotRunState, *int64]
	costs        sidecarViewAsks
	sends        sidecarViewSends
	// a turn is stopped, and a context compacted, while a message is on its way
	stops        sidecarViewSends
	acts         sidecarViewSends
	isStopping   bool
	compacts     sidecarViewSends
	isCompacting bool
	// a model that is to be read again before it is chosen
	wantedModel string
	// the runs whose first result was asked about, and those that were told
	firstPassAsks map[SidecarBotRunFirstPass]*sidecarViewAsks
	firstPassTold map[SidecarBotRunFirstPass]bool
}

func newSidecarBotRunViewController(
	ownerCtx context.Context,
	source sidecarBotRunSource,
	member sidecarViewMember,
	settings *sidecarBotRunSettings,
) *SidecarBotRunViewController {
	self := &SidecarBotRunViewController{
		source:        source,
		settings:      settings,
		firstPassAsks: map[SidecarBotRunFirstPass]*sidecarViewAsks{},
		firstPassTold: map[SidecarBotRunFirstPass]bool{},
	}
	opening := sidecarBotRunState{next: SidecarBotRunNext{TaskId: sidecarBotTaskChat}}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, opening, sidecarViewHooks[sidecarBotRunState]{
		member: member,
		left: func(state *sidecarBotRunState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
			self.holdDraft("")
		},
		start: func() {
			self.isStarted = true
			self.openHarness()
		},
		stop: func() {
			if !self.isStarted {
				return
			}
			self.isStarted = false
			self.isOpen = false
			self.agentReads.drop()
			self.modelReads.drop()
			self.activities.drop()
			self.balances.drop()
			clear(self.firstPassAsks)
		},
	})
	self.agentReads = sidecarReader[sidecarBotRunState, []*sidecarBotRunAgent]{
		view:   self.sidecarView,
		readOf: func(state *sidecarBotRunState) *sidecarRead { return &state.agentRead },
		read:   source.agents,
		set: func(state *sidecarBotRunState, agents []*sidecarBotRunAgent) bool {
			if state.agentId != "" {
				i := slices.IndexFunc(agents, func(agent *sidecarBotRunAgent) bool { return agent.agentId == state.agentId })
				state.ended = i < 0
				if 0 <= i {
					state.session = agents[i]
				}
			}
			return false
		},
	}
	self.modelReads = sidecarReader[sidecarBotRunState, *sidecarBotRunModels]{
		view:   self.sidecarView,
		readOf: func(state *sidecarBotRunState) *sidecarRead { return &state.modelRead },
		read:   source.models,
		set: func(state *sidecarBotRunState, models *sidecarBotRunModels) bool {
			state.models = models
			state.modelsCurrent = true
			return false
		},
		done: self.modelsAnswered,
	}
	self.activities = sidecarReader[sidecarBotRunState, *sidecarBotRunActivity]{
		view:   self.sidecarView,
		readOf: func(state *sidecarBotRunState) *sidecarRead { return &state.activityRead },
		read:   source.activity,
		set: func(state *sidecarBotRunState, activity *sidecarBotRunActivity) bool {
			state.activity = activity
			return false
		},
		done: func(err error) {
			if err != nil {
				// a count that may be wrong is not shown
				self.change(func(state *sidecarBotRunState) { state.activity = nil })
			}
		},
	}
	self.balances = sidecarReader[sidecarBotRunState, *int64]{
		view:   self.sidecarView,
		readOf: func(state *sidecarBotRunState) *sidecarRead { return &state.balanceRead },
		read: func(ctx context.Context) (*int64, error) {
			balance, err := source.balance(ctx)
			return &balance, err
		},
		set: func(state *sidecarBotRunState, balance *int64) bool {
			state.balance = balance
			return false
		},
	}
	return self
}

const sidecarBotTaskChat = "chat"

func (self *SidecarBotRunViewController) AddListener(listener SidecarBotRunListener) Sub {
	return self.listen(listener.BotRunChanged)
}

func (self *SidecarBotRunViewController) GetSnapshot() *SidecarBotRunSnapshot {
	state, version, _ := self.since(0)
	next := state.next
	canSend := state.canSend()
	snapshot := &SidecarBotRunSnapshot{
		Version:            version,
		Read:               state.read.snapshot(),
		Session:            state.shownSession(self.settings),
		Model:              state.shownModel(),
		NoModel:            state.shownNoModel(),
		Next:               &next,
		HasBalance:         state.balance != nil,
		Draft:              self.heldDraft(),
		DraftVersion:       state.draftVersion,
		DraftOverByteCount: state.draftOver,
		Commands:           NewStringList(),
		CanSend:            canSend,
		CanQueue:           canSend && state.isRunning(),
		CanStop:            state.isRunning(),
		CanGoOn:            state.canGoOn(),
		SendingMode:        state.sendingMode,
		Compact:            state.shownCompact(),
		Acts:               state.acts.snapshot(),
	}
	if state.balance != nil {
		snapshot.BalanceNanoUsd = *state.balance
	}
	if state.activity != nil {
		snapshot.HasAgentCount = true
		snapshot.AgentCount = state.activity.agentCount
		snapshot.AgentsWait = state.activity.wait
	}
	if state.commands != "" {
		snapshot.Commands.addAll(strings.Fields(state.commands)...)
	}
	if state.notice.Id != "" {
		notice := state.notice
		snapshot.Notice = &notice
	}
	if state.change != nil {
		change := *state.change
		snapshot.ModelChange = &change
	}
	if state.open.Id != "" {
		open := state.open
		snapshot.Open = &open
	}
	if 0 < len(state.firstPasses) {
		firstPass := state.firstPasses[0]
		snapshot.FirstPass = &firstPass
	}
	return snapshot
}

func (self *sidecarBotRunState) isRunning() bool {
	return self.session != nil && self.session.running && !self.ended
}

// The model the next message goes to, "" while it is not known.
func (self *sidecarBotRunState) modelName() string {
	if self.agentId != "" {
		if self.session != nil {
			return self.session.model
		}
		return ""
	}
	if self.next.Model != "" {
		return self.next.Model
	}
	if self.models == nil {
		return ""
	}
	if pick := self.models.picks[self.next.TaskId]; pick != "" {
		if sidecarBotAttachedName(pick) {
			return pick
		}
		// a pair is shown by the model that works
		worker, _, _ := strings.Cut(pick, "+")
		return worker
	}
	return self.models.defaultModel
}

func (self *sidecarBotRunState) holdReason() string {
	name := self.modelName()
	entry := self.models.entry(name)
	if !sidecarBotAttachedName(name) && (entry == nil || !entry.attached) {
		return SidecarBotHoldNone
	}
	switch {
	case !self.modelsCurrent || self.models == nil || self.models.unreadable:
		return SidecarBotHoldRefused
	case self.models.teamFloor || entry != nil && entry.refused == SidecarBotHoldTeam:
		return SidecarBotHoldTeam
	case self.models.teamTierOff:
		return SidecarBotHoldTeamTierOff
	case self.models.tierOff || entry != nil && entry.refused == SidecarBotHoldTierOff:
		return SidecarBotHoldTierOff
	case entry == nil || !entry.usable:
		return SidecarBotHoldRefused
	}
	return SidecarBotHoldReview
}

// Whether what the composer holds can go now.
func (self *sidecarBotRunState) canSend() bool {
	return self.hasDraft && self.draftOver == 0 && self.takesMessage()
}

// Whether a message can go now, whatever it says.
func (self *sidecarBotRunState) takesMessage() bool {
	return self.read.answered && self.sendingMode == SidecarBotSendNone && !self.ended && self.holdReason() == SidecarBotHoldNone
}

func (self *sidecarBotRunState) canGoOn() bool {
	return self.agentId != "" && self.session != nil && self.session.cutOff && self.takesMessage()
}

func (self *sidecarBotRunState) shownSession(settings *sidecarBotRunSettings) *SidecarBotRunSession {
	if self.agentId == "" {
		return nil
	}
	shown := &SidecarBotRunSession{AgentId: self.agentId, State: SidecarBotSessionOpen}
	if self.ended {
		shown.State = SidecarBotSessionEnded
	}
	if session := self.session; session != nil {
		shown.RunId = session.runId
		shown.Name = session.name
		shown.Running = self.isRunning()
		shown.CutOff = session.cutOff
		shown.Tainted = session.tainted
		shown.TaskId = session.task
		shown.StrengthId = session.strengthId
		shown.ContextTokens = session.contextTokens
		if 0 < session.contextWindow {
			shown.ContextWindow = session.contextWindow
			shown.ContextPercent = min(session.contextTokens, session.contextWindow) * 100 / session.contextWindow
			shown.ContextNearFull = settings.NearFullPercent <= shown.ContextPercent
		}
	}
	return shown
}

func (self *sidecarBotRunState) shownModel() *SidecarBotRunModel {
	name := self.modelName()
	if name == "" {
		return nil
	}
	entry := self.models.entry(name)
	shown := &SidecarBotRunModel{
		Name:       name,
		ShortName:  entry.shortNameOf(name),
		HoldReason: self.holdReason(),
	}
	if entry != nil {
		shown.Seen = entry.seen
		if entry.listed != nil {
			shown.TierId = sidecarModelTierIdOf(entry.listed.Tier)
			shown.StopCharged = entry.listed.Kind == sidecar.InferCatalogKindTee
			shown.PlanName = sidecarPlanNameOf(entry.listed)
		}
	}
	if shown.HoldReason != SidecarBotHoldNone && self.modelsCurrent {
		shown.LocalModel = self.models.localOffer()
	}
	return shown
}

// A session keeps its own model, and says itself why it can't run on it.
func (self *sidecarBotRunState) shownNoModel() *SidecarNoModel {
	if self.session != nil || self.models == nil {
		return nil
	}
	return self.models.noModel
}

func (self *sidecarBotRunState) shownCompact() *SidecarBotRunCompact {
	if self.compact == nil {
		return nil
	}
	shown := &SidecarBotRunCompact{
		State:      SidecarBotCompactReady,
		Focus:      self.compact.focus,
		Failed:     self.compact.failed,
		Offline:    self.compact.offline,
		FailedId:   self.compact.failedId,
		FailedText: self.compact.failedText,
	}
	if session := self.session; session != nil {
		shown.ContextTokens = session.contextTokens
		shown.ContextWindow = session.contextWindow
	}
	switch {
	case self.compact.compacting:
		shown.State = SidecarBotCompactCompacting
	case self.session == nil || self.session.contextTokens == 0:
		shown.State = SidecarBotCompactEmpty
	case self.isRunning():
		shown.State = SidecarBotCompactBusy
	}
	return shown
}

// Whether the app is in the foreground: agents of a phone answer only then.
func (self *SidecarBotRunViewController) SetForeground(foreground bool) {
	self.do(func() {
		self.source.setForeground(foreground)
		if foreground && self.isOpen {
			// what no one told of meanwhile
			self.activities.ask(false)
			self.balances.ask(false)
		}
	})
}

// Opens the harness again where it could not be, and reads everything again, for the person's Retry.
func (self *SidecarBotRunViewController) Retry() {
	self.do(func() {
		if !self.isStarted {
			return
		}
		if !self.isOpen {
			self.openHarness()
			return
		}
		self.readAll()
	})
}

func (self *SidecarBotRunViewController) readAll() {
	self.agentReads.ask(false)
	self.modelReads.ask(false)
	self.activities.ask(false)
	self.balances.ask(false)
}

func (self *SidecarBotRunViewController) openHarness() {
	if self.opens.asking() {
		return
	}
	self.change(func(state *sidecarBotRunState) { state.read.begin(true) })
	sidecarViewAsk(self.sidecarView, &self.opens, func(ctx context.Context) (bool, error) {
		return true, self.source.open(ctx)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarBotRunState) {
			if err != nil {
				state.read.fail(err, time.Time{})
				return
			}
			state.read.answer(false)
		})
		if err != nil {
			return
		}
		self.isOpen = true
		self.follow()
		self.readAll()
	})
}

func (self *SidecarBotRunViewController) follow() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	told := func(action func()) {
		self.do(func() {
			if ctx.Err() == nil && self.checkMember() {
				action()
			}
		})
	}
	// each kind of news is read a few times a second at most
	paced := func(pace *sidecarViewPace, read func()) {
		sidecarViewPaced(self.sidecarView, pace, func() {
			if self.isStarted && self.isOpen {
				read()
			}
		})
	}
	watch := &sidecarBotRunWatch{
		agents: func() { told(func() { paced(&self.agentNews, func() { self.agentReads.ask(false) }) }) },
		models: func() {
			told(func() {
				self.change(func(state *sidecarBotRunState) { state.modelsCurrent = false })
				paced(&self.modelNews, func() { self.modelReads.ask(false) })
			})
		},
		activity:  func() { told(func() { paced(&self.activityNews, func() { self.activities.ask(false) }) }) },
		balance:   func() { told(func() { paced(&self.balanceNews, func() { self.balances.ask(false) }) }) },
		firstPass: func(agentId string, runId string) { told(func() { self.askFirstPass(agentId, runId) }) },
	}
	go self.source.follow(ctx, watch)
}

// The models were read, or could not be: one that waited for them is chosen only where it still is offered.
func (self *SidecarBotRunViewController) modelsAnswered(err error) {
	wanted := self.wantedModel
	self.wantedModel = ""
	if err != nil || wanted == "" {
		return
	}
	if state := self.current(); wanted == state.models.localOffer() && state.holdReason() != SidecarBotHoldNone {
		self.choose(wanted)
	}
}

// -- the session

// Shows a session that is open in the harness, "" for a new one, which starts with the next message.
func (self *SidecarBotRunViewController) SetAgent(agentId string) {
	agentId = idTextOf(agentId)
	self.do(func() {
		if self.current().agentId == agentId {
			if agentId != "" && self.isOpen {
				self.agentReads.ask(false)
			}
			return
		}
		self.show(agentId)
	})
}

func (self *SidecarBotRunViewController) show(agentId string) {
	self.sessionGeneration += 1
	self.costs.drop()
	self.change(func(state *sidecarBotRunState) {
		state.agentId = agentId
		state.session = nil
		state.ended = false
		state.sendingMode = SidecarBotSendNone
		state.notice = SidecarBotRunNotice{}
		state.change = nil
		state.compact = nil
		state.acts.leave()
		if agentId != "" {
			// they were for the session that started
			state.next = SidecarBotRunNext{TaskId: state.next.TaskId}
		}
	})
	if agentId != "" && self.isOpen {
		self.agentReads.ask(false)
	}
}

// The task type the next session is for, a SidecarModelTask* value, as the model picker leaves it.
func (self *SidecarBotRunViewController) SetTask(taskId string) {
	self.do(func() {
		if taskId == "" {
			taskId = sidecarBotTaskChat
		}
		self.change(func(state *sidecarBotRunState) { state.next.TaskId = taskId })
		if self.isOpen {
			self.modelReads.ask(false)
		}
	})
}

// A model that goes on where the next session's own fails, "" for none.
func (self *SidecarBotRunViewController) SetFallback(model string) {
	self.do(func() { self.change(func(state *sidecarBotRunState) { state.next.Fallback = model }) })
}

// Whether the next session makes one attempt at a time.
func (self *SidecarBotRunViewController) SetSingleAttempt(singleAttempt bool) {
	self.do(func() { self.change(func(state *sidecarBotRunState) { state.next.SingleAttempt = singleAttempt }) })
}

// -- the composer

// Keeps what the composer's field has. The state changes only with what it means, so typing draws nothing.
func (self *SidecarBotRunViewController) SetDraft(text string) {
	self.do(func() { self.keepDraft(text) })
}

func (self *SidecarBotRunViewController) heldDraft() string {
	self.draftLock.Lock()
	defer self.draftLock.Unlock()
	return self.draft
}

func (self *SidecarBotRunViewController) holdDraft(text string) {
	self.draftLock.Lock()
	defer self.draftLock.Unlock()
	self.draft = text
}

func (self *SidecarBotRunViewController) keepDraft(text string) {
	if text == self.heldDraft() || !self.checkMember() {
		return
	}
	self.holdDraft(text)
	self.change(func(state *sidecarBotRunState) {
		self.meanDraft(state, text)
		if state.notice.Id != SidecarBotNoticeNextModel {
			state.notice = SidecarBotRunNotice{}
		}
	})
}

func (self *SidecarBotRunViewController) meanDraft(state *sidecarBotRunState, text string) {
	trimmed := strings.TrimSpace(text)
	state.hasDraft = trimmed != ""
	state.draftOver = int64(max(0, len(trimmed)-self.settings.MessageByteCount))
	state.commands = strings.Join(sidecarBotCommandsOf(text), " ")
}

// Empties the composer's field.
func (self *SidecarBotRunViewController) clearDraft() {
	self.holdDraft("")
	self.change(func(state *sidecarBotRunState) {
		state.draftVersion += 1
		self.meanDraft(state, "")
	})
}

// The commands that a text can become while its first word is typed.
func sidecarBotCommandsOf(text string) []string {
	word, ok := strings.CutPrefix(strings.TrimLeft(text, " \n\t"), "/")
	if !ok || strings.ContainsFunc(word, unicode.IsSpace) {
		return nil
	}
	commands := []string{}
	for _, command := range sidecarBotCommands() {
		if strings.HasPrefix(command, strings.ToLower(word)) {
			commands = append(commands, command)
		}
	}
	return commands
}

// The command a text is, with the words after it, "" for a message: a slash alone is one.
func sidecarBotCommandOf(text string) (command string, words string) {
	rest, ok := strings.CutPrefix(text, "/")
	if !ok || rest == "" || unicode.IsSpace([]rune(rest)[0]) {
		return "", ""
	}
	if i := strings.IndexFunc(rest, unicode.IsSpace); 0 <= i {
		return rest[:i], strings.TrimSpace(rest[i:])
	}
	return rest, ""
}

// Sends what the composer holds: it starts a session, goes to the one that is idle, or steers the one that works. A
// command is done here and goes to no model.
func (self *SidecarBotRunViewController) Send() {
	self.do(func() { self.deliver(false) })
}

// Sends it to be taken after all the work the agent has.
func (self *SidecarBotRunViewController) Queue() {
	self.do(func() { self.deliver(true) })
}

// Has a session that was cut off go on, with words: an ordinary message of the person's in their own language, such as
// "Go on". What the composer holds stays.
func (self *SidecarBotRunViewController) GoOn(words string) {
	self.do(func() {
		words = strings.TrimSpace(words)
		if words == "" || !self.isOpen || !self.current().canGoOn() {
			return
		}
		self.sendText(SidecarBotSendPrompt, words, func() {})
	})
}

func (self *SidecarBotRunViewController) deliver(queued bool) {
	state := self.current()
	sent := self.heldDraft()
	text := strings.TrimSpace(sent)
	if text == "" || !self.isOpen || state.sendingMode != SidecarBotSendNone {
		return
	}
	if command, words := sidecarBotCommandOf(text); command != "" {
		if !slices.Contains(sidecarBotCommands(), strings.ToLower(command)) {
			self.say(SidecarBotNoticeUnknownCommand, "/"+command)
			return
		}
		self.clearDraft()
		self.runCommand(strings.ToLower(command), words)
		return
	}
	if !state.canSend() {
		return
	}
	mode := SidecarBotSendPrompt
	switch {
	case state.agentId == "":
		mode = SidecarBotSendStart
	case state.isRunning() && queued:
		mode = SidecarBotSendQueue
	case state.isRunning():
		mode = SidecarBotSendSteer
	}
	self.sendText(mode, text, func() {
		if self.heldDraft() == sent {
			self.clearDraft()
		}
	})
}

// Sends text to the session shown, or starts one with it. taken runs once it was taken.
func (self *SidecarBotRunViewController) sendText(mode string, text string, taken func()) {
	state := self.current()
	self.change(func(state *sidecarBotRunState) {
		state.sendingMode = mode
		state.notice = SidecarBotRunNotice{}
	})
	agentId := state.agentId
	spec := &sidecarBotRunSpec{
		model:         state.next.Model,
		task:          state.next.TaskId,
		fallback:      state.next.Fallback,
		singleAttempt: state.next.SingleAttempt,
	}
	sessionGeneration := self.sessionGeneration
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
		if mode == SidecarBotSendStart {
			return self.source.start(ctx, spec, text)
		}
		return agentId, self.source.send(ctx, agentId, mode, text)
	}, func(agentId string, err error) {
		if err == nil {
			taken()
		}
		if sessionGeneration != self.sessionGeneration {
			// the person looks at another session now
			return
		}
		started := mode == SidecarBotSendStart && agentId != ""
		if started {
			// it reads the agents
			self.show(agentId)
		}
		self.change(func(state *sidecarBotRunState) { state.sendingMode = SidecarBotSendNone })
		if err != nil {
			self.sayFailed(err)
		}
		if self.isOpen && !started {
			self.agentReads.ask(false)
		}
	})
}

func (self *SidecarBotRunViewController) say(id string, text string) {
	self.change(func(state *sidecarBotRunState) { state.notice = SidecarBotRunNotice{Id: id, Text: text} })
}

func (self *SidecarBotRunViewController) sayFailed(err error) {
	switch {
	case errors.Is(err, errSidecarBotRunUnsure):
		self.say(SidecarBotNoticeSendUnsure, "")
	case sidecarIsOffline(err):
		self.say(SidecarBotNoticeSendOffline, "")
	default:
		self.change(func(state *sidecarBotRunState) {
			state.notice = SidecarBotRunNotice{Id: SidecarBotNoticeSendFailed, Text: sidecarBotErrorText(err), FailedId: sidecarBotFailedIdOf(err)}
		})
	}
}

// See SidecarBotFailedNotReady and the others.
func sidecarBotFailedIdOf(err error) string {
	switch {
	case errors.Is(err, sidecar.ErrHarnessConfigNoVault):
		return SidecarBotFailedNoVault
	case errors.Is(err, sidecar.ErrHarnessConfigUnavailable):
		return SidecarBotFailedNotReady
	case errors.Is(err, sidecar.ErrHarnessNothingToCompact):
		return SidecarBotFailedNothingToCompact
	case errors.Is(err, sidecar.ErrInferPickRequired):
		return SidecarBotFailedPickModel
	}
	return ""
}

// The core's own words for why it refused.
func sidecarBotErrorText(err error) string {
	return sidecarShownText(err.Error())
}

func (self *SidecarBotRunViewController) DismissNotice() {
	self.do(func() { self.say("", "") })
}

// Ends the agent's turn. What it did stays.
func (self *SidecarBotRunViewController) StopTurn() {
	self.do(func() {
		state := self.current()
		if !state.isRunning() || self.isStopping {
			return
		}
		self.isStopping = true
		agentId := state.agentId
		sidecarViewSend(self.sidecarView, &self.stops, func(ctx context.Context) (bool, error) {
			return true, self.source.stop(ctx, agentId)
		}, func(_ bool, err error) {
			self.isStopping = false
			if err != nil && self.current().agentId == agentId {
				self.say(SidecarBotNoticeStopFailed, "")
			}
			if self.isOpen {
				self.agentReads.ask(false)
			}
		})
	})
}

// Does a command that was picked rather than typed. What the composer holds of it goes.
func (self *SidecarBotRunViewController) RunCommand(command string) {
	self.do(func() {
		if !slices.Contains(sidecarBotCommands(), command) || !self.isOpen {
			return
		}
		if sidecarBotCommandsOf(self.heldDraft()) != nil {
			self.clearDraft()
		}
		self.runCommand(command, "")
	})
}

func (self *SidecarBotRunViewController) runCommand(command string, words string) {
	switch command {
	case SidecarBotCommandNew:
		self.show("")
	case SidecarBotCommandCompact:
		self.openCompact(words)
	case SidecarBotCommandModel:
		if words != "" {
			self.choose(words)
			return
		}
		fallthrough
	default:
		if command == SidecarBotCommandOpen && words != "" {
			command = SidecarBotOpenFile
		}
		self.change(func(state *sidecarBotRunState) { state.open = SidecarBotRunOpen{Id: command, Text: words} })
	}
}

// The app opened the screen that Open asked for.
func (self *SidecarBotRunViewController) ScreenOpened() {
	self.do(func() { self.change(func(state *sidecarBotRunState) { state.open = SidecarBotRunOpen{} }) })
}

// -- the model

// Picks the model of the next session, or shows what a change of this one's costs, which ConfirmModel makes.
func (self *SidecarBotRunViewController) ChooseModel(name string) {
	self.do(func() { self.choose(name) })
}

// Picks the model on this device that is offered in place of an attached session, once the models say again that it can
// run. It sends nothing.
func (self *SidecarBotRunViewController) ChooseLocalModel(name string) {
	self.do(func() {
		state := self.current()
		if name == "" || !self.isOpen || state.sendingMode != SidecarBotSendNone ||
			state.holdReason() == SidecarBotHoldNone || state.models.localOffer() != name {
			return
		}
		self.wantedModel = name
		self.modelReads.ask(true)
	})
}

func (self *SidecarBotRunViewController) choose(name string) {
	state := self.current()
	entry := state.models.entry(name)
	if sidecarBotAttachedName(name) || entry != nil && (entry.attached || !entry.usable) || state.models != nil && entry == nil {
		self.say(SidecarBotNoticeUnknownModel, name)
		return
	}
	if entry != nil && !strings.Contains(name, "+") && !slices.Contains(entry.names, name) {
		name = entry.name
	}
	if state.agentId == "" || state.ended {
		self.change(func(state *sidecarBotRunState) { state.next.Model = name })
		self.say(SidecarBotNoticeNextModel, name)
		return
	}
	if change := state.change; change != nil && (change.State == SidecarBotModelChangeChanging || change.State == SidecarBotModelChangeReading && change.ToModel == name) {
		return
	}
	if name == state.modelName() {
		self.costs.drop()
		self.change(func(state *sidecarBotRunState) { state.change = nil })
		return
	}
	self.setChange(func(change *SidecarBotRunModelChange) {
		from := state.modelName()
		*change = SidecarBotRunModelChange{
			State: SidecarBotModelChangeReading, FromModel: from, ToModel: name,
			FromModelName: state.models.entry(from).shortNameOf(from), ToModelName: state.models.entry(name).shortNameOf(name),
		}
	})
	agentId := state.agentId
	sidecarViewAsk(self.sidecarView, &self.costs, func(ctx context.Context) (*sidecarBotRunSwitch, error) {
		return self.source.switchCost(ctx, agentId, name)
	}, func(cost *sidecarBotRunSwitch, err error) {
		if err == nil && (cost == nil || cost.toModel != name) {
			// a price for something else is none
			err = &sidecarReadError{}
		}
		if err != nil {
			self.failChange(err)
			return
		}
		self.setChange(func(change *SidecarBotRunModelChange) {
			change.State = SidecarBotModelChangeReady
			change.FromModel = cost.fromModel
			change.ContextTokens = cost.contextTokens
			change.CachedPercent = cost.cachedPercent
			change.WriteNanoUsd = cost.writeNanoUsd
			change.ReadNanoUsd = cost.readNanoUsd
		})
	})
}

func (self *SidecarBotRunViewController) setChange(set func(change *SidecarBotRunModelChange)) {
	self.changeVersion += 1
	self.change(func(state *sidecarBotRunState) {
		next := SidecarBotRunModelChange{}
		if state.change != nil {
			next = *state.change
		}
		set(&next)
		next.Version = self.changeVersion
		state.change = &next
	})
}

func (self *SidecarBotRunViewController) failChange(err error) {
	self.setChange(func(change *SidecarBotRunModelChange) {
		change.State = SidecarBotModelChangeFailed
		change.Offline = sidecarIsOffline(err)
		change.FailedId, change.FailedText = "", ""
		var readError *sidecarReadError
		if !change.Offline && !errors.As(err, &readError) {
			change.FailedId, change.FailedText = sidecarBotFailedIdOf(err), sidecarBotErrorText(err)
		}
	})
}

// Changes the session's model, at the cost that was shown.
func (self *SidecarBotRunViewController) ConfirmModel(version int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.Version != version || change.State != SidecarBotModelChangeReady || state.ended {
			return
		}
		if change.FromModel != state.modelName() {
			// it was another model's cost
			self.change(func(state *sidecarBotRunState) { state.change = nil })
			self.choose(change.ToModel)
			return
		}
		self.setChange(func(change *SidecarBotRunModelChange) { change.State = SidecarBotModelChangeChanging })
		agentId := state.agentId
		sessionGeneration := self.sessionGeneration
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.setModel(ctx, agentId, change.ToModel)
		}, func(_ bool, err error) {
			if sessionGeneration != self.sessionGeneration {
				return
			}
			if err != nil {
				self.failChange(err)
			} else {
				self.change(func(state *sidecarBotRunState) { state.change = nil })
			}
			if self.isOpen {
				self.agentReads.ask(false)
			}
		})
	})
}

// Leaves the model as it is. A change that is on its way goes on.
func (self *SidecarBotRunViewController) CancelModel() {
	self.do(func() {
		if change := self.current().change; change == nil || change.State == SidecarBotModelChangeChanging {
			return
		}
		self.costs.drop()
		self.change(func(state *sidecarBotRunState) { state.change = nil })
	})
}

// -- the compaction

// Shows what the session's context holds, before Compact.
func (self *SidecarBotRunViewController) OpenCompact() {
	self.do(func() { self.openCompact("") })
}

func (self *SidecarBotRunViewController) openCompact(focus string) {
	state := self.current()
	if state.agentId == "" || state.ended || !self.isOpen {
		self.say(SidecarBotNoticeNoSession, "")
		return
	}
	if state.compact != nil {
		return
	}
	self.change(func(state *sidecarBotRunState) { state.compact = &sidecarBotRunCompactState{focus: focus} })
	self.agentReads.ask(false)
}

// Closes it. A compaction that is on its way goes on, and the thread shows it.
func (self *SidecarBotRunViewController) CloseCompact() {
	self.do(func() { self.change(func(state *sidecarBotRunState) { state.compact = nil }) })
}

// Compacts the session's context now. focus is what its summary is to keep, "" for no more than usual.
func (self *SidecarBotRunViewController) Compact(focus string) {
	self.do(func() {
		state := self.current()
		if shown := state.shownCompact(); shown == nil || shown.State != SidecarBotCompactReady || self.isCompacting {
			return
		}
		self.isCompacting = true
		self.change(func(state *sidecarBotRunState) {
			state.compact = &sidecarBotRunCompactState{focus: focus, compacting: true}
		})
		agentId := state.agentId
		sidecarViewSend(self.sidecarView, &self.compacts, func(ctx context.Context) (bool, error) {
			return true, self.source.compact(ctx, agentId, strings.TrimSpace(focus))
		}, func(_ bool, err error) {
			self.isCompacting = false
			if self.isOpen {
				self.agentReads.ask(false)
			}
			if self.current().agentId != agentId {
				return
			}
			self.change(func(state *sidecarBotRunState) {
				if state.compact == nil || !state.compact.compacting {
					return
				}
				if err == nil {
					state.compact = nil
					return
				}
				failed := &sidecarBotRunCompactState{focus: focus, failed: true, offline: sidecarIsOffline(err)}
				if !failed.offline {
					failed.failedId, failed.failedText = sidecarBotFailedIdOf(err), sidecarBotErrorText(err)
				}
				state.compact = failed
			})
		})
	})
}

// -- the first result

// Asks whether the first result of a run may be told. What said so was a hint, and the run's own card decides.
func (self *SidecarBotRunViewController) askFirstPass(agentId string, runId string) {
	firstPass := SidecarBotRunFirstPass{AgentId: agentId, RunId: runId}
	if agentId == "" || runId == "" || self.firstPassTold[firstPass] || self.firstPassAsks[firstPass] != nil {
		return
	}
	asks := &sidecarViewAsks{}
	self.firstPassAsks[firstPass] = asks
	sidecarViewAsk(self.sidecarView, asks, func(ctx context.Context) (bool, error) {
		return self.source.firstPass(ctx, agentId, runId)
	}, func(ready bool, err error) {
		delete(self.firstPassAsks, firstPass)
		if err != nil || !ready || self.firstPassTold[firstPass] {
			return
		}
		self.firstPassTold[firstPass] = true
		self.change(func(state *sidecarBotRunState) {
			state.firstPasses = append(slices.Clone(state.firstPasses), firstPass)
		})
	})
}

// The person was notified of the first result, or did not want to be.
func (self *SidecarBotRunViewController) FirstPassTold(agentId string, runId string) {
	agentId = idTextOf(agentId)
	runId = idTextOf(runId)
	self.do(func() {
		self.change(func(state *sidecarBotRunState) {
			state.firstPasses = slices.DeleteFunc(slices.Clone(state.firstPasses), func(firstPass SidecarBotRunFirstPass) bool {
				return firstPass.AgentId == agentId && firstPass.RunId == runId
			})
			if len(state.firstPasses) == 0 {
				state.firstPasses = nil
			}
		})
	})
}
