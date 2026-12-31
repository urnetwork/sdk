//go:build !ios_extension && !js

// The Harness for the apps (DESIGN-COMPUTE §15.3, §7.6, §7.4; HARN-M11-10): SidecarHarness, the common view controller
// the bot tab binds (DESIGN-UI.md's T1, the run as a terminal with its pills; T5's feed of agents; T8's agent card), over
// the Sidecar's Harness in process, or, on the remote backend, over ur daemon's harness methods (the root's
// harness_daemon.go, the ones `ur harness` calls), so a desktop app in remote mode drives the daemon's Harness and both
// answer the same JSON. gomobile-safe: strings, int64, bool, listener interfaces and JSON.
//
//	NewHarness(settingsJson)  {workspace_directory, mobile, foreground}: the app's cache directory, whether it is a
//	                          phone, and whether it starts in the foreground, set as the Harness's host (HarnessHost)
//	NewAgent(specJson)        {name or first_words, model, hedge, tools, instructions, budget {day, month, run} in USD}: the agent's id;
//	                          remote: harness.agent
//	Prompt, Steer, FollowUp   the person's text from the app's UI, with the person's origin; remote: harness.prompt,
//	                          confirmed, its mode prompt, steer or follow_up
//	Abort, SetModel, Close    the turn ended; the next call's model, which passes §6.4's checks; the agent's run closed
//	                          for good, its card staying (§20.7); remote: harness.prompt mode abort, harness.agent with
//	                          model, harness.close
//	ModelSwitchCost(id, m)    what switching the agent's run to m costs its cache now, which a person's switch shows
//	                          before SetModel applies it (DESIGN-SECOND-PASS.md entry 25 §50.6, D-CACHE-29); remote:
//	                          harness.model_switch without confirm
//	Agents()                  the bot tab's state: each open agent's id, name, model, run, whether it is at work, whether
//	                          its run read untrusted content and its context's size; remote: harness.agents
//	AddListener(listener)     each agent's §7.6 events as JSON strings (OnEvent), text deltas batched to EventRate a
//	                          second per agent; while a listener is added the person is attached to the agents' runs,
//	                          so a run may ask them; remote: a long poll of harness.events per agent
//	RespondUi(id, json)       a select's, confirm's or input's answer, {value, confirmed, cancelled}; a disclosure only
//	                          declined, never acknowledged (§2.8): its acknowledgment is AckDisclosure's, the person's
//	                          own act after the app showed its whole text; remote: harness.respond_ui
//	Compact(id, instructions) the context compacted now, while the agent is idle (T11), answering once its summary is in
//	                          place, however long the model works; compaction_start, compaction_end and Agents' run
//	                          activity show it meanwhile, Abort stops it, and a second Compact joins it; remote:
//	                          harness.compact, asked again while its reply says that the compaction still runs
//	SetForeground(on)         the app's lifecycle: agents answer only in the foreground, pause at an item boundary
//	                          when the app leaves, and take up from where they left when it comes back (§6.5, §20.7)
//
// A listener is never called with a lock held, each on a goroutine of its own, so a slow or panicking listener holds no
// loop and no other listener. Text that waits for it is joined and never dropped; past EventSubscriberBufferCount events
// or EventSubscriberByteCount bytes of what cannot be joined it is told of the gap by a view_gap event and goes on
// (sidecar_harness_watch.go). An irreducible Work overflow ends only its delivery generation after any owned
// poll channel is closed. keep: false details are held in memory only: nothing here writes an event to the
// app's storage. Attach, Harnesses, Manage, Launch, Watch, Unmanage, Runs and Continue are HARN-M14's and CTXH's.
//
// Nothing here runs in the VPN extension or on the js leg. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The daemon's harness methods and modes, as harness_daemon.go names them; TestSidecarHarnessControlWireMatchesTheDaemon
// holds them to that source on the legs that build it.
const (
	sidecarControlMethodHarnessAgent     = "harness.agent"
	sidecarControlMethodHarnessPrompt    = "harness.prompt"
	sidecarControlMethodHarnessEvents    = "harness.events"
	sidecarControlMethodHarnessRespondUi = "harness.respond_ui"
	sidecarControlMethodHarnessClose     = "harness.close"
	// what a model switch costs the run's cache, asked without confirm so it changes nothing
	sidecarControlMethodHarnessModelSwitch = "harness.model_switch"

	sidecarHarnessModePrompt   = "prompt"
	sidecarHarnessModeSteer    = "steer"
	sidecarHarnessModeFollowUp = "follow_up"
	sidecarHarnessModeAbort    = "abort"
)

var (
	// A response that acknowledges a disclosure: only AckDisclosure does, the person's own act (§2.8).
	errSidecarHarnessAcknowledge = errors.New("harness: a disclosure is acknowledged only by the person's own act, AckDisclosure")
	// What the remote backend answers for a method ur daemon's harness methods do not serve yet.
	errSidecarHarnessRemoteUnbuilt = errors.New("harness: the daemon's harness methods do not take this yet")
)

// One Harness and its agents. Safe for concurrent use.
type SidecarHarness struct {
	managed *sidecarManagedHarnesses
	// the Sidecar's ctx and backends, which its methods call
	args     *sidecarComputeArgs
	settings *sidecar.HarnessSettings
	clock    sidecar.Clock
	host     *sidecarHarnessHost
	// in process: the Sidecar's Harness, nil on the remote backend
	harness *sidecar.Harness
	// the runs' history, continue and storage (sidecar_harness_history.go, sidecar_harness_runs.go): nil takes the
	// Sidecar's in process or the daemon's methods remotely; a test's where it sets one
	history sidecarHarnessHistory

	// Serializes first/last listening, overflow, and remote agent removal.
	// Never holds stateLock through a poll or batcher close.
	listenLock sync.Mutex

	stateLock sync.Mutex
	listening *sidecarHarnessListening
	// the app's listeners and the sdk's own watches
	listeners map[int]*sidecarHarnessWatch
	nextId    int
	// removes the Harness subscription the listeners take, nil while none is added
	unsubscribe func()
	// each agent's detach from its run's attachment, while a listener is added
	agentIdDetaches map[sidecar.Id]func()
	// the agents this view made or reached on the remote backend, and each one's poll
	remoteAgents     map[string]*sidecarControlHarnessAgentReply
	remoteAgentStops map[string]func()
	// Remote calls that can publish an agent but have not yet published their reply.
	remoteAgentPublications map[*sidecarHarnessAgentPublication]struct{}
	// each pending ui request's agent, for the remote backend's respond_ui
	requestIdAgents map[string]string
}

