//go:build !ios_extension && !js && !sidecar_http

// The native UI and the daemon backend use the same management API.
// A route stays reserved after its view expires so late input cannot
// reach a local agent with a matching id.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Lazily obtain this view's native control, or use its daemon backend.
func (self *SidecarHarness) management() *sidecarManagedHarnesses {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.managed == nil {
		state := newSidecarManagedHarnesses()
		if self.args != nil && self.args.local != nil {
			state.client = self.args.local.NewHarnessRemoteControl(self.ctx())
		}
		self.managed = state
	}
	return self.managed
}

// This API is on the person's UI path only. A daemon rechecks the
// confirmed control connection and all hosted ancestry for every call.
func (self *SidecarHarness) managedCall(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
	request := &sidecar.HarnessRemoteParams{Network: self.network(), Operation: operation}
	if view != nil {
		if view.pack && (view.network != request.Network || ctx.Err() != nil) {
			return nil, errSidecarHarnessAgent
		}
		request.Harness, request.View = view.name, view.handle
		if view.member != nil && view.handle == "" {
			request.ExpectedMemberId = &view.member.id
		}
	}
	permit := operation == sidecar.HarnessRemotePermit
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, errSidecarHarnessRequest
		}
		request.Body = raw
	}
	if client := self.management().client; client != nil {
		reply, err := client.Call(ctx, request)
		if err == nil && (reply == nil || operation != "unmanage" && !permit && reply.Joined != (view != nil && view.joined)) {
			return nil, errSidecarHarnessAgent
		}
		return reply, err
	}
	result := &sidecar.HarnessRemoteReply{}
	if view != nil && sidecarHarnessIsDevice(view.name) {
		if err := self.deviceCall(ctx, view, request, result); err != nil {
			return nil, err
		}
	} else if err := self.remote().call(ctx, sidecar.HarnessDaemonMethodRemote, request, true, result); err != nil {
		return nil, err
	}
	if view != nil && view.pack && (ctx.Err() != nil || self.network() != view.network) || operation != "unmanage" && !permit && result.Joined != (view != nil && view.joined) {
		return nil, errSidecarHarnessAgent
	}
	return result, nil
}

// Refuse null, trailing values and extra fields before a mutating call.
func sidecarManagedDecode(text string, result any) bool {
	data := bytes.TrimSpace([]byte(text))
	if len(data) == 0 {
		data = []byte("{}")
	}
	if data[0] != '{' {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(result) == nil && decoder.Decode(new(any)) == io.EOF
}

// Return the roster, optionally with its explicitly requested live data.
func (self *SidecarHarness) Harnesses(optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var opts struct {
			Enclave   string `json:"enclave,omitempty"`
			Live      bool   `json:"live,omitempty"`
			Untrusted bool   `json:"untrusted,omitempty"`
		}
		if !sidecarManagedDecode(optionsJson, &opts) {
			return "", errSidecarHarnessRequest
		}
		reply, err := self.managedCall(self.ctx(), nil, "list", &opts)
		if err != nil {
			return "", err
		}
		if reply.List == nil {
			return "", errSidecarHarnessRequest
		}
		data, err := json.Marshal(reply.List)
		return string(data), err
	})
}

// Check an id before associating any local route with an authenticated
// remote. A second host cannot shadow an existing assignment.
func (self *SidecarHarness) bindManagedAgent(state *sidecarManagedHarnesses, view *sidecarManagedHarness, agent string) bool {
	id, ok := givenId(agent)
	if !ok || id.String() != agent || view.life.Err() != nil || (view.joined || view.pack) && agent != view.agent {
		return false
	}
	if self.harness != nil {
		if _, local := self.harness.Agent(sidecar.Id(id)); local {
			return false
		}
	}
	state.lock.Lock()
	defer state.lock.Unlock()
	if state.hosts[view.name] != view || view.life.Err() != nil {
		return false
	}
	if prior := state.agents[agent]; prior != nil && prior.name != view.name {
		return false
	}
	state.agents[agent] = view
	return true
}

