//go:build !ios_extension && !js

package sdk

// sidecar_sessions_source_harness.go -- the sessions of the harness that the bot opened on this Sidecar, in this process
// or in the daemon. Nothing here opens one.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// See sidecarSessionsHarness.
type sidecarSessionsOpenedHarness struct {
	owner   *Sidecar
	harness *SidecarHarness
	// who the search and a joined session are for, as the app is signed in
	person sidecarViewPerson
	// nil where the app names nobody
	member sidecarViewMember
	// the most characters of a joined message kept
	messageCharCount int
}

func sidecarSessionsHarnessOf(owner *Sidecar, member sidecarViewMember) func() (sidecarSessionsHarness, error) {
	person := sidecarViewPerson{}
	signedIn, ok := member.(*sidecarViewSignedIn)
	if ok {
		person = signedIn.person
	} else {
		member = nil
	}
	messageCharCount := defaultSidecarSessionsSettings().JoinMessageCharCount
	return func() (sidecarSessionsHarness, error) {
		harness := owner.botHarness()
		if harness == nil {
			return nil, errSidecarSessionsNoHarness
		}
		return &sidecarSessionsOpenedHarness{owner: owner, harness: harness, person: person, member: member, messageCharCount: messageCharCount}, nil
	}
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) deviceId() string {
	if deviceId := self.owner.GetSidecarId(); deviceId != nil {
		return deviceId.String()
	}
	return ""
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) agents() []sidecarSessionAgent {
	agents := []sidecarSessionAgent{}
	for _, state := range self.harness.agentStates() {
		agents = append(agents, sidecarSessionAgent{
			agentId:       state.Agent,
			name:          sidecarSessionLine(state.Name),
			runId:         state.Run,
			running:       state.Running,
			contextTokens: state.ContextTokens,
			contextWindow: state.ContextWindow,
		})
	}
	return agents
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) runs(ctx context.Context) (*sidecar.SessionSizes, error) {
	storage, err := self.harness.storageOf()
	if err != nil {
		return nil, err
	}
	return storage.Runs(ctx, &sidecar.SessionSizesFilter{})
}

// See sidecarSessionsHarness. The daemon searches for the member that it is enrolled as.
func (self *sidecarSessionsOpenedHarness) search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error) {
	if self.harness.harness != nil && self.harness.args != nil && self.harness.args.local != nil {
		return sidecarSessionsSearch(ctx, self.harness.args.local, self.harness.harness, self.person.networkId, self.person.memberId, query)
	}
	storage, err := self.harness.storageOf()
	if err != nil {
		return nil, err
	}
	return storage.SearchRuns(ctx, &sidecar.SessionSearchFilter{Query: query})
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) plan(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinuePlan, error) {
	history, err := self.harness.historyOf()
	if err != nil {
		return nil, err
	}
	return history.ContinuePlan(ctx, spec)
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) continueRun(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinued, error) {
	return self.harness.continueRun(ctx, spec)
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) deviceNames(ctx context.Context) map[string]string {
	return sidecarDeviceNames(ctx, self.owner)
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

// See sidecarSessionsHarness.
func (self *sidecarSessionsOpenedHarness) elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error) {
	harnesses := &sidecarHarnessesListSource{owner: self.owner, person: self.person}
	answer, err := harnesses.list(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarSessionsElsewhereOf(answer), nil
}

// Why no session of another device can be joined from here. A list that can't be read says nothing: joining answers for
// itself then.
func sidecarSessionsDevicesDeniedBy(owner *Sidecar, member sidecarViewMember) string {
	signedIn, ok := member.(*sidecarViewSignedIn)
	if !ok {
		return ""
	}
	listJson, err := owner.RemoteHarnesses().ListForMember(signedIn.person.memberId.String())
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

// ur daemon opens no file of a joined session: the core keeps a joined session's files open for its whole process, and
// any program of this computer's user may call ur (COMPUTE §7.10, decided 2026-12-23).
func sidecarSessionsFilesElsewhere(owner *Sidecar) bool {
	_, remote := owner.backends()
	return remote != nil
}

// One joined session, on the bot's harness.
type sidecarSessionHarnessLink struct {
	harness *SidecarHarness
	holder  string
	agentId string
	sub     Sub
}

// See sidecarSessionsSource. A device is joined, for prompts alone; an enclave has no holder but the member, so its one
// session is attached.
func (self *sidecarSessionsOpenedHarness) join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error) {
	harness := self.harness
	link := &sidecarSessionHarnessLink{harness: harness, holder: harnessId}
	var err error
	if strings.HasPrefix(harnessId, sidecarSessionHolderDevice) {
		var member *sidecarHarnessMember
		if self.member != nil {
			member = &sidecarHarnessMember{id: self.person.memberId, current: self.member.current}
		}
		link.agentId, err = harness.joinFor(ctx, member, harnessId, runId)
	} else {
		link.agentId, err = harness.Attach(harnessId, runId)
	}
	if err != nil {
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