// One listener generation, captured by both ends of its event pipeline.
type sidecarHarnessListening struct {
	batcher *sidecar.HarnessEventBatcher
	// Added only while this generation is active. Cancellation is nonblocking,
	// including for a daemon call that returns after the generation retires.
	remotePolls sync.WaitGroup
}

// A Harness's events, each one of §7.6's typed events as JSON.
type SidecarHarnessListener interface {
	OnEvent(eventJson string)
}

// What NewHarness's settings name.
type sidecarHarnessSettings struct {
	// The app's cache directory, where local agents' workspaces are made; empty for the OS's temp directory.
	WorkspaceDirectory string `json:"workspace_directory,omitempty"`
	// Whether the app is a phone, whose workspace cap is the phone's.
	Mobile bool `json:"mobile,omitempty"`
	// Whether the app starts in the foreground; omitted reads true.
	Foreground *bool `json:"foreground,omitempty"`
}

// The app's host as the root reads it: its directory, whether it is a phone, and its foreground, which SetForeground
// moves.
type sidecarHarnessHost struct {
	workspaceDirectory string
	mobile             bool
	// The device's IANA zone, as the app told it. Nil or "" where it is not known.
	timeZone func() string

	stateLock  sync.Mutex
	foreground bool
	// A Sidecar-wide background report takes precedence over a Harness screen's report.
	appBackground bool
	// the OS lets the app work on after its person left it, and its own models too (sidecar_app_host_work.go)
	worksOn, ownModelsWorkOn bool
}

// The app's cache directory.
func (self *sidecarHarnessHost) WorkspaceDirectory() string {
	return self.workspaceDirectory
}

// Whether the app is a phone.
func (self *sidecarHarnessHost) Mobile() bool {
	return self.mobile
}

// Whether the app is in the foreground now, or works on.
func (self *sidecarHarnessHost) Foreground() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.foreground || self.worksOn
}

// See sidecar.HarnessModelHost.
func (self *sidecarHarnessHost) OwnModelsRun() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.foreground || self.worksOn && self.ownModelsWorkOn
}

// The zone the person's phone shows, which Go itself can't read there. A name this build has no rules for is unknown.
func (self *sidecarHarnessHost) TimeZone() *time.Location {
	if self.timeZone == nil {
		return nil
	}
	name := self.timeZone()
	if name == "" {
		return nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return zone
}

var _ sidecar.HarnessHost = (*sidecarHarnessHost)(nil)
var _ sidecar.HarnessModelHost = (*sidecarHarnessHost)(nil)
var _ sidecar.HarnessZoneHost = (*sidecarHarnessHost)(nil)

// A Harness on args with settingsJson's settings: the Sidecar's own Harness in process, its host set to the app's, or
// the daemon's on the remote backend.
func newSidecarHarness(args *sidecarComputeArgs, settingsJson string) (*SidecarHarness, error) {
	settings := &sidecarHarnessSettings{}
	if err := sidecarComputeDecode(settingsJson, settings); err != nil {
		return nil, errSidecarHarnessRequest
	}
	host := &sidecarHarnessHost{workspaceDirectory: settings.WorkspaceDirectory, mobile: settings.Mobile, timeZone: args.timeZone, foreground: true}
	if settings.Foreground != nil {
		host.foreground = *settings.Foreground
	}
	if args.foreground != nil {
		host.foreground = *args.foreground
		host.appBackground = !*args.foreground
	}
	switch {
	case args.local != nil:
		harness, err := args.local.Harness()
		if err != nil {
			return nil, err
		}
		return newSidecarHarnessOver(args, harness, host, nil), nil
	case args.remote != nil:
		return newSidecarHarnessOver(args, nil, host, nil), nil
	}
	return nil, errSidecarHarnessNoCore
}

// A view over harness, nil on the remote backend, its events batched on clock (nil for real time).
func newSidecarHarnessOver(args *sidecarComputeArgs, harness *sidecar.Harness, host *sidecarHarnessHost, clock sidecar.Clock) *SidecarHarness {
	settings := sidecar.DefaultHarnessSettings()
	if harness != nil {
		settings = harness.Settings()
		harness.SetHost(host)
	}
	if clock == nil {
		clock = sidecar.RealClock{}
	}
	self := &SidecarHarness{
		args:             args,
		settings:         settings,
		clock:            clock,
		host:             host,
		harness:          harness,
		listeners:        map[int]*sidecarHarnessWatch{},
		agentIdDetaches:  map[sidecar.Id]func(){},
		remoteAgents:     map[string]*sidecarControlHarnessAgentReply{},
		remoteAgentStops: map[string]func(){},
		requestIdAgents:  map[string]string{},
	}
	return self
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarHarness) ctx() context.Context {
	if self.args != nil && self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// The local agent of agentId.
func (self *SidecarHarness) agent(agentId string) (sidecar.HarnessAgent, error) {
	id, err := sidecar.ParseId(agentId)
	if err != nil {
		return nil, errSidecarHarnessAgent
	}
	agent, ok := self.harness.Agent(id)
	if !ok {
		return nil, errSidecarHarnessAgent
	}
	return agent, nil
}

// NewAgent's spec.
type sidecarHarnessAgentSpec struct {
	Task                    string               `json:"task,omitempty"`
	Hedge                   sidecar.HarnessHedge `json:"hedge,omitempty"`
	SingleAttempt           bool                 `json:"single_attempt,omitempty"`
	PlanFirst               bool                 `json:"plan_first,omitempty"`
	Mentor                  string               `json:"mentor,omitempty"`
	MentorLabelAcknowledged bool                 `json:"mentor_label_acknowledged,omitempty"`
	Fallback                string               `json:"fallback,omitempty"`
	Name                    string               `json:"name,omitempty"`
	FirstWords              string               `json:"first_words,omitempty"`
	Model                   string               `json:"model"`
	Tools                   []string             `json:"tools,omitempty"`
	Instructions            string               `json:"instructions,omitempty"`
	Budget                  *struct {
		Day   float64 `json:"day,omitempty"`
		Month float64 `json:"month,omitempty"`
		Run   float64 `json:"run,omitempty"`
	} `json:"budget,omitempty"`
}

// What the daemon opens the agent with. It takes a budget for the agent's run, to the cent, and none for a day or a
// month, so a spec that names one is refused rather than opened without it.
func (self *sidecarHarnessAgentSpec) remoteParams(network string) (*sidecarControlHarnessAgentParams, error) {
	params := &sidecarControlHarnessAgentParams{Task: self.Task, Hedge: self.Hedge, Network: network, Name: self.Name, FirstWords: self.FirstWords, Model: self.Model,
		SingleAttempt: self.SingleAttempt, PlanFirst: self.PlanFirst, Mentor: self.Mentor, MentorLabelAcknowledged: self.MentorLabelAcknowledged,
		Fallback: self.Fallback, Tools: self.Tools, Instructions: self.Instructions}
	if self.Budget != nil {
		if self.Budget.Day != 0 || self.Budget.Month != 0 || self.Budget.Run < 0 {
			return nil, errSidecarHarnessRequest
		}
		if 0 < self.Budget.Run {
			// the daemon refuses a part of a cent
			params.RunBudgetUsd = strconv.FormatFloat(self.Budget.Run, 'f', -1, 64)
		}
	}
	return params, nil
}

// USD as nano-USD, rounded down; 0 for none.
func sidecarHarnessNanoUsd(usd float64) uint64 {
	if !(0 < usd) {
		return 0
	}
	return uint64(usd * 1e9)
}

// Starts an agent on specJson's spec and answers its id.
func (self *SidecarHarness) NewAgent(specJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		spec := &sidecarHarnessAgentSpec{}
		if err := sidecarComputeDecode(specJson, spec); err != nil {
			return "", errSidecarHarnessRequest
		}
		if self.harness == nil {
			params, err := spec.remoteParams(self.network())
			if err != nil {
				return "", err
			}
			publication := self.beginRemoteAgentPublication()
			defer self.endRemoteAgentPublication(publication)
			reply := &sidecarControlHarnessAgentReply{}
			// it may wait for a key to reach the daemon's log, or for the person at the daemon's prompt, and goes on without
			// the app: asked again, it opens a second agent
			if err := sidecarConfigSaveApart(self.ctx(), self.remote(), sidecarControlMethodHarnessAgent, params, reply); err != nil {
				return "", err
			}
			if !self.addRemoteAgent(reply, publication, true) {
				return "", errSidecarHarnessAgent
			}
			return reply.Agent, nil
		}
		agentSpec := &sidecar.HarnessAgentSpec{Task: spec.Task, Hedge: spec.Hedge, Name: spec.Name, FirstWords: spec.FirstWords, Model: spec.Model, SingleAttempt: spec.SingleAttempt, PlanFirst: spec.PlanFirst, Mentor: spec.Mentor, MentorLabelAcknowledged: spec.MentorLabelAcknowledged, Fallback: spec.Fallback, Tools: spec.Tools, Instructions: spec.Instructions}
		if spec.Budget != nil {
			agentSpec.Budget = &sidecar.HarnessBudget{Id: sidecar.NewId(), DayNanoUsd: sidecarHarnessNanoUsd(spec.Budget.Day),
				MonthNanoUsd: sidecarHarnessNanoUsd(spec.Budget.Month), RunNanoUsd: sidecarHarnessNanoUsd(spec.Budget.Run)}
		}
		agent, err := self.harness.NewAgent(self.ctx(), agentSpec)
		if err != nil {
			return "", err
		}
		self.attachWhileListened(agent)
		return agent.Id().String(), nil
	})
}