// Acquire a single connection-backed view. On failure, release every
// acquired handle and keep its agent ids unavailable.
func (self *SidecarHarness) openManaged(harness, session string) (string, error) {
	return self.openManagedMode(harness, session, false)
}

// A join can reuse only its own still-live restricted view. It must never
// route a prompt through an earlier full attachment or management link.
func (self *SidecarHarness) openManagedMode(harness, session string, joined bool) (string, error) {
	return self.openManagedRoute(self.ctx(), nil, harness, session, joined, nil)
}

// The exact private installation, session and review open only the
// verified existing agent. Never fall back to an unbound attachment.
func (self *SidecarHarness) TalkPack(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var request sidecar.ProgramImportTalk
		if self.args == nil || !sidecarPackFields(requestJson, true) || !sidecarManagedDecode(requestJson, &request) || request.Input == "" || request.Review == (sidecar.ProgramSha256{}) {
			return "", errSidecarHarnessRequest
		}
		session, ok := givenId(request.Session)
		if !ok {
			return "", errSidecarHarnessRequest
		}
		request.Session = session.String()
		return self.openManagedRoute(self.ctx(), nil, "import:"+request.Input, request.Session, false, &request)
	})
}

// The daemon resolves the actual target, including a possible suffix on
// an installed enclave name. It never resolves a user-chosen host here.
// A device is opened in member's name, and the person is asked before
// anything is locked. ctx ends that asking alone.
func (self *SidecarHarness) openManagedRoute(ctx context.Context, member *sidecarHarnessMember, harness, session string, joined bool, pack *sidecar.ProgramImportTalk) (string, error) {
	if harness == "" || joined && session == "" {
		return "", errSidecarHarnessRequest
	}
	state := self.management()
	life, stop := context.WithCancel(self.ctx())
	view := &sidecarManagedHarness{name: harness, session: session, joined: joined, pack: pack != nil, life: life, stop: stop, member: member}
	if member != nil && sidecarHarnessIsDevice(harness) {
		if err := self.permitManaged(ctx, state, view); err != nil {
			stop()
			return "", sidecarHarnessLinkError(err)
		}
	}
	agent, err := self.openPermitted(state, view, pack)
	if err != nil {
		stop()
		return "", sidecarHarnessLinkError(err)
	}
	return agent, nil
}

