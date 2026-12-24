//go:build !ios_extension && !js

package sdk

// sidecar_sessions_source.go -- the sessions screen's reads and acts, over the harness the bot opened on this Sidecar,
// in this process or in the daemon. Nothing here opens one. What the record and the models wrote is cleaned here, so
// the controller holds only ids, times and text that can be drawn.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// See sidecarSessionsSource.
type sidecarSessionsHarnessSource struct {
	owner *Sidecar
	// who the search and a joined session are for, as the app is signed in
	person sidecarViewPerson
	member sidecarViewMember
	// the most characters of a joined message kept
	messageCharCount int
}

func newSidecarSessionsSource(owner *Sidecar, member sidecarViewMember) sidecarSessionsSource {
	self := &sidecarSessionsHarnessSource{
		owner:            owner,
		messageCharCount: defaultSidecarSessionsSettings().JoinMessageCharCount,
	}
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		self.person, self.member = signedIn.person, member
	}
	return self
}

// The bot has no harness open here, so its sessions cannot be read.
var errSidecarSessionsNoHarness = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarSessionErrorNoHarness}

func (self *sidecarSessionsHarnessSource) harness() (*SidecarHarness, error) {
	if harness := self.owner.botHarness(); harness != nil {
		return harness, nil
	}
	return nil, errSidecarSessionsNoHarness
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) read(ctx context.Context) (*sidecarSessionsRead, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	read := &sidecarSessionsRead{}
	if deviceId := self.owner.GetSidecarId(); deviceId != nil {
		read.deviceId = deviceId.String()
	}
	read.runs, read.runsErr = self.runs(ctx, harness)
	// after the runs, so an agent that started meanwhile is among them
	if read.agents, err = self.agentsOf(harness); err != nil {
		return nil, err
	}
	read.deviceNames = sidecarDeviceNames(ctx, self.owner)
	read.joinDeniedBy = self.joinDeniedBy(read)
	return read, nil
}

// Why no session that another device runs can be joined from here, as the member's list of devices says it. It is asked
// for only where there is such a session. A list that can't be read says nothing: joining answers for itself then.
func (self *sidecarSessionsHarnessSource) joinDeniedBy(read *sidecarSessionsRead) string {
	heldElsewhere := slices.ContainsFunc(read.runs, func(run sidecarSessionRun) bool {
		return run.claimKnown && run.holder != "" && run.holder != sidecarSessionHolderDevice+read.deviceId
	})
	if !heldElsewhere || self.member == nil {
		return ""
	}
	listJson, err := self.owner.RemoteHarnesses().ListForMember(self.person.memberId.String())
	if errors.Is(sidecarRemoteError(err), errSidecarRemoteNoMethod) {
		return SidecarErrorUnsupported
	}
	listed := struct {
		DevicesDeniedBy string `json:"devices_denied_by"`
	}{}
	if err != nil || json.Unmarshal([]byte(listJson), &listed) != nil {
		return ""
	}
	return sidecarHarnessesDeniedByOf(listed.DevicesDeniedBy)
}

// The member's devices' names by their ids, those that can be read. Names are for people alone: a device without one is
// still told by its id.
func sidecarDeviceNames(ctx context.Context, owner *Sidecar) map[string]string {
	names := map[string]string{}
	approvals := owner.GetApprovals()
	if approvals == nil {
		return names
	}
	devices, err := approvals.backend.devices(ctx)
	if err != nil {
		return names
	}
	for _, device := range devices {
		names[device.SidecarId.String()] = sidecarSessionLine(device.Name)
	}
	return names
}