// The person's prompt to agentId. Only an explicitly joined session
// queues a busy prompt as an ordinary follow-up.
func (self *SidecarHarness) Prompt(agentId string, text string) error {
	agentId = idTextOf(agentId)
	return traceWithError(func() error {
		return self.send(agentId, text, sidecarHarnessModePrompt)
	})
}

// The person's text for agentId, delivered after its current turn.
func (self *SidecarHarness) Steer(agentId string, text string) error {
	agentId = idTextOf(agentId)
	return traceWithError(func() error {
		return self.send(agentId, text, sidecarHarnessModeSteer)
	})
}

// The person's text for agentId, delivered once it has no more work.
func (self *SidecarHarness) FollowUp(agentId string, text string) error {
	agentId = idTextOf(agentId)
	return traceWithError(func() error {
		return self.send(agentId, text, sidecarHarnessModeFollowUp)
	})
}

// Prompt, Steer and FollowUp: the person's origin, the app's UI being the person's input (§7.10's origins).
func (self *SidecarHarness) send(agentId string, text string, mode string) error {
	if known, err := self.sendManaged(agentId, mode, text); known {
		return err
	}
	if self.harness == nil {
		params := &sidecarControlHarnessPromptParams{Network: self.network(), Agent: agentId, Text: text, Mode: mode}
		return self.remote().call(self.ctx(), sidecarControlMethodHarnessPrompt, params, true, &json.RawMessage{})
	}
	agent, err := self.agent(agentId)
	if err != nil {
		return err
	}
	origin := sidecar.HarnessPersonOrigin()
	switch mode {
	case sidecarHarnessModeSteer:
		return agent.SteerAs(self.ctx(), origin, text)
	case sidecarHarnessModeFollowUp:
		return agent.FollowUpAs(self.ctx(), origin, text)
	}
	return agent.PromptAs(self.ctx(), origin, text, nil)
}

// Ends agentId's turn and the work of the agents it launched: each run settles aborted, one that is paused too. The
// run's own end says that it stopped.
func (self *SidecarHarness) Abort(agentId string) {
	agentId = idTextOf(agentId)
	trace(func() {
		self.abort(agentId)
	})
}

// Abort, with an error where the stop did not reach the agent or its device did not say that it stands.
func (self *SidecarHarness) abort(agentId string) error {
	if known, err := self.sendManaged(agentId, sidecarHarnessModeAbort, ""); known {
		return err
	}
	if self.harness == nil {
		params := &sidecarControlHarnessPromptParams{Network: self.network(), Agent: agentId, Mode: sidecarHarnessModeAbort}
		return self.remote().call(self.ctx(), sidecarControlMethodHarnessPrompt, params, true, &json.RawMessage{})
	}
	agent, err := self.agent(agentId)
	if err != nil {
		return err
	}
	agent.AbortAs(sidecar.HarnessPersonOrigin())
	return nil
}

// Takes model at agentId's next call, which passes §6.4's checks, a none model's disclosure among them.
func (self *SidecarHarness) SetModel(agentId string, model string) error {
	agentId = idTextOf(agentId)
	return traceWithError(func() error {
		if self.managedId(agentId) {
			return errSidecarHarnessAgent
		}
		if self.harness == nil {
			publication := self.beginRemoteAgentPublication()
			defer self.endRemoteAgentPublication(publication)
			reply := &sidecarControlHarnessAgentReply{}
			params := &sidecarControlHarnessAgentParams{Network: self.network(), Agent: agentId, Model: model}
			if err := self.remote().call(self.ctx(), sidecarControlMethodHarnessAgent, params, true, reply); err != nil {
				return err
			}
			if !self.addRemoteAgent(reply, publication, false) {
				return errSidecarHarnessAgent
			}
			return nil
		}
		agent, err := self.agent(agentId)
		if err != nil {
			return err
		}
		return agent.SetModel(model)
	})
}