// Opens view, or answers the one that is open already, in view's place.
func (self *SidecarHarness) openPermitted(state *sidecarManagedHarnesses, view *sidecarManagedHarness, pack *sidecar.ProgramImportTalk) (string, error) {
	harness, session, joined, life, stop := view.name, view.session, view.joined, view.life, view.stop
	state.changes.Lock()
	defer state.changes.Unlock()
	state.lock.Lock()
	prior := state.hosts[harness]
	state.lock.Unlock()
	// Separate the restricted listener and the full management route.
	// Never replace either view under the other caller's controls.
	if prior != nil && (prior.pack || pack != nil) {
		return "", errSidecarHarnessAgent
	}
	if prior != nil && (prior.joined || joined) && (prior.joined != joined || prior.session != session || prior.life.Err() != nil) {
		return "", errSidecarHarnessAgent
	}
	mode := "manage"
	var body any
	if session != "" {
		mode = "attach"
		if joined {
			mode = "join"
		}
		body = map[string]string{"session": session}
	}
	if pack != nil {
		mode = "talk_pack"
		body = pack
	}
	if prior != nil && prior.session == session && prior.joined == joined && prior.life.Err() == nil {
		reply, err := self.managedCall(prior.life, prior, mode, body)
		if err != nil {
			return "", err
		}
		if reply == nil || reply.View != prior.handle || reply.Agent != prior.agent ||
			session != "" && (len(reply.Agents) != 1 || reply.Agents[0].Id.String() != prior.agent || reply.Agents[0].Run.String() != session) {
			return "", errSidecarHarnessAgent
		}
		for _, row := range reply.Agents {
			if !self.bindManagedAgent(state, prior, row.Id.String()) {
				return "", errSidecarHarnessAgent
			}
		}
		stop()
		return prior.agent, nil
	}
	var expectedModel string
	if pack != nil {
		view.network = self.network()
		programs := &SidecarPrograms{args: self.args}
		item, err := programs.reviewedPack(pack.Input, view.network)
		if err != nil {
			stop()
			return "", err
		}
		offer := item.Live
		if !offer.Talk || offer.TalkReview == nil || *offer.TalkReview != pack.Review || offer.TalkSession != session ||
			item.Phase != "ready" && item.Phase != "running" {
			stop()
			return "", errSidecarHarnessAgent
		}
		expectedModel = item.Reference.Fields.Model
	}
	reply, err := self.managedCall(life, view, mode, body)
	if err != nil {
		stop()
		return "", err
	}
	if reply == nil {
		stop()
		return "", errSidecarHarnessAgent
	}
	view.handle, view.agent = reply.View, reply.Agent
	if id, err := sidecar.ParseId(view.handle); err != nil || id == (sidecar.Id{}) || id.String() != view.handle {
		stop()
		return "", errSidecarHarnessRequest
	}
	if pack != nil {
		if !strings.HasPrefix(reply.PackTarget, "enclave:") || strings.TrimSpace(strings.TrimPrefix(reply.PackTarget, "enclave:")) != strings.TrimPrefix(reply.PackTarget, "enclave:") || len(reply.PackTarget) == len("enclave:") || strings.ContainsAny(reply.PackTarget, "/\\\r\n\x00") {
			stop()
			return "", errSidecarHarnessAgent
		}
		harness, view.name = reply.PackTarget, reply.PackTarget
	}
	keep := false
	defer func() {
		if !keep {
			stop()
			self.managedCall(self.ctx(), view, "unmanage", nil)
		}
	}()
	if session != "" && (view.agent == "" || len(reply.Agents) != 1 || reply.Agents[0].Id.String() != view.agent || reply.Agents[0].Run.String() != session) {
		return "", errSidecarHarnessAgent
	}
	if pack != nil {
		if reply.Agents[0].Name != pack.Input || reply.Agents[0].Parent != nil || reply.Agents[0].Model != expectedModel || state.active(harness) != nil {
			return "", errSidecarHarnessAgent
		}
		if _, err := self.managedCall(view.life, view, "watch", &sidecar.HarnessWatchOptions{Agents: []string{view.agent}, Level: "all"}); err != nil {
			return "", err
		}
		view.watching = true
	}
	state.lock.Lock()
	for _, row := range reply.Agents {
		if row.Id == (sidecar.Id{}) {
			state.lock.Unlock()
			return "", errSidecarHarnessAgent
		}
		if existing := state.agents[row.Id.String()]; existing != nil && (existing.name != view.name || existing.pack != view.pack) {
			state.lock.Unlock()
			return "", errSidecarHarnessAgent
		}
		if self.harness != nil {
			if _, local := self.harness.Agent(row.Id); local {
				state.lock.Unlock()
				return "", errSidecarHarnessAgent
			}
		}
	}
	if view.pack && (view.life.Err() != nil || self.network() != view.network) {
		state.lock.Unlock()
		return "", errSidecarHarnessAgent
	}
	state.hosts[harness] = view
	for _, row := range reply.Agents {
		state.agents[row.Id.String()] = view
	}
	state.lock.Unlock()
	keep = true
	if prior != nil {
		self.releaseManaged(state, prior)
	}
	self.managedStatus(view, "attached")
	if pack != nil {
		go self.watchManaged(state, view)
	}
	return view.agent, nil
}

