//go:build !ios_extension && !js

// The Harness for the apps (DESIGN-COMPUTE §15.3, §7.6, §7.4; HARN-M11-10): SidecarHarness, the common view controller
// the bot tab binds (DESIGN-UI.md's T1, the run as a terminal with its pills; T5's feed of agents; T8's agent card), over
// the Sidecar's Harness in process, or, on the remote backend, over ur daemon's harness methods (the root's
// harness_daemon.go, the ones `ur harness` calls), so a desktop app in remote mode drives the daemon's Harness and both
// answer the same JSON. gomobile-safe: strings, int64, bool, listener interfaces and JSON.
//
//	NewHarness(settingsJson)  {workspace_directory, mobile, foreground}: the app's cache directory, whether it is a
//	                          phone, and whether it starts in the foreground, set as the Harness's host (HarnessHost)
//	NewAgent(specJson)        {name, model, hedge, tools, instructions, budget {day, month, run} in USD}: the agent's id;
//	                          remote: harness.agent
//	Prompt, Steer, FollowUp   the person's text from the app's UI, with the person's origin; remote: harness.prompt,
//	                          confirmed, its mode prompt, steer or follow_up
//	Abort, SetModel, Close    the turn ended; the next call's model, which passes §6.4's checks; the agent's run closed
//	                          for good, its card staying (§20.7); remote: harness.prompt mode abort, harness.agent with
//	                          model, harness.close
//	ModelSwitchCost(id, m)    what switching the agent's run to m costs its cache now, which a person's switch shows
//	                          before SetModel applies it (DESIGN-SECOND-PASS.md entry 25 §50.6, D-CACHE-29); remote:
//	                          harness.model_switch without confirm
//	Agents()                  the bot tab's state: each agent's id, name, model, run, whether it is at work, its parent
//	                          and whether its run read untrusted content; remote: the agents this view made or reached
//	AddListener(listener)     each agent's §7.6 events as JSON strings (OnEvent), text deltas batched to EventRate a
//	                          second per agent; while a listener is added the person is attached to the agents' runs,
//	                          so a run may ask them; remote: a long poll of harness.events per agent
//	RespondUi(id, json)       a select's, confirm's or input's answer, {value, confirmed, cancelled}; a disclosure only
//	                          declined, never acknowledged (§2.8): its acknowledgment is AckDisclosure's, the person's
//	                          own act after the app showed its whole text; remote: harness.respond_ui
//	Compact(id, instructions) the context compacted now, while the agent is idle (T11), answering once its summary is in
//	                          place, however long the model works; compaction_start, compaction_end and Agents' run
//	                          activity show it meanwhile, Abort stops it, and a second Compact joins it
//	SetForeground(on)         the app's lifecycle: agents answer only in the foreground, pause at an item boundary
//	                          when the app leaves, and take up from where they left when it comes back (§6.5, §20.7)
//
// A listener is never called with a lock held, each on a goroutine of its own, so a slow or panicking listener holds no
// loop and no other listener: past EventSubscriberBufferCount waiting, its text deltas are dropped, never message_end,
// which carries the whole message. An irreducible Work overflow ends only its delivery generation after any owned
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
	sidecarControlMethodHarnessCompact     = "harness.compact"

	sidecarHarnessModePrompt   = "prompt"
	sidecarHarnessModeSteer    = "steer"
	sidecarHarnessModeFollowUp = "follow_up"
	sidecarHarnessModeAbort    = "abort"
)

var (
	// A spec or a response the method cannot take; the text names no value it held.
	errSidecarHarnessRequest = errors.New("harness: the request is malformed")
	// A response that acknowledges a disclosure: only AckDisclosure does, the person's own act (§2.8).
	errSidecarHarnessAcknowledge = errors.New("harness: a disclosure is acknowledged only by the person's own act, AckDisclosure")
	// No agent of that id is open in this Harness.
	errSidecarHarnessAgent = errors.New("harness: no such agent is open")
	// What a Harness answers with neither a local core nor a remote backend: a closed Sidecar.
	errSidecarHarnessNoCore = errors.New("harness: this Sidecar has no core, local or remote")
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
	listeners map[int]*sidecarHarnessListenerQueue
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
}

// The app's cache directory.
func (self *sidecarHarnessHost) WorkspaceDirectory() string {
	return self.workspaceDirectory
}

// Whether the app is a phone.
func (self *sidecarHarnessHost) Mobile() bool {
	return self.mobile
}