// What switching agentId's run to model would cost its cache now, as JSON: {from, to, context_tokens, cached_percent,
// write_nano_usd, read_nano_usd, pays_from_tokens}, the context the new model writes cold, the run's cached share of its
// input so far, the new model's write of it, the current model's read of it from its cache, and the input still to come
// from which a lower price makes up for the write, left out for a model that costs as much or more
// (DESIGN-SECOND-PASS.md entry 25 §50.6, D-CACHE-29). A person's switch shows it before SetModel applies the change; asking changes nothing. Refused for a
// model the catalog does not name.
func (self *SidecarHarness) ModelSwitchCost(agentId string, model string) (string, error) {
	agentId = idTextOf(agentId)
	return traceWithReturnError(func() (string, error) {
		if self.managedId(agentId) {
			return "", errSidecarHarnessAgent
		}
		var cost *sidecar.HarnessModelSwitchCost
		if self.harness == nil {
			reply := &sidecarControlHarnessModelSwitchReply{}
			params := &sidecarControlHarnessModelSwitchParams{Network: self.network(), Agent: agentId, Model: model}
			if err := self.remote().call(self.ctx(), sidecarControlMethodHarnessModelSwitch, params, true, reply); err != nil {
				return "", err
			}
			if reply.Cost == nil {
				return "", errSidecarHarnessRequest
			}
			cost = reply.Cost
		} else {
			agent, err := self.agent(agentId)
			if err != nil {
				return "", err
			}
			if cost, err = agent.ModelSwitchCost(self.ctx(), model); err != nil {
				return "", err
			}
		}
		encoded, err := json.Marshal(cost)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	})
}

// Closes agentId's run and its leases for good; its card stays (§20.7).
func (self *SidecarHarness) Close(agentId string) error {
	agentId = idTextOf(agentId)
	return traceWithError(func() error {
		if self.managedId(agentId) {
			return errSidecarHarnessAgent
		}
		if self.harness == nil {
			params := &sidecarControlHarnessCloseParams{Network: self.network(), Agent: agentId}
			if err := self.remote().call(self.ctx(), sidecarControlMethodHarnessClose, params, true, &json.RawMessage{}); err != nil {
				return err
			}
			self.removeRemoteAgent(agentId)
			return nil
		}
		agent, err := self.agent(agentId)
		if err != nil {
			return err
		}
		agent.Close()
		self.detach(agent.Id())
		return nil
	})
}

// One agent as Agents names it: what the bot tab's pills, feed and agent card show of it.
type sidecarHarnessAgentState = sidecar.HarnessAgentState

// The agents that are open in this device's bot or its daemon's.
func (self *Sidecar) openAgentStates(ctx context.Context) ([]*sidecar.HarnessAgentState, error) {
	harness := self.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	if harness.harness == nil {
		return harness.remoteAgentStates()
	}
	return harness.harness.AgentStates(ctx), nil
}

// The agents' state, JSON: every open agent of the Harness, its id, name, model, run, whether it is at work, whether
// its run is tainted, and its context's size.
func (self *SidecarHarness) Agents() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.harness == nil {
			states, err := self.remoteAgentStates()
			if err != nil {
				return "", err
			}
			return sidecarHarnessJson(states)
		}
		return sidecarHarnessJson(self.agentStates())
	})
}

// The agents open in this Harness. On the remote backend, the daemon's, or the ones this view knows of where the daemon
// does not answer or is too old to: a view controller reads them with no lock held.
func (self *SidecarHarness) agentStates() []*sidecarHarnessAgentState {
	if self.harness != nil {
		return self.harness.AgentStates(self.ctx())
	}
	if states, err := self.remoteAgentStates(); err == nil {
		return states
	}
	return self.knownAgentStates()
}

// agentStates, and the sessions that wait to go on in this Harness, which a daemon that is too old for it doesn't tell. A session that opens
// meanwhile is in both.
func (self *SidecarHarness) sessionStates() ([]*sidecarHarnessAgentState, []*sidecar.HarnessWaitingRun) {
	if self.harness != nil {
		waiting := self.harness.WaitingRuns()
		return self.agentStates(), waiting
	}
	if states, waiting, err := self.remoteSessionStates(); err == nil {
		return states, waiting
	}
	return self.knownAgentStates(), nil
}

// The agents that this view reached so far.
func (self *SidecarHarness) knownAgentStates() []*sidecarHarnessAgentState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	states := []*sidecarHarnessAgentState{}
	for _, reply := range self.remoteAgents {
		states = append(states, &sidecarHarnessAgentState{
			RunActivity: reply.RunActivity, Task: reply.Task, HarnessSettings: reply.HarnessSettings, Agent: reply.Agent,
			Name: reply.Name, Model: reply.Model, Strength: reply.Strength, Run: reply.Run, Running: reply.Running,
		})
	}
	return states
}

// The daemon's open agents. Each one is reached from here on, so a listener hears it as it hears the agents this view
// made. One that closed while the daemon answered is left out.
func (self *SidecarHarness) remoteAgentStates() ([]*sidecarHarnessAgentState, error) {
	states, _, err := self.remoteSessionStates()
	return states, err
}

// remoteAgentStates, with the sessions that wait to go on in the daemon.
func (self *SidecarHarness) remoteSessionStates() ([]*sidecarHarnessAgentState, []*sidecar.HarnessWaitingRun, error) {
	publication := self.beginRemoteAgentPublication()
	defer self.endRemoteAgentPublication(publication)
	reply := &sidecar.HarnessAgentsReply{}
	params := &sidecar.HarnessAgentsParams{Network: self.network()}
	if err := sidecarRemoteCall(self.ctx(), self.remote(), sidecar.HarnessDaemonMethodAgents, params, true, reply); err != nil {
		return nil, nil, err
	}
	states := []*sidecarHarnessAgentState{}
	for _, state := range reply.Agents {
		if state == nil {
			continue
		}
		agent := &sidecarControlHarnessAgentReply{
			RunActivity: state.RunActivity, Task: state.Task, HarnessSettings: state.HarnessSettings, Agent: state.Agent,
			Name: state.Name, Run: state.Run, Model: state.Model, Strength: state.Strength, Running: state.Running,
		}
		if self.addRemoteAgent(agent, publication, false) {
			states = append(states, state)
		}
	}
	return states, slices.DeleteFunc(reply.Waiting, func(run *sidecar.HarnessWaitingRun) bool { return run == nil }), nil
}

// Compacts agentId's context now, with instructions for its summary, while it is idle (DESIGN-UI.md's T11; §7.4). It
// answers once the summary is in place, for as long as its model works: Abort stops it, and the app going away does not.
// Remote, the calls have a session of their own, so Abort and the other calls go on meanwhile (compactRemote).
func (self *SidecarHarness) Compact(agentId string, instructions string) error {
	agentId = idTextOf(agentId)
	return traceWithError(func() error {
		if self.managedId(agentId) {
			return errSidecarHarnessAgent
		}
		if self.harness == nil {
			return self.compactRemote(agentId, instructions)
		}
		agent, err := self.agent(agentId)
		if err != nil {
			return err
		}
		return agent.Compact(self.ctx(), instructions)
	})
}