// Open the selected session and return its verified agent id. An app attached
// to ur daemon opens a device's with AttachForMember.
func (self *SidecarHarness) Attach(harness string, sessionId string) (string, error) {
	harness = sidecarHarnessNameOf(harness)
	sessionId = idTextOf(sessionId)
	return traceWithReturnError(func() (string, error) {
		if _, ok := givenId(sessionId); !ok {
			return "", errSidecarHarnessRequest
		}
		return self.openManaged(harness, sessionId)
	})
}

// Watch one held session and submit ordinary prompts. The returned
// agent is bound to this restricted view until it is released.
func (self *SidecarHarness) Join(harness string, sessionId string) (string, error) {
	harness = sidecarHarnessNameOf(harness)
	sessionId = idTextOf(sessionId)
	return traceWithReturnError(func() (string, error) {
		if !sidecarHarnessJoinable(harness, sessionId) {
			return "", errSidecarHarnessRequest
		}
		return self.openManagedMode(harness, sessionId, true)
	})
}

// Open the management view and route its agents' subsequent UI input.
func (self *SidecarHarness) Manage(harness string) error {
	harness = sidecarHarnessNameOf(harness)
	return traceWithError(func() error { _, err := self.openManaged(harness, ""); return err })
}

// Find only a currently managed host. No implicit launch, fallback to
// local, control-session reopen or command replay follows a missing link.
func (self *sidecarManagedHarnesses) active(name string) *sidecarManagedHarness {
	self.lock.Lock()
	defer self.lock.Unlock()
	view := self.hosts[name]
	if view == nil || view.life.Err() != nil {
		return nil
	}
	return view
}

// Verify optional dollar bounds before converting to native nano-USD.
// A negative, overflowing or sub-nano cap cannot turn into no limit.
func sidecarManagedBudget(spec *sidecarHarnessAgentSpec) (*sidecar.HarnessBudget, bool) {
	if spec.Budget == nil {
		return nil, true
	}
	for _, amount := range []float64{spec.Budget.Day, spec.Budget.Month, spec.Budget.Run} {
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 || amount > 0 && amount*1e9 < 1 || amount*1e9 >= math.Exp2(64) {
			return nil, false
		}
	}
	return &sidecar.HarnessBudget{DayNanoUsd: sidecarHarnessNanoUsd(spec.Budget.Day), MonthNanoUsd: sidecarHarnessNanoUsd(spec.Budget.Month), RunNanoUsd: sidecarHarnessNanoUsd(spec.Budget.Run)}, true
}

// Start an ordinary person-owned root, never a caller-chosen child or
// a substitute for a program's separately reviewed entry.
func (self *SidecarHarness) Launch(harness string, specJson string) (string, error) {
	harness = sidecarHarnessNameOf(harness)
	return traceWithReturnError(func() (string, error) {
		var spec sidecarHarnessAgentSpec
		if !sidecarManagedDecode(specJson, &spec) || spec.Model == "" || spec.Instructions == "" || spec.Name == "" {
			return "", errSidecarHarnessRequest
		}
		budget, ok := sidecarManagedBudget(&spec)
		if !ok {
			return "", errSidecarHarnessRequest
		}
		state := self.management()
		view := state.active(harness)
		if view == nil || view.session != "" {
			return "", errSidecarHarnessAgent
		}
		resp, err := self.managedCall(view.life, view, "launch", &sidecar.HarnessRemoteLaunch{Name: spec.Name, Model: spec.Model, Tools: spec.Tools, Instructions: spec.Instructions, Budget: budget})
		if err != nil {
			return "", err
		}
		if !self.bindManagedAgent(state, view, resp.Agent) {
			return "", errSidecarHarnessAgent
		}
		return resp.Agent, nil
	})
}