// Whether the app is in the foreground now.
func (self *sidecarHarnessHost) Foreground() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.foreground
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
		listeners:        map[int]*sidecarHarnessListenerQueue{},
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
	params := &sidecarControlHarnessAgentParams{Task: self.Task, Hedge: self.Hedge, Network: network, Name: self.Name, Model: self.Model,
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
			if !self.addRemoteAgent(reply, publication) {
				return "", errSidecarHarnessAgent
			}
			return reply.Agent, nil
		}
		agentSpec := &sidecar.HarnessAgentSpec{Task: spec.Task, Hedge: spec.Hedge, Name: spec.Name, Model: spec.Model, SingleAttempt: spec.SingleAttempt, PlanFirst: spec.PlanFirst, Mentor: spec.Mentor, MentorLabelAcknowledged: spec.MentorLabelAcknowledged, Fallback: spec.Fallback, Tools: spec.Tools, Instructions: spec.Instructions}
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
	return traceWithError(func() error {
		return self.send(agentId, text, sidecarHarnessModePrompt)
	})
}

// The person's text for agentId, delivered after its current turn.
func (self *SidecarHarness) Steer(agentId string, text string) error {
	return traceWithError(func() error {
		return self.send(agentId, text, sidecarHarnessModeSteer)
	})
}