// RespondUi's answer.
type sidecarHarnessUiAnswer struct {
	Value     *string `json:"value,omitempty"`
	Confirmed *bool   `json:"confirmed,omitempty"`
	Cancelled bool    `json:"cancelled,omitempty"`
	// refused: a disclosure is acknowledged only by AckDisclosure
	Acknowledged bool `json:"acknowledged,omitempty"`
}

// The person's answer to the ui request requestId: a select's value, a confirm's, an input's, or a cancel, which for a
// disclosure declines it ("Not now"); never an acknowledgment, which is AckDisclosure's alone (§2.8). It saves nothing,
// so the settings that a run waits for are answered with SidecarRunRequestsViewController, which keeps them first.
func (self *SidecarHarness) RespondUi(requestId string, responseJson string) error {
	return traceWithError(func() error {
		answer := &sidecarHarnessUiAnswer{}
		if err := sidecarComputeDecode(responseJson, answer); err != nil {
			return errSidecarHarnessRequest
		}
		if answer.Acknowledged {
			return errSidecarHarnessAcknowledge
		}
		response := &sidecar.HarnessUiResponse{Id: requestId, Value: answer.Value, Confirmed: answer.Confirmed, Cancelled: answer.Cancelled}
		if known, err := self.respondManaged(response); known {
			return err
		}
		if self.harness == nil {
			agentId := func() string {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				return self.requestIdAgents[requestId]
			}()
			params := &sidecarControlHarnessRespondUiParams{Network: self.network(), Agent: agentId, Response: response}
			return self.remote().call(self.ctx(), sidecarControlMethodHarnessRespondUi, params, true, &json.RawMessage{})
		}
		self.stateLock.Lock()
		writer := self.requestIdAgents[requestId]
		self.stateLock.Unlock()
		if id, err := sidecar.ParseId(writer); err == nil && id != (sidecar.Id{}) {
			return self.harness.UiBroker().RespondConfirmed(sidecar.WithPersonStart(self.ctx(), sidecar.SidecarActionComputeBudgetRaise), id, response, sidecar.SidecarActConfirmed)
		}
		return self.harness.UiBroker().Respond(response)
	})
}

// The app's lifecycle: agents answer only in the foreground, pausing at an item boundary when the app leaves and taking
// up from where they left when it comes back.
func (self *SidecarHarness) SetForeground(foreground bool) {
	trace(func() {
		self.setForeground(foreground, false)
	})
}

// Supplies the app's report to the Harness, which finishes its current item before pausing.
func (self *SidecarHarness) setForeground(foreground bool, appReport bool) {
	self.host.stateLock.Lock()
	if appReport {
		self.host.appBackground = !foreground
	}
	self.host.foreground = foreground && !self.host.appBackground
	self.host.stateLock.Unlock()
	if self.harness != nil {
		self.harness.HostForegroundChanged(self.ctx())
	}
}

// Lets the agents go on while the app isn't in front, those on this device's own models only with ownModels, until it is
// called with false.
func (self *SidecarHarness) setWorksOn(worksOn bool, ownModels bool) {
	func() {
		self.host.stateLock.Lock()
		defer self.host.stateLock.Unlock()
		self.host.worksOn, self.host.ownModelsWorkOn = worksOn, ownModels
	}()
	if self.harness != nil {
		self.harness.HostForegroundChanged(self.ctx())
	}
}

// Adds listener for every agent's events; Close removes it. While one is added, the person is attached to the agents'
// runs, so a run may ask them.
func (self *SidecarHarness) AddListener(listener SidecarHarnessListener) Sub {
	sub, _ := traceWithReturn(func() Sub {
		return self.addWatch(newSidecarHarnessListenerWatch(self.settings, listener))
	})
	return sub
}

// Adds watch to the feed, which its first starts; Close removes it.
func (self *SidecarHarness) addWatch(watch *sidecarHarnessWatch) Sub {
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	id, start := func() (int, *sidecarHarnessListening) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		id := self.nextId
		self.nextId++
		self.listeners[id] = watch
		if self.listening != nil {
			return id, nil
		}
		return id, self.newListeningWithLock()
	}()
	if start != nil {
		self.listen(start)
	}
	return newSub(func() {
		self.removeListener(id)
	})
}

// A new feed, now the one that listens.
func (self *SidecarHarness) newListeningWithLock() *sidecarHarnessListening {
	generation := &sidecarHarnessListening{}
	generation.batcher = sidecar.NewHarnessEventBatcher(self.settings, self.clock, func(event *sidecar.HarnessEvent) {
		self.deliver(generation, event)
	})
	self.listening = generation
	return generation
}

// Retires the generation atomically with removal of its last listener.
func (self *SidecarHarness) removeListener(id int) {
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	watch, end := func() (*sidecarHarnessWatch, *sidecarHarnessListening) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		watch, present := self.listeners[id]
		if !present {
			return nil, nil
		}
		delete(self.listeners, id)
		if len(self.listeners) != 0 {
			return watch, nil
		}
		end := self.listening
		self.listening = nil
		return watch, end
	}()
	if watch != nil {
		watch.close()
	}
	if end != nil {
		self.unlisten(end)
	}
}

// A native feed can retire synchronously. An owned remote poll must signal
// its end before entering the teardown which may join that same poll.
func (self *SidecarHarness) acceptEvent(generation *sidecarHarnessListening, event *sidecar.HarnessEvent) {
	if err := generation.batcher.AddChecked(event); err != nil {
		self.overflowed(generation, err)
	}
}

// Closes only the generation whose batcher overran its bound. The app's listeners end with it, each told so; the sdk's own
// watches go on with a new one, each told of what it missed.
func (self *SidecarHarness) overflowed(generation *sidecarHarnessListening, err error) {
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	ended, watches, current := func() ([]*sidecarHarnessWatch, []*sidecarHarnessWatch, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.listening != generation {
			return nil, nil, false
		}
		var ended, watches []*sidecarHarnessWatch
		for id, watch := range self.listeners {
			if watch.isListener {
				ended = append(ended, watch)
				delete(self.listeners, id)
			} else {
				watches = append(watches, watch)
			}
		}
		self.listening = nil
		return ended, watches, true
	}()
	if !current {
		return
	}
	connect.DefaultLogger().Warningf("[sdk harness] %v", err)
	for _, watch := range ended {
		watch.end()
	}
	self.unlisten(generation)
	if len(watches) == 0 {
		return
	}
	for _, watch := range watches {
		watch.lose("", 0)
	}
	self.listen(func() *sidecarHarnessListening {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.newListeningWithLock()
	}())
}