// What a managed host may run for one type of work (DESIGN-COMPUTE §40.16), as
// Models().Picker answers it for this device: options is {task, all}. The
// host's own settings, hardware and local model decide the rows, and only the
// view that manages the host reads them.
func (self *SidecarHarness) RemoteModels(harness string, optionsJson string) (string, error) {
	harness = sidecarHarnessNameOf(harness)
	return traceWithReturnError(func() (string, error) {
		var options sidecar.HarnessRemoteModels
		if !sidecarManagedDecode(optionsJson, &options) || sidecar.PickerTask(options.Task).Label() == "" {
			return "", errSidecarHarnessRequest
		}
		view := self.management().active(harness)
		if view == nil || view.session != "" {
			return "", errSidecarHarnessAgent
		}
		response, err := self.managedCall(view.life, view, "models", &options)
		if err != nil {
			return "", err
		}
		if response.Picker == nil || response.Picker.Task != sidecar.PickerTask(options.Task) {
			return "", errSidecarHarnessRequest
		}
		data, err := json.Marshal(response.Picker)
		return string(data), err
	})
}

// Route only a managed id.
func (self *SidecarHarness) sendManaged(id, mode, text string) (bool, error) {
	self.stateLock.Lock()
	state := self.managed
	self.stateLock.Unlock()
	if state == nil {
		return false, nil
	}
	return self.caller().tell(id, mode, text)
}

// Sends a person's own act on a managed run to the device that holds it and
// decodes the reading. known is false for an agent of this device.
func (self *SidecarHarness) managedAct(id, operation string, params, reading any) (known bool, err error) {
	self.stateLock.Lock()
	state := self.managed
	self.stateLock.Unlock()
	if state == nil {
		return false, nil
	}
	view, known := state.managingViewOf(id)
	if !known {
		return false, nil
	}
	// a session the person only joined belongs to someone else's run
	if view == nil || view.life.Err() != nil || view.joined || view.pack {
		return true, errSidecarHarnessAgent
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return true, errSidecarHarnessRequest
	}
	reply, err := self.managedCall(view.life, view, operation, &sidecar.HarnessRemotePersonAct{Agent: id, Params: raw})
	if err != nil || reading == nil {
		return true, err
	}
	if json.Unmarshal(reply.Reading, reading) != nil {
		return true, errSidecarHarnessAgent
	}
	return true, nil
}

func (self *SidecarHarness) respondManaged(response *sidecar.HarnessUiResponse) (bool, error) {
	self.stateLock.Lock()
	state := self.managed
	self.stateLock.Unlock()
	if state == nil {
		return false, nil
	}
	return self.caller().respond(response)
}

// What this harness's views of others are reached by.
func (self *SidecarHarness) caller() *sidecarHarnessCaller {
	return &sidecarHarnessCaller{
		ctx:          self.ctx(),
		clock:        self.clock,
		idleInterval: self.settings.WorkEventInterval,
		views:        self.management(),
		joinsDevices: true,
		call:         self.managedCall,
		open:         self.openThreadCall,
		isHere: func(agentId sidecar.Id) bool {
			if self.harness == nil {
				return false
			}
			_, isHere := self.harness.Agent(agentId)
			return isHere
		},
		enclaves: func(ctx context.Context) ([]*sidecar.EnclaveSummary, error) {
			return (&SidecarEnclaves{args: self.args}).summaries(ctx)
		},
	}
}

// What the threads of a screen shown for member open their links by.
func (self *Sidecar) harnessCaller(member sidecarViewMember) (*sidecarHarnessCaller, error) {
	harness, err := self.openBotHarness("{}")
	if err != nil {
		return nil, err
	}
	caller := harness.caller()
	caller.member = sidecarHarnessMemberOf(member)
	return caller, nil
}