func (self *sidecarSessionsHarnessSource) runs(ctx context.Context, harness *SidecarHarness) ([]sidecarSessionRun, error) {
	storage, err := harness.storageOf()
	if err != nil {
		return nil, err
	}
	sizes, err := storage.Runs(ctx, &sidecar.SessionSizesFilter{})
	if err != nil {
		return nil, sidecarSessionErrorOf(err)
	}
	if sizes == nil {
		return nil, errSidecarHarnessRequest
	}
	runs := make([]sidecarSessionRun, 0, len(sizes.Runs))
	for _, size := range sizes.Runs {
		if run, ok := sidecarSessionRunOf(size); ok {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// One run; false for one with no id. Who holds it is known only as the record's one verified claim says: anything else
// it might say is not known, never free.
func sidecarSessionRunOf(size *sidecar.SessionRunSize) (sidecarSessionRun, bool) {
	if size == nil || size.RunId == (sidecar.Id{}) {
		return sidecarSessionRun{}, false
	}
	run := sidecarSessionRun{
		runId: size.RunId.String(),
		label: sidecarSessionLine(size.AgentLabel),
		// 0 is a run the record does not list
		lastMillis: max(size.LastMillis, 1),
	}
	if size.WriterSidecarId != (sidecar.Id{}) {
		run.deviceId = size.WriterSidecarId.String()
	}
	if before := size.ContinuesRunId; before != nil && *before != (sidecar.Id{}) {
		run.continuesRunId = before.String()
	}
	if size.ClaimKnown && sidecarSessionClaimsValid([]*sidecar.SessionRunSize{size}) {
		run.claimKnown = true
		if 0 < len(size.ClaimedBy) {
			run.holder = size.ClaimedBy[0]
		}
	}
	return run, true
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) agents(ctx context.Context) ([]sidecarSessionAgent, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return self.agentsOf(harness)
}

func (self *sidecarSessionsHarnessSource) agentsOf(harness *SidecarHarness) ([]sidecarSessionAgent, error) {
	agents := []sidecarSessionAgent{}
	for _, state := range harness.agentStates() {
		agents = append(agents, sidecarSessionAgent{
			agentId:       state.Agent,
			name:          sidecarSessionLine(state.Name),
			runId:         state.Run,
			running:       state.Running,
			contextTokens: state.ContextTokens,
			contextWindow: state.ContextWindow,
		})
	}
	return agents, nil
}

// See sidecarSessionsSource. In this process it is the member's own search, which proves the member and what they may
// read; the daemon searches for the member it is enrolled as.
func (self *sidecarSessionsHarnessSource) search(ctx context.Context, query string) (*sidecarSessionsFound, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	result := &sidecar.SessionSearchResult{}
	if harness.harness != nil && harness.args != nil && harness.args.local != nil {
		answer, err := harness.args.local.SearchSessionsForMember(ctx, self.person.networkId, self.person.memberId, harness.harness, query)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(answer), result); err != nil {
			return nil, err
		}
	} else {
		storage, err := harness.storageOf()
		if err != nil {
			return nil, err
		}
		if result, err = storage.SearchRuns(ctx, &sidecar.SessionSearchFilter{Query: query}); err != nil {
			return nil, sidecarSessionErrorOf(err)
		}
	}
	return sidecarSessionsFoundOf(result), nil
}

func sidecarSessionsFoundOf(result *sidecar.SessionSearchResult) *sidecarSessionsFound {
	found := &sidecarSessionsFound{}
	for _, size := range result.Runs {
		run, ok := sidecarSessionRunOf(size)
		if !ok {
			// a result that cannot be read whole is not said to be complete
			found.partial = true
			continue
		}
		match := sidecarSessionMatch{run: run}
		for _, path := range size.FilePaths {
			if !sidecarSessionFilePath(path, size.AgentId != nil) {
				continue
			}
			file := SidecarSessionFile{Path: path}
			if size.AgentId != nil && !strings.HasPrefix(path, "ur://") {
				file.AgentId = size.AgentId.String()
			}
			match.files = append(match.files, file)
		}
		found.matches = append(found.matches, match)
	}
	if incomplete := result.Incomplete; incomplete != nil {
		found.unavailable = incomplete.HistoryUnavailable
		found.partial = found.partial || incomplete.StoppedEarly || 0 < len(incomplete.NotSearched) || 0 < len(incomplete.PartiallySearched)
	}
	return found
}

func sidecarSessionSpecOf(runId string, model string) (*sidecar.SessionContinueSpec, error) {
	id, err := sidecar.ParseId(runId)
	if err != nil || id == (sidecar.Id{}) {
		return nil, errSidecarHarnessRequest
	}
	return &sidecar.SessionContinueSpec{RunId: id, Act: sidecar.SessionContinueActContinue, Model: model}, nil
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) plan(ctx context.Context, runId string, model string) (*sidecarSessionPlan, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	spec, err := sidecarSessionSpecOf(runId, model)
	if err != nil {
		return nil, err
	}
	history, err := harness.historyOf()
	if err != nil {
		return nil, err
	}
	plan, err := history.ContinuePlan(ctx, spec)
	if err != nil {
		return nil, sidecarSessionErrorOf(err)
	}
	planned := &sidecarSessionPlan{
		runId:        plan.RunId.String(),
		model:        sidecarSessionLine(plan.Model),
		oldModel:     sidecarSessionLine(plan.PreviousModel),
		oldModelHere: plan.PreviousModelHere,
		tainted:      plan.Tainted,
		private:      plan.Private,
		limitedUse:   plan.LimitedUse,
		cut:          plan.Cut || 0 < plan.PrunedPartCount,
		live:         plan.Live,
		liveUnknown:  plan.LiveUnknown != "",
	}
	if plan.WriterSidecarId != (sidecar.Id{}) {
		planned.deviceId = plan.WriterSidecarId.String()
	}
	return planned, nil
}

// See sidecarSessionsSource. The person confirmed the plan shown for this run and model; the core refuses a run that
// went live since.
func (self *sidecarSessionsHarnessSource) continueRun(ctx context.Context, runId string, model string) (string, error) {
	harness, err := self.harness()
	if err != nil {
		return "", err
	}
	spec, err := sidecarSessionSpecOf(runId, model)
	if err != nil {
		return "", err
	}
	continued, err := harness.continueRun(ctx, spec)
	if err != nil {
		return "", sidecarSessionErrorOf(err)
	}
	if continued.AgentId == (sidecar.Id{}) {
		return "", nil
	}
	return continued.AgentId.String(), nil
}

// The refusals the screen has words for.
func sidecarSessionErrorOf(err error) error {
	id := ""
	switch {
	case errors.Is(err, sidecar.ErrSessionContinueLive):
		id = SidecarSessionErrorLive
	case errors.Is(err, sidecar.ErrSessionContinueUnheld):
		id = SidecarSessionErrorNotHeld
	case errors.Is(err, sidecar.ErrSessionContinueRefused):
		id = SidecarSessionErrorContext
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	default:
		return err
	}
	return &sidecarReadError{id: id}
}

// One joined session, on the bot's harness.
type sidecarSessionHarnessLink struct {
	harness *SidecarHarness
	holder  string
	agentId string
	sub     Sub
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) join(ctx context.Context, deviceId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	link := &sidecarSessionHarnessLink{harness: harness, holder: sidecarSessionHolderDevice + deviceId}
	var member *sidecarHarnessMember
	if self.member != nil {
		member = &sidecarHarnessMember{id: self.person.memberId, current: self.member.current}
	}
	if link.agentId, err = harness.joinFor(ctx, member, link.holder, runId); err != nil {
		return nil, err
	}
	link.sub = harness.AddListener(&sidecarSessionHarnessListener{
		holder:           link.holder,
		agentId:          link.agentId,
		messageCharCount: self.messageCharCount,
		receive:          receive,
	})
	options, err := json.Marshal(&sidecar.HarnessWatchOptions{Agents: []string{link.agentId}})
	if err == nil {
		err = harness.Watch(link.holder, string(options))
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		link.close()
		return nil, err
	}
	return link, nil
}

// See sidecarSessionsSource. ur daemon opens none of them: the core keeps a joined session's files open for its whole
// process, and any program of this computer's user may call ur (COMPUTE §7.10, decided 2026-12-23).
func (self *sidecarSessionsHarnessSource) joinedFilesElsewhere() bool {
	_, remote := self.owner.backends()
	return remote != nil
}

// See sidecarSessionLink.
func (self *sidecarSessionHarnessLink) prompt(ctx context.Context, text string) error {
	return self.harness.Prompt(self.agentId, text)
}

// See sidecarSessionLink. The agent goes on on its device.
func (self *sidecarSessionHarnessLink) close() {
	self.sub.Close()
	self.harness.Unmanage(self.holder)
}

// The messages of the one joined agent, out of all that the harness says. An event of any other device or agent is not
// read past its envelope, and nothing in a message is followed as an instruction.
type sidecarSessionHarnessListener struct {
	holder           string
	agentId          string
	messageCharCount int
	receive          func(message *sidecarSessionMessage)
}

// See SidecarHarnessListener.
func (self *sidecarSessionHarnessListener) OnEvent(eventJson string) {
	event := &sidecar.HarnessEvent{}
	if json.Unmarshal([]byte(eventJson), event) != nil || event.Enclave != self.holder || event.Agent != self.agentId {
		return
	}
	switch event.Type {
	case sidecar.HarnessEventAttachStatus:
		var mode, harness, state string
		if event.Decode("mode", &mode) && event.Decode("harness", &harness) && event.Decode("state", &state) &&
			mode == "session" && harness == self.holder && state == "detached" {
			self.receive(nil)
		}
	case sidecar.HarnessEventMessageStart, sidecar.HarnessEventMessageEnd:
		var message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		person := event.Type == sidecar.HarnessEventMessageStart
		role := "assistant"
		if person {
			role = "user"
		}
		if event.Seq == 0 || !event.Decode("message", &message) || message.Role != role {
			return
		}
		text := sidecar.HarnessSanitize(sidecarSessionContentText(message.Content))
		self.receive(&sidecarSessionMessage{
			sequence: int64(event.Seq),
			person:   person,
			text:     sidecarSessionTextEnd(text, self.messageCharCount),
		})
	}
}

// The text of a message's content: a string, or the text parts of a list.
func sidecarSessionContentText(content json.RawMessage) string {
	text := ""
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	parts := []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	texts := []string{}
	for _, part := range parts {
		if part.Type == "text" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "")
}

// The last charCount characters of text.
func sidecarSessionTextEnd(text string, charCount int) string {
	if len(text) <= charCount {
		return text
	}
	start := len(text)
	for ; 0 < start && 0 < charCount; charCount -= 1 {
		_, size := utf8.DecodeLastRuneInString(text[:start])
		start -= size
	}
	return text[start:]
}

// Text on one line, without what draws nothing or turns the text around it.
func sidecarSessionLine(text string) string {
	return strings.TrimSpace(sidecar.HarnessSanitizeLine(strings.ReplaceAll(text, "\n", " ")))
}