// Takes a feed up again whose subscription to the Harness fell behind and was removed.
func (self *SidecarHarness) feedFellBehind(generation *sidecarHarnessListening) {
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	if !self.isListening(generation) {
		return
	}
	self.loseEvents(generation, "", 0)
	self.subscribe(generation)
}

func (self *SidecarHarness) isListening(generation *sidecarHarnessListening) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listening == generation
}

// Tells who listens to agentId, "" for every agent, that its events after the seq were lost.
func (self *SidecarHarness) loseEvents(generation *sidecarHarnessListening, agentId string, after uint64) {
	watches := func() []*sidecarHarnessWatch {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.listening != generation {
			return nil
		}
		var watches []*sidecarHarnessWatch
		for _, watch := range self.listeners {
			if agentId == "" || watch.agentId == "" || watch.agentId == agentId {
				watches = append(watches, watch)
			}
		}
		return watches
	}()
	for _, watch := range watches {
		watch.lose(agentId, after)
	}
}

// Starts the new feed under listenLock, holding the source handles for that generation.
func (self *SidecarHarness) listen(generation *sidecarHarnessListening) {
	if self.harness == nil {
		self.stateLock.Lock()
		agentIds := []string{}
		for agentId := range self.remoteAgents {
			agentIds = append(agentIds, agentId)
		}
		self.stateLock.Unlock()
		for _, agentId := range agentIds {
			self.pollRemote(agentId)
		}
		return
	}
	self.subscribe(generation)
	for _, agent := range self.harness.Agents() {
		self.attachWhileListened(agent)
	}
}

// Subscribes the feed to the Harness under listenLock.
func (self *SidecarHarness) subscribe(generation *sidecarHarnessListening) {
	unsubscribe := self.harness.SubscribeUntilBehind(func(event *sidecar.HarnessEvent) {
		self.acceptEvent(generation, event)
	}, func() {
		connect.HandleError(func() { self.feedFellBehind(generation) })
	})
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.unsubscribe = unsubscribe
}

// Ends a retired feed under listenLock, outside stateLock. A late input or timer can only reach its old batcher.
func (self *SidecarHarness) unlisten(generation *sidecarHarnessListening) {
	unsubscribe, detaches, stops := func() (func(), []func(), []func()) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		unsubscribe := self.unsubscribe
		self.unsubscribe = nil
		detaches := []func(){}
		for id, detach := range self.agentIdDetaches {
			detaches = append(detaches, detach)
			delete(self.agentIdDetaches, id)
		}
		stops := []func(){}
		for agentId, stop := range self.remoteAgentStops {
			stops = append(stops, stop)
			delete(self.remoteAgentStops, agentId)
		}
		return unsubscribe, detaches, stops
	}()
	if unsubscribe != nil {
		unsubscribe()
	}
	for _, detach := range detaches {
		detach()
	}
	for _, stop := range stops {
		stop()
	}
	generation.batcher.Close()
}

// Marks the person attached to agent's run while a listener is added.
func (self *SidecarHarness) attachWhileListened(agent sidecar.HarnessAgent) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.attachWhileListenedWithLock(agent)
}

// Checks the active feed and attaches with the same stateLock as delivery.
func (self *SidecarHarness) attachWhileListenedWithLock(agent sidecar.HarnessAgent) {
	if self.listening == nil {
		return
	}
	if _, attached := self.agentIdDetaches[agent.Id()]; attached {
		return
	}
	self.agentIdDetaches[agent.Id()] = self.harness.UiBroker().AttachPerson(agent.Run().Id())
}

// Detaches the person from agentId's run.
func (self *SidecarHarness) detach(agentId sidecar.Id) {
	detach := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		detach := self.agentIdDetaches[agentId]
		delete(self.agentIdDetaches, agentId)
		return detach
	}()
	if detach != nil {
		detach()
	}
}

// Hands a batched event to its current listener generation, never waiting on an app callback.
func (self *SidecarHarness) deliver(generation *sidecarHarnessListening, event *sidecar.HarnessEvent) {
	var requestId string
	if event.Enclave == "" && event.Type == sidecar.HarnessEventUiRequest && self.harness == nil {
		if request := event.UiRequest(); request != nil {
			requestId = request.Id
		}
	}
	var spawned sidecar.HarnessAgent
	if event.Enclave == "" && self.harness != nil && event.Type == sidecar.HarnessEventAgentSpawned {
		childId := ""
		event.Decode("child", &childId)
		if id, err := sidecar.ParseId(childId); err == nil {
			spawned, _ = self.harness.Agent(id)
		}
	}
	self.followRemoteChild(generation, event)
	watches := func() []*sidecarHarnessWatch {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.listening != generation {
			return nil
		}
		if requestId != "" {
			self.requestIdAgents[requestId] = event.Agent
		}
		if spawned != nil {
			self.attachWhileListenedWithLock(spawned)
		}
		watches := make([]*sidecarHarnessWatch, 0, len(self.listeners))
		for _, watch := range self.listeners {
			if watch.wants(event) {
				watches = append(watches, watch)
			}
		}
		return watches
	}()
	for _, watch := range watches {
		watch.offer(event)
	}
}

// Follows a child that an agent of the daemon's launched, as an in-process view attaches to one. The daemon feeds each
// agent's events on their own, so its parent's feed tells only that the child started and that it closed.
func (self *SidecarHarness) followRemoteChild(generation *sidecarHarnessListening, event *sidecar.HarnessEvent) {
	if self.harness != nil || event.Enclave != "" ||
		event.Type != sidecar.HarnessEventAgentSpawned && event.Type != sidecar.HarnessEventAgentExited {
		return
	}
	child, where := &sidecarControlHarnessAgentReply{launched: true}, ""
	event.Decode("child", &child.Agent)
	event.Decode("name", &child.Name)
	event.Decode("model", &child.Model)
	event.Decode("run", &child.Run)
	event.Decode("where", &where)
	if _, err := sidecar.ParseId(child.Agent); err != nil || where != sidecar.HarnessLaunchWhereLocal {
		return
	}
	started := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		known := self.remoteAgents[child.Agent]
		if event.Type == sidecar.HarnessEventAgentExited {
			if known != nil {
				known.exited = true
			}
			return false
		}
		if known != nil || self.listening != generation {
			return false
		}
		self.remoteAgents[child.Agent] = child
		return true
	}()
	if started {
		self.pollRemote(child.Agent)
	}
}