// What a managed agent still asks on its run, through the view that shows it, once the person's response, if any, is
// sent. False for an agent of this device's own.
func (self *SidecarHarness) managedQuestions(agentId, runId sidecar.Id, response *sidecar.HarnessQuestionResponse) ([]*sidecar.HarnessQuestionRequest, bool, error) {
	self.stateLock.Lock()
	state := self.managed
	self.stateLock.Unlock()
	if state == nil {
		return nil, false, nil
	}
	view, known := state.managingViewOf(agentId.String())
	if !known {
		return nil, false, nil
	}
	if view == nil || view.life.Err() != nil || view.joined {
		return nil, true, errSidecarHarnessAgent
	}
	operation := "questions"
	if response != nil {
		operation = "answer_question"
	}
	reply, err := self.managedCall(view.life, view, operation, &sidecar.HarnessRemoteQuestion{Agent: agentId, Run: runId, Response: response})
	if err != nil {
		return nil, true, err
	}
	return reply.Questions, true, nil
}

// Open one event reader for this view. A subsequent selection replaces
// the earlier remote subscription on the shared channel.
func (self *SidecarHarness) Watch(harness string, optionsJson string) error {
	harness = sidecarHarnessNameOf(harness)
	return traceWithError(func() error {
		opts := &sidecar.HarnessWatchOptions{}
		if !sidecarManagedDecode(optionsJson, opts) || opts.Agents != nil && len(opts.Agents) == 0 {
			return errSidecarHarnessRequest
		}
		state := self.management()
		state.changes.Lock()
		defer state.changes.Unlock()
		view := state.active(harness)
		if view == nil {
			return errSidecarHarnessAgent
		}
		if view.joined {
			if view.watching || opts.Level != "" && opts.Level != "all" || len(opts.Agents) > 0 && (len(opts.Agents) != 1 || opts.Agents[0] != view.agent) {
				return errSidecarHarnessRequest
			}
			for id := range opts.From {
				if id != view.agent {
					return errSidecarHarnessRequest
				}
			}
		}
		return self.watchWithLock(state, view, opts)
	})
}

// With the changes lock held.
func (self *SidecarHarness) watchWithLock(state *sidecarManagedHarnesses, view *sidecarManagedHarness, options *sidecar.HarnessWatchOptions) error {
	if _, err := self.managedCall(view.life, view, "watch", options); err != nil {
		return err
	}
	view.options = options
	if !view.watching {
		view.watching = true
		go self.watchManaged(state, view)
	}
	return nil
}

// Feed the UI listener generation only. Never register a foreign child
// as a local descendant or send its event text to a model.
func (self *SidecarHarness) managedEvent(event *sidecar.HarnessEvent) {
	self.stateLock.Lock()
	generation := self.listening
	self.stateLock.Unlock()
	if generation != nil {
		self.acceptEvent(generation, event)
	}
}

// The local transport labels attachment state. A peer cannot supply it.
func (self *SidecarHarness) managedStatus(view *sidecarManagedHarness, status string) {
	self.managedStatusOver(view, status, false)
}

// As managedStatus. gap says that the host no longer has all that its agents did while the link was down, so what is
// drawn of them is not all of it.
func (self *SidecarHarness) managedStatusOver(view *sidecarManagedHarness, status string, gap bool) {
	mode := "manage"
	if view.session != "" {
		mode = "session"
	}
	event := sidecar.NewHarnessAttachStatusEvent(status, view.name, mode)
	event.Agent, event.Enclave = view.agent, view.name
	if gap {
		event.SetField("gap", true)
	}
	self.managedEvent(event)
}

// Manages a harness again whose view ended of events that it missed while the
// connection was down (sidecar.ErrHarnessRemoteMissed), and watches what that one
// watched, from now on. An app sees what it sees of any lost connection:
// reconnecting, then attached. It ends once the app itself let go of the harness.
func (self *SidecarHarness) manageAgain(state *sidecarManagedHarnesses, ended *sidecarManagedHarness) {
	current := ended
	for interval := self.settings.WorkEventInterval; ; interval = min(2*interval, sidecarHarnessManageAgainMax) {
		isHeld := func() bool {
			state.lock.Lock()
			defer state.lock.Unlock()
			current.missed = true
			return state.hosts[current.name] == current
		}()
		if !isHeld || self.ctx().Err() != nil {
			return
		}
		if current.life.Err() == nil {
			self.managedStatus(current, "reconnecting")
			current.stop()
		}
		if _, err := self.openManagedRoute(self.ctx(), current.member, current.name, "", false, nil); err == nil {
			again := state.active(current.name)
			if again == nil || self.watchAgain(state, again, ended) == nil {
				return
			}
			current = again
		}
		select {
		case <-self.ctx().Done():
			return
		case <-self.clock.After(interval):
		}
	}
}