// The person's text for agentId, delivered once it has no more work.
func (self *SidecarHarness) FollowUp(agentId string, text string) error {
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

// Ends agentId's turn: its run settles aborted.
func (self *SidecarHarness) Abort(agentId string) {
	trace(func() {
		if known, _ := self.sendManaged(agentId, sidecarHarnessModeAbort, ""); known {
			return
		}
		if self.harness == nil {
			params := &sidecarControlHarnessPromptParams{Network: self.network(), Agent: agentId, Mode: sidecarHarnessModeAbort}
			self.remote().call(self.ctx(), sidecarControlMethodHarnessPrompt, params, true, &json.RawMessage{})
			return
		}
		if agent, err := self.agent(agentId); err == nil {
			agent.Abort()
		}
	})
}

// Takes model at agentId's next call, which passes §6.4's checks, a none model's disclosure among them.
func (self *SidecarHarness) SetModel(agentId string, model string) error {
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
			if !self.addRemoteAgent(reply, publication) {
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
type sidecarHarnessAgentState struct {
	RunActivity     *sidecar.HarnessRunActivity   `json:"run_activity,omitempty"`
	Task            string                        `json:"task,omitempty"`
	HarnessSettings *sidecar.HarnessModelSettings `json:"harness_settings,omitempty"`
	Agent           string                        `json:"agent"`
	Name            string                        `json:"name"`
	Model           string                        `json:"model,omitempty"`
	Strength        sidecar.HarnessStrength       `json:"harness,omitempty"`
	Run             string                        `json:"run"`
	Running         bool                          `json:"running"`
	// read untrusted content, so its sends wait for the person (§7.8)
	Tainted bool `json:"tainted"`
	// the context's tokens and the model's window: the session pill's share and the Compact screen's figure
	ContextTokens int64 `json:"context_tokens,omitempty"`
	ContextWindow int64 `json:"context_window,omitempty"`
}

// The agents' state, JSON: each agent's id, name, model, run, whether it is at work and whether its run is tainted.
func (self *SidecarHarness) Agents() (string, error) {
	return traceWithReturnError(func() (string, error) {
		states := []*sidecarHarnessAgentState{}
		if self.harness == nil {
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				for _, reply := range self.remoteAgents {
					states = append(states, &sidecarHarnessAgentState{Agent: reply.Agent, Task: reply.Task, Name: reply.Name, Model: reply.Model, Strength: reply.Strength, HarnessSettings: reply.HarnessSettings,
						Run: reply.Run, Running: reply.Running, RunActivity: reply.RunActivity})
				}
			}()
		} else {
			for _, agent := range self.harness.Agents() {
				tokens, window := sidecar.HarnessAgentContext(self.ctx(), agent)
				activity, _ := self.harness.RunActivityState(agent.Id(), agent.Run().Id())
				states = append(states, &sidecarHarnessAgentState{Agent: agent.Id().String(), Task: sidecar.HarnessAgentTask(agent), Name: agent.Name(),
					Model: sidecar.HarnessAgentModel(agent), Strength: sidecar.HarnessAgentStrength(agent), HarnessSettings: sidecar.HarnessAgentSettings(agent), Run: agent.Run().Id().String(), Running: agent.Running(),
					Tainted: agent.Run().Tainted(), ContextTokens: tokens, ContextWindow: window, RunActivity: activity})
			}
		}
		encoded, err := json.Marshal(states)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	})
}

// Compacts agentId's context now, with instructions for its summary, while it is idle (DESIGN-UI.md's T11; §7.4). It
// answers once the summary is in place, for as long as its model works: Abort stops it, and the app going away does not.
// Remote, the call has a session of its own, so Abort and the other calls go on meanwhile.
func (self *SidecarHarness) Compact(agentId string, instructions string) error {
	return traceWithError(func() error {
		if self.managedId(agentId) {
			return errSidecarHarnessAgent
		}
		if self.harness == nil {
			params := &sidecarControlHarnessCompactParams{Network: self.network(), Agent: agentId, Instructions: instructions}
			return sidecarCallApart(self.ctx(), self.remote(), sidecarControlMethodHarnessCompact, params, true, &json.RawMessage{})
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
// disclosure declines it ("Not now"); never an acknowledgment, which is AckDisclosure's alone (§2.8).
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
			return self.harness.UiBroker().RespondConfirmed(id, response, sidecar.SidecarActConfirmed)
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

// One listener's queue: its events in order on a goroutine of its own, text deltas past the bound dropped, never
// message_end or any other event.
type sidecarHarnessListenerQueue struct {
	listener SidecarHarnessListener
	bound    int

	stateLock sync.Mutex
	events    []string
	deltas    int
	wake      chan struct{}
	closed    bool
}

// A queue for listener, its delta bound settings', its goroutine started.
func newSidecarHarnessListenerQueue(listener SidecarHarnessListener, bound int) *sidecarHarnessListenerQueue {
	queue := &sidecarHarnessListenerQueue{listener: listener, bound: max(bound, 1), wake: make(chan struct{}, 1)}
	go connect.HandleError(queue.run)
	return queue
}

// Queues one event's JSON without waiting: a delta past the bound is dropped.
func (self *sidecarHarnessListenerQueue) offer(eventJson string, delta bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || (delta && self.bound <= self.deltas) {
			return
		}
		self.events = append(self.events, eventJson)
		if delta {
			self.deltas += 1
		}
	}()
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Calls the listener with each queued event in order, until closed; a listener's panic is its own.
func (self *sidecarHarnessListenerQueue) run() {
	for {
		events, closed := func() ([]string, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			events := self.events
			self.events = nil
			self.deltas = 0
			return events, self.closed
		}()
		if closed {
			return
		}
		for _, eventJson := range events {
			connect.HandleError(func() { self.listener.OnEvent(eventJson) })
		}
		<-self.wake
	}
}

// Stops the queue's goroutine.
func (self *sidecarHarnessListenerQueue) close() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
	}()
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Adds listener for every agent's events; Close removes it. While one is added, the person is attached to the agents'
// runs, so a run may ask them.
func (self *SidecarHarness) AddListener(listener SidecarHarnessListener) Sub {
	sub, _ := traceWithReturn(func() Sub {
		self.listenLock.Lock()
		defer self.listenLock.Unlock()
		queue := newSidecarHarnessListenerQueue(listener, self.settings.EventSubscriberBufferCount)
		id, start := func() (int, *sidecarHarnessListening) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			id := self.nextId
			self.nextId++
			self.listeners[id] = queue
			if self.listening != nil {
				return id, nil
			}
			generation := &sidecarHarnessListening{}
			generation.batcher = sidecar.NewHarnessEventBatcher(self.settings, self.clock, func(event *sidecar.HarnessEvent) {
				self.deliver(generation, event)
			})
			self.listening = generation
			return id, generation
		}()
		if start != nil {
			self.listen(start)
		}
		return newSub(func() {
			self.removeListener(id)
		})
	})
	return sub
}

// Retires the generation atomically with removal of its last listener.
func (self *SidecarHarness) removeListener(id int) {
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	queue, end := func() (*sidecarHarnessListenerQueue, *sidecarHarnessListening) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		queue, present := self.listeners[id]
		if !present {
			return nil, nil
		}
		delete(self.listeners, id)
		if len(self.listeners) != 0 {
			return queue, nil
		}
		end := self.listening
		self.listening = nil
		return queue, end
	}()
	if queue != nil {
		queue.close()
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

// Closes only the generation whose batcher overran its bound.
func (self *SidecarHarness) overflowed(generation *sidecarHarnessListening, err error) {
	self.listenLock.Lock()
	defer self.listenLock.Unlock()
	queues := func() map[int]*sidecarHarnessListenerQueue {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.listening != generation {
			return nil
		}
		queues := self.listeners
		self.listeners = map[int]*sidecarHarnessListenerQueue{}
		self.listening = nil
		return queues
	}()
	if queues != nil {
		connect.DefaultLogger().Warningf("[sdk harness] %v", err)
		for _, queue := range queues {
			queue.close()
		}
		self.unlisten(generation)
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
	unsubscribe := self.harness.Subscribe(func(event *sidecar.HarnessEvent) {
		self.acceptEvent(generation, event)
	})
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.unsubscribe = unsubscribe
	}()
	for _, agent := range self.harness.Agents() {
		self.attachWhileListened(agent)
	}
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
	encoded, err := event.Json()
	if err != nil {
		return
	}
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
	delta := event.Type == sidecar.HarnessEventMessageUpdate
	queues := func() []*sidecarHarnessListenerQueue {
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
		queues := make([]*sidecarHarnessListenerQueue, 0, len(self.listeners))
		for _, queue := range self.listeners {
			queues = append(queues, queue)
		}
		return queues
	}()
	for _, queue := range queues {
		queue.offer(string(encoded), delta)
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

// Keeps a remote agent this view made or reached, unless Close already removed it while the call was in flight.
func (self *SidecarHarness) addRemoteAgent(reply *sidecarControlHarnessAgentReply, publication *sidecarHarnessAgentPublication) bool {
	accepted, listened := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if publication.closedAgents[reply.Agent] {
			return false, false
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
		for publication := range self.remoteAgentPublications {
			if publication.closedAgents == nil {
				publication.closedAgents = map[string]bool{}
			}
			publication.closedAgents[agentId] = true
		}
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
	remote := self.remote()
	dialer, ownSession := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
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
			if ownSession {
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
		var channel sidecarControlChannel
		defer func() {
			if channel != nil {
				channel.close()
			}
		}()
		callTimeout := defaultSidecarRemoteSettings().CallTimeout
		if backend, ok := remote.(*sidecarRemoteBackend); ok {
			callTimeout = backend.settings.CallTimeout
			stop := context.AfterFunc(backend.ctx, cancel)
			defer stop()
		}
		after := uint64(0)
		failures := 0
		waitMs := self.settings.DaemonViewWait.Milliseconds()
		for ctx.Err() == nil {
			if 0 < failures {
				wait := self.settings.ManageLinkReconnectBase
				for i := 1; i < failures && wait < self.settings.ManageLinkReconnectMax; i += 1 {
					wait *= 2
				}
				select {
				case <-ctx.Done():
					return
				case <-self.clock.After(min(wait, self.settings.ManageLinkReconnectMax)):
				}
			}
			reply := &sidecarControlHarnessEventsReply{}
			params := &sidecarControlHarnessEventsParams{Network: self.network(), Agent: agentId, After: after, WaitMs: waitMs}
			var err error
			if !ownSession {
				err = remote.call(ctx, sidecarControlMethodHarnessEvents, params, true, reply)
			} else {
				callCtx, finish := context.WithTimeout(ctx, callTimeout)
				if channel == nil {
					channel, err = dialer.dialOwn(callCtx)
				}
				if err == nil && channel != nil {
					err = callCtx.Err()
					if err == nil {
						err = channel.call(callCtx, sidecarControlMethodHarnessEvents, params, true, reply)
					}
				} else if err == nil {
					err = errSidecarRemoteOffline
				}
				finish()
				var refusal *sidecarControlError
				if err != nil && channel != nil && !errors.As(err, &refusal) {
					channel.close()
					channel = nil
				}
			}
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
	After   uint64 `json:"after,omitempty"`
	WaitMs  int64  `json:"wait_ms,omitempty"`
}

// What harness.events answers: each event's JSON as emitted, the seq to ask after next, and whether the agent closed.
type sidecarControlHarnessEventsReply struct {
	RunActivity *sidecar.HarnessRunActivity `json:"run_activity,omitempty"`
	Model       string                      `json:"model,omitempty"`
	Events      []json.RawMessage           `json:"events"`
	Next        uint64                      `json:"next"`
	Gap         bool                        `json:"gap,omitempty"`
	Closed      bool                        `json:"closed,omitempty"`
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

// What harness.compact takes.
type sidecarControlHarnessCompactParams struct {
	Network      string `json:"network,omitempty"`
	Agent        string `json:"agent"`
	Instructions string `json:"instructions,omitempty"`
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