// Forgets a launched child whose feed ended: closed says the feed itself did, else the daemon no longer knows the
// child, which counts once its parent's feed told that it closed. An agent the view opened stays until Close.
func (self *SidecarHarness) forgetRemoteChild(agentId string, closed bool) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	child := self.remoteAgents[agentId]
	if child == nil || !child.launched || !closed && !child.exited {
		return false
	}
	self.closeInPublicationsWithLock(agentId)
	delete(self.remoteAgents, agentId)
	delete(self.remoteAgentStops, agentId)
	return true
}

// The remote backend.
func (self *SidecarHarness) remote() sidecarBackend {
	if self.args == nil || self.args.remote == nil {
		return sidecarHarnessNoBackend{}
	}
	return self.args.remote
}

// The paired network the daemon's methods act on.
func (self *SidecarHarness) network() string {
	if self.args == nil || self.args.remote == nil {
		return ""
	}
	return sidecarSupportNetwork(self.args.remote)
}

// Only an operation already in flight needs to remember the agents closed before it publishes.
// stateLock guards the set as well as the view's list of agents.
type sidecarHarnessAgentPublication struct {
	closedAgents map[string]bool
}

func (self *SidecarHarness) beginRemoteAgentPublication() *sidecarHarnessAgentPublication {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.remoteAgentPublications == nil {
		self.remoteAgentPublications = map[*sidecarHarnessAgentPublication]struct{}{}
	}
	publication := &sidecarHarnessAgentPublication{}
	self.remoteAgentPublications[publication] = struct{}{}
	return publication
}

func (self *SidecarHarness) endRemoteAgentPublication(publication *sidecarHarnessAgentPublication) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.remoteAgentPublications, publication)
}

// Has every operation in flight know that agentId closed. stateLock is held.
func (self *SidecarHarness) closeInPublicationsWithLock(agentId string) {
	for publication := range self.remoteAgentPublications {
		if publication.closedAgents == nil {
			publication.closedAgents = map[string]bool{}
		}
		publication.closedAgents[agentId] = true
	}
}

// Keeps a remote agent this view made or reached, unless it was closed or forgotten while the call was in flight. opened
// says that this call opened the agent. Of any other the daemon doesn't say whether an agent of the view's launched it,
// so a child that one did stays a child, which is forgotten as it closes.
func (self *SidecarHarness) addRemoteAgent(reply *sidecarControlHarnessAgentReply, publication *sidecarHarnessAgentPublication, opened bool) bool {
	accepted, listened := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if publication.closedAgents[reply.Agent] {
			return false, false
		}
		if known := self.remoteAgents[reply.Agent]; !opened && known != nil {
			reply.launched, reply.exited = known.launched, known.exited
		}
		self.remoteAgents[reply.Agent] = reply
		return true, 0 < len(self.listeners)
	}()
	if listened {
		self.pollRemote(reply.Agent)
	}
	return accepted
}

// Forgets a closed remote agent and ends its poll.
func (self *SidecarHarness) removeRemoteAgent(agentId string) {
	// The daemon accepts both id spellings but always replies with the canonical spelling.
	if id, err := sidecar.ParseId(agentId); err == nil {
		agentId = id.String()
	}
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	stop := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closeInPublicationsWithLock(agentId)
		delete(self.remoteAgents, agentId)
		stop := self.remoteAgentStops[agentId]
		delete(self.remoteAgentStops, agentId)
		return stop
	}()
	if stop != nil {
		stop()
	}
}

// Long-polls harness.events for agentId until its poll is cancelled, handing each event to the batcher in order; once
// the agent closed the poll ends, and after a failure it calls again once its wait passes.
func (self *SidecarHarness) pollRemote(agentId string) {
	poll := newSidecarHarnessRemotePoll(self.remote())
	ctx, cancel := context.WithCancel(self.ctx())
	done := make(chan struct{})
	generation := func() *sidecarHarnessListening {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if ctx.Err() != nil || self.listening == nil || self.remoteAgents[agentId] == nil ||
			self.remoteAgentStops[agentId] != nil {
			return nil
		}
		self.remoteAgentStops[agentId] = func() {
			cancel()
			// The owned session can be closed without waiting for the foreground channel.
			// A backend without dialOwn keeps its former cancel-only fallback.
			if poll.dialer != nil {
				<-done
			}
		}
		generation := self.listening
		generation.remotePolls.Add(1)
		return generation
	}()
	if generation == nil {
		cancel()
		return
	}
	go connect.HandleError(func() {
		var overflow error
		defer func() {
			// The owned channel's close and cancel ran first. Release
			// joiners before possibly retiring this poll's own listener.
			close(done)
			defer generation.remotePolls.Done()
			if overflow != nil {
				self.overflowed(generation, overflow)
			}
		}()
		defer cancel()
		defer poll.close()
		defer poll.endWithBackend(cancel)()
		after := uint64(0)
		failures := 0
		waitMs := self.settings.DaemonViewWait.Milliseconds()
		for ctx.Err() == nil {
			if !self.waitAfterFailures(ctx, failures) {
				return
			}
			reply := &sidecarControlHarnessEventsReply{}
			params := &sidecarControlHarnessEventsParams{Network: self.network(), Agent: agentId, After: after, WaitMs: waitMs}
			err := poll.call(ctx, sidecarControlMethodHarnessEvents, params, reply)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				var refusal *sidecarControlError
				if errors.As(err, &refusal) && self.forgetRemoteChild(agentId, false) {
					return
				}
				failures += 1
				continue
			}
			failures = 0
			self.stateLock.Lock()
			if current := self.remoteAgents[agentId]; current != nil && generation == self.listening && ctx.Err() == nil {
				current.RunActivity = reply.RunActivity
				// a daemon of an earlier release names none
				if reply.Model != "" {
					current.Model = reply.Model
				}
			}
			self.stateLock.Unlock()
			if reply.Gap && 0 < after {
				// the daemon no longer holds what followed after: what the batcher holds from before goes first
				generation.batcher.Flush()
				self.loseEvents(generation, agentId, after)
			}
			for _, raw := range reply.Events {
				event := &sidecar.HarnessEvent{}
				if err := json.Unmarshal(raw, event); err == nil {
					if overflow = generation.batcher.AddChecked(event); overflow != nil {
						return
					}
				}
			}
			after = reply.Next
			if reply.Closed {
				self.forgetRemoteChild(agentId, true)
				return
			}
		}
	})
}

// Waits before a poll's next call, longer after each failure in a row and not at all after none; false once ctx is over.
func (self *SidecarHarness) waitAfterFailures(ctx context.Context, failures int) bool {
	if failures == 0 {
		return ctx.Err() == nil
	}
	wait := self.settings.ManageLinkReconnectBase
	for i := 1; i < failures && wait < self.settings.ManageLinkReconnectMax; i += 1 {
		wait *= 2
	}
	select {
	case <-ctx.Done():
		return false
	case <-self.clock.After(min(wait, self.settings.ManageLinkReconnectMax)):
		return true
	}
}