// Watches by view what ended watched, but for the agents that closed since.
func (self *SidecarHarness) watchAgain(state *sidecarManagedHarnesses, view *sidecarManagedHarness, ended *sidecarManagedHarness) error {
	state.changes.Lock()
	defer state.changes.Unlock()
	if view.watching || ended.options == nil {
		return nil
	}
	options := &sidecar.HarnessWatchOptions{Level: ended.options.Level}
	func() {
		state.lock.Lock()
		defer state.lock.Unlock()
		for _, agentId := range ended.options.Agents {
			if state.agents[agentId] == view {
				options.Agents = append(options.Agents, agentId)
			}
		}
	}()
	if 0 < len(ended.options.Agents) && len(options.Agents) == 0 {
		return nil
	}
	return self.watchWithLock(state, view, options)
}

// between two tries to manage a harness again, at most
const sidecarHarnessManageAgainMax = 10 * time.Second

// Read the bounded queue without occupying a daemon session on a long
// poll. Only observation is repeated, never a person's instruction.
func (self *SidecarHarness) watchManaged(state *sidecarManagedHarnesses, view *sidecarManagedHarness) {
	reconnecting := false
	for view.life.Err() == nil {
		response, err := self.managedCall(view.life, view, "events", nil)
		if err != nil || response == nil || view.joined && response.Reconnecting {
			if view.life.Err() == nil {
				// a device over ur daemon is not managed again by itself: where the person's permission ended meanwhile, ur
				// would ask them for it, out of nowhere
				if view.session == "" && view.device == nil && sidecarHarnessErrorIs(err, sidecar.ErrHarnessRemoteMissed) {
					self.manageAgain(state, view)
					return
				}
				self.managedStatus(view, "detached")
				view.stop()
			}
			return
		}
		if response.Reconnecting != reconnecting {
			reconnecting = response.Reconnecting
			if reconnecting {
				// the dialogs the person was shown stay answerable: their agents wait for the answer over the next link too
				self.managedStatus(view, "reconnecting")
			} else {
				self.managedStatusOver(view, "attached", response.Gap)
			}
		} else if response.Gap {
			// an act of the person's dialed the host before this reader found the link down
			self.managedStatusOver(view, "attached", true)
		}
		for _, raw := range response.Events {
			var event sidecar.HarnessEvent
			if json.Unmarshal(raw, &event) != nil || event.Enclave != view.name || event.Seq == 0 || view.joined && event.UiRequest() != nil || !self.bindManagedAgent(state, view, event.Agent) {
				if view.joined && view.life.Err() == nil {
					self.managedStatus(view, "detached")
				}
				view.stop()
				return
			}
			if request := event.UiRequest(); request != nil {
				state.lock.Lock()
				_, duplicate := state.dialogs[request.Id]
				if !duplicate {
					state.dialogs[request.Id] = view
				}
				state.lock.Unlock()
				if duplicate {
					view.stop()
					return
				}
			}
			self.managedEvent(&event)
		}
		if len(response.Events) == 0 {
			select {
			case <-view.life.Done():
				return
			case <-self.clock.After(self.settings.WorkEventInterval):
			}
		}
	}
}