// The calls of one long poll of the daemon, over a channel of its own, so that a wait there holds no other call of the
// app. A backend that dials none takes them on the shared one. Used by one goroutine.
type sidecarHarnessRemotePoll struct {
	remote sidecarBackend
	// nil for a backend that dials no channel of its own
	dialer interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	}
	callTimeout time.Duration
	channel     sidecarControlChannel
}

func newSidecarHarnessRemotePoll(remote sidecarBackend) *sidecarHarnessRemotePoll {
	poll := &sidecarHarnessRemotePoll{remote: remote, callTimeout: defaultSidecarRemoteSettings().CallTimeout}
	poll.dialer, _ = remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if backend, ok := remote.(*sidecarRemoteBackend); ok {
		poll.callTimeout = backend.settings.CallTimeout
	}
	return poll
}

// Runs cancel once the backend closes; the answer undoes it.
func (self *sidecarHarnessRemotePoll) endWithBackend(cancel func()) func() bool {
	if backend, ok := self.remote.(*sidecarRemoteBackend); ok {
		return context.AfterFunc(backend.ctx, cancel)
	}
	return func() bool { return true }
}

// Calls method, dialing the channel first where there is none. A failure that is not the daemon's refusal ends the
// channel, and the next call dials another.
func (self *sidecarHarnessRemotePoll) call(ctx context.Context, method string, params any, reply any) error {
	if self.dialer == nil {
		return self.remote.call(ctx, method, params, true, reply)
	}
	callCtx, finish := context.WithTimeout(ctx, self.callTimeout)
	defer finish()
	if self.channel == nil {
		channel, err := self.dialer.dialOwn(callCtx)
		if err != nil {
			return err
		}
		if channel == nil {
			return errSidecarRemoteOffline
		}
		self.channel = channel
	}
	err := callCtx.Err()
	if err == nil {
		err = self.channel.call(callCtx, method, params, true, reply)
	}
	var refusal *sidecarControlError
	if err != nil && !errors.As(err, &refusal) {
		self.close()
	}
	return err
}

func (self *sidecarHarnessRemotePoll) close() {
	if self.channel != nil {
		self.channel.close()
		self.channel = nil
	}
}

// What harness.agent takes, as harness_daemon.go names it.
type sidecarControlHarnessAgentParams struct {
	Task                    string               `json:"task,omitempty"`
	Hedge                   sidecar.HarnessHedge `json:"hedge,omitempty"`
	SingleAttempt           bool                 `json:"single_attempt,omitempty"`
	PlanFirst               bool                 `json:"plan_first,omitempty"`
	Mentor                  string               `json:"mentor,omitempty"`
	MentorLabelAcknowledged bool                 `json:"mentor_label_acknowledged,omitempty"`
	Fallback                string               `json:"fallback,omitempty"`
	Network                 string               `json:"network,omitempty"`
	Agent                   string               `json:"agent,omitempty"`
	Name                    string               `json:"name,omitempty"`
	FirstWords              string               `json:"first_words,omitempty"`
	Model                   string               `json:"model,omitempty"`
	Instructions            string               `json:"instructions,omitempty"`
	RunBudgetUsd            string               `json:"run_budget_usd,omitempty"`
	Tools                   []string             `json:"tools,omitempty"`
}

// What harness.agent answers.
type sidecarControlHarnessAgentReply struct {
	RunActivity     *sidecar.HarnessRunActivity   `json:"run_activity,omitempty"`
	Task            string                        `json:"task,omitempty"`
	HarnessSettings *sidecar.HarnessModelSettings `json:"harness_settings,omitempty"`
	Agent           string                        `json:"agent"`
	Name            string                        `json:"name"`
	Run             string                        `json:"run"`
	Model           string                        `json:"model"`
	Strength        sidecar.HarnessStrength       `json:"harness,omitempty"`
	Created         bool                          `json:"created"`
	Running         bool                          `json:"running"`

	// a child that an agent of the view's launched, followed until it closes
	launched bool
	// its parent's feed told that it closed
	exited bool
}

// What harness.prompt takes.
type sidecarControlHarnessPromptParams struct {
	Network string `json:"network,omitempty"`
	Agent   string `json:"agent"`
	Text    string `json:"text,omitempty"`
	Mode    string `json:"mode,omitempty"`
}

// What harness.events takes.
type sidecarControlHarnessEventsParams struct {
	Network string `json:"network,omitempty"`
	Agent   string `json:"agent"`
	Run     string `json:"run,omitempty"`
	After   uint64 `json:"after,omitempty"`
	WaitMs  int64  `json:"wait_ms,omitempty"`
	Thread  bool   `json:"thread,omitempty"`
}

// What harness.events answers: each event's JSON as emitted, the seq to ask after next, whether the agent closed, and for
// a call that opens a thread where it starts.
type sidecarControlHarnessEventsReply struct {
	RunActivity *sidecar.HarnessRunActivity `json:"run_activity,omitempty"`
	Model       string                      `json:"model,omitempty"`
	Events      []json.RawMessage           `json:"events"`
	Next        uint64                      `json:"next"`
	Gap         bool                        `json:"gap,omitempty"`
	Closed      bool                        `json:"closed,omitempty"`
	Thread      *sidecar.HarnessViewStart   `json:"thread,omitempty"`
}

// What harness.respond_ui takes.
type sidecarControlHarnessRespondUiParams struct {
	Network  string                     `json:"network,omitempty"`
	Agent    string                     `json:"agent"`
	Response *sidecar.HarnessUiResponse `json:"response"`
}

// What harness.close takes.
type sidecarControlHarnessCloseParams struct {
	Network string `json:"network,omitempty"`
	Agent   string `json:"agent"`
}

// What harness.model_switch takes: without confirm it only answers the switch's cost.
type sidecarControlHarnessModelSwitchParams struct {
	Network string `json:"network,omitempty"`
	Agent   string `json:"agent"`
	Model   string `json:"model"`
	Confirm bool   `json:"confirm,omitempty"`
}

// What harness.model_switch answers.
type sidecarControlHarnessModelSwitchReply struct {
	Cost     *sidecar.HarnessModelSwitchCost `json:"cost"`
	Switched bool                            `json:"switched"`
}

// A backend that answers every call refused: a closed Sidecar's.
type sidecarHarnessNoBackend struct {
	sidecarBackend
}

// Refused: no core.
func (sidecarHarnessNoBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return fmt.Errorf("%w (%s)", errSidecarHarnessNoCore, strings.TrimPrefix(method, "harness."))
}