// Forget the handle before releasing its sessions. Retain tombstones
// for any late agent and dialog actions.
func (self *SidecarHarness) releaseManaged(state *sidecarManagedHarnesses, view *sidecarManagedHarness) {
	state.lock.Lock()
	// the one in its place says how it stands
	isReplaced := view.missed && state.hosts[view.name] != view
	if state.hosts[view.name] == view {
		delete(state.hosts, view.name)
	}
	for id, current := range state.dialogs {
		if current == view {
			state.dialogs[id] = nil
		}
	}
	state.lock.Unlock()
	view.stop()
	self.managedCall(self.ctx(), view, "unmanage", nil)
	if !isReplaced {
		self.managedStatus(view, "detached")
	}
}

// Close this view's connection and session, leaving the host's agent running.
func (self *SidecarHarness) Unmanage(harness string) {
	harness = sidecarHarnessNameOf(harness)
	trace(func() {
		state := self.management()
		state.dropAsking(harness)
		state.changes.Lock()
		defer state.changes.Unlock()
		state.lock.Lock()
		view := state.hosts[harness]
		state.lock.Unlock()
		if view != nil {
			self.releaseManaged(state, view)
		}
	})
}

// A managed id cannot select the daemon's local model, context or close
// command, even after management ends.
func (self *SidecarHarness) managedId(agent string) bool {
	self.stateLock.Lock()
	state := self.managed
	self.stateLock.Unlock()
	if state == nil {
		return false
	}
	_, known := state.viewOf(agent)
	return known
}

// Return JSON containing reference, network, device, purpose and
// fingerprint for this device's SSH key. The UI must present the public
// details to the person before confirming. No registration is filed.
func (self *SidecarHarness) PreviewRemoteKey() (string, error) {
	return traceWithReturnError(func() (string, error) {
		reply, err := self.managedCall(self.ctx(), nil, "register_key_preview", nil)
		if err != nil {
			return "", err
		}
		if reply.Key == nil || reply.Key.Reference == "" || reply.Key.Device == "" || reply.Key.Network == "" || reply.Key.Fingerprint == "" || reply.Key.Purpose != "ssh" {
			return "", errSidecarHarnessRequest
		}
		raw, err := json.Marshal(reply.Key)
		return string(raw), err
	})
}

// Ask another member to let this person manage the agents on the device of
// that sidecar id until expiresMillis, or only read where the request stands
// for 0. The UI must have the person confirm the device and the end first.
// Return JSON containing device, state, expires_ms and approval_id. The state
// is waiting, approved, granted, refused, no_rule, by_session (another
// person's own device, whose sessions are asked for one at a time, so nothing
// was asked) or none. Call it again to go
// on: an open request is never filed twice, and an owner's approval is taken
// up by the next call. When granted, Manage takes the name device:<id>.
func (self *SidecarHarness) RequestManagement(device string, expiresMillis int64) (string, error) {
	device = idTextOf(device)
	return traceWithReturnError(func() (string, error) {
		if _, ok := givenId(device); !ok || expiresMillis < 0 {
			return "", errSidecarHarnessRequest
		}
		reply, err := self.managedCall(self.ctx(), nil, sidecar.HarnessRemoteRequestManage, &sidecar.HarnessManagementAsk{Device: device, ExpiresMs: expiresMillis})
		if err != nil {
			return "", err
		}
		if reply.Request == nil || reply.Request.Device != device || reply.Request.State == "" {
			return "", errSidecarHarnessRequest
		}
		raw, err := json.Marshal(reply.Request)
		return string(raw), err
	})
}

// Confirm one reference on its original control. A decline invalidates
// the reference. After any error a fresh review is required.
func (self *SidecarHarness) RegisterRemoteKey(reference string, confirmed bool) error {
	return traceWithError(func() error {
		if reference == "" {
			return errSidecarHarnessRequest
		}
		_, err := self.managedCall(self.ctx(), nil, "register_key", &sidecar.HarnessRemoteKeyConfirmation{Reference: reference, Confirmed: confirmed})
		return err
	})
}
