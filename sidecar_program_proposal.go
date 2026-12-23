//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_proposal.go -- a smaller program that a model makes of a
// program for one goal, before it is exported or shared (DESIGN-UI T15). It is a
// proposal until the person accepts it: nothing in it is an instruction to this
// app, and it is held to the program, the goal and the model they reviewed.

import (
	"reflect"
	"slices"
	"time"
)

// What the person reads before a model is asked for a smaller program. Immutable.
type SidecarProgramEditorTerms struct {
	// the goal as it will be sent, after the scans, and the model, untrusted
	Goal  string `json:"goal"`
	Model string `json:"model"`
	// it may read the program's history. That puts none of it in the file
	AllowHistory bool `json:"allow_history"`
}

type sidecarHeldEditor = sidecarHeldReview[SidecarProgramEditorTerms]

// The core's review of the editor (sidecar.ProgramEditorReview) for programId,
// asked with options.
func newSidecarProgramEditorReview(encoded []byte, programId string, options sidecarJsonObject, now time.Time) (*sidecarHeldEditor, error) {
	object := newSidecarJsonObject(encoded)
	held, open := newSidecarHeldReview[SidecarProgramEditorTerms](object, now)
	reviewedProgramId, _ := object.id("program_id")
	held.shown = &SidecarProgramEditorTerms{
		Goal: object.shownText("goal"), Model: object.shownText("model"), AllowHistory: object.flag("allow_history"),
	}
	if !open || reviewedProgramId != programId || held.shown.Goal == "" || held.shown.Model == "" ||
		!object.has("allow_history") || held.shown.AllowHistory != options.flag("allow_history") || !object.has("acknowledgment_required") {
		return nil, errSidecarReview
	}
	if object.flag("acknowledgment_required") {
		id, _ := object.text("disclosure_id")
		version, _ := object.count("disclosure_version")
		if id == "" || version == 0 {
			return nil, errSidecarReview
		}
		held.ask(SidecarReviewAskEditor, "", id, version)
	}
	return held, nil
}

// An agent of a proposal. Immutable: one that did not change is the same value.
type SidecarProposalAgent struct {
	// untrusted, all of it
	Name         string `json:"name"`
	Role         string `json:"role"`
	Model        string `json:"model"`
	Profile      string `json:"profile"`
	Instructions string `json:"instructions"`
	// characters of the instructions that can't be seen, which a model still reads
	HiddenCount int `json:"hidden_count"`
	// from the program's own instructions, nil for an agent that did not change.
	// All lines are removed for one that was left out
	Diff *SidecarDiffLineList `json:"diff"`
	// the program has it, and the proposal does not
	LeftOut bool `json:"left_out"`

	// it would run on a personal plan, which is chosen for this program by itself
	NeedsPlan    bool `json:"needs_plan"`
	PlanAccepted bool `json:"plan_accepted"`
}

type SidecarProposalAgentList struct {
	exportedList[*SidecarProposalAgent]
}

func NewSidecarProposalAgentList() *SidecarProposalAgentList {
	return &SidecarProposalAgentList{
		exportedList: *newExportedList[*SidecarProposalAgent](),
	}
}

// The edges of an object, false for one that is not whole or is of a kind this
// version does not know.
func (self sidecarJsonObject) edges(name string) (*SidecarProgramEdgeList, bool) {
	list := NewSidecarProgramEdgeList()
	objects, ok := self.wholeObjects(name)
	for _, one := range objects {
		kind, _ := one.text("kind")
		edge := &SidecarProgramEdge{From: one.shownText("from"), To: one.shownText("to"), Launches: kind == "launches"}
		if edge.From == "" || edge.To == "" || !edge.Launches && kind != "messages" {
			return nil, false
		}
		list.Add(edge)
	}
	return list, ok
}

// A piece of history the model named for the goal, which leaves with the file
// only when it is chosen. Immutable.
type SidecarProposalCitation struct {
	Key string `json:"key"`
	// the name of the agent whose history it is, untrusted
	Agent    string `json:"agent"`
	Included bool   `json:"included"`
}

type SidecarProposalCitationList struct {
	exportedList[*SidecarProposalCitation]
}

func NewSidecarProposalCitationList() *SidecarProposalCitationList {
	return &SidecarProposalCitationList{
		exportedList: *newExportedList[*SidecarProposalCitation](),
	}
}

// Immutable.
type SidecarProgramProposal struct {
	// for the decisions on it: they are refused for any other
	Version         int64 `json:"version"`
	ExpiresAtMillis int64 `json:"expires_at_millis"`

	// a model's words, untrusted
	Name        string `json:"name"`
	Description string `json:"description"`
	Goal        string `json:"goal"`
	Model       string `json:"model"`
	// it drew on what others wrote
	Untrusted bool `json:"untrusted"`

	// in the program's order, those left out after
	Agents    *SidecarProposalAgentList    `json:"agents"`
	Edges     *SidecarProgramEdgeList      `json:"edges"`
	Citations *SidecarProposalCitationList `json:"citations"`

	// each plan it needs was accepted, so it can be
	CanAccept bool `json:"can_accept"`
	// it was accepted: its program is saved, and a file of it can be reviewed
	Accepted bool `json:"accepted"`
}

// A proposal as the controller holds it, with the core's handle.
type sidecarHeldProposal struct {
	token     string
	programId string
	expiresAt time.Time
	shown     *SidecarProgramProposal
}

// A proposal (sidecar.ProgramEditorPreview) for programId from what the person
// reviewed, before for the proposal it follows, nil for the first. Every
// decision turns the handle over.
func newSidecarProgramProposal(encoded []byte, programId string, terms *SidecarProgramEditorTerms, before *sidecarHeldProposal, accepted bool, now time.Time) (*sidecarHeldProposal, error) {
	object := newSidecarJsonObject(encoded)
	expiresAt, _ := object.millis("expires")
	proposal := &SidecarProgramProposal{
		ExpiresAtMillis: expiresAt, Name: object.shownText("name"), Description: object.shownText("description"),
		Goal: object.shownText("goal"), Model: object.shownText("model"), Untrusted: object.flag("untrusted"),
		Agents: NewSidecarProposalAgentList(), Citations: NewSidecarProposalCitationList(), Accepted: accepted,
	}
	held := &sidecarHeldProposal{expiresAt: time.UnixMilli(expiresAt), shown: proposal}
	held.token, _ = object.text("proposal")
	held.programId, _ = object.id("program_id")
	parentId, _ := object.id("parent_id")
	agents, agentsRead := object.wholeObjects("agents")
	diffs, diffsRead := object.wholeObjects("diff")
	citations, citationsRead := object.wholeObjects("citations")
	var edgesRead bool
	proposal.Edges, edgesRead = object.edges("edges")
	if held.token == "" || expiresAt <= now.UnixMilli() || held.programId == "" || held.programId == programId || parentId != programId ||
		before != nil && before.token == held.token ||
		!object.has("untrusted") || object.flag("discarded") || !object.has("accepted") || object.flag("accepted") != accepted ||
		proposal.Model != terms.Model || proposal.Goal != terms.Goal ||
		!agentsRead || len(agents) == 0 || !diffsRead || !citationsRead || !edgesRead || 0 < len(citations) && !terms.AllowHistory {
		return nil, errSidecarReview
	}

	original := map[string]string{}
	order := []string{}
	for _, diff := range diffs {
		name := diff.exactText("agent")
		text, _ := diff.text("before")
		if _, twice := original[name]; name == "" || twice {
			return nil, errSidecarReview
		}
		original[name] = text
		order = append(order, name)
	}
	names := map[string]bool{}
	for _, one := range agents {
		agent := &SidecarProposalAgent{
			Name: one.exactText("name"), Role: one.shownText("role"), Model: one.exactText("model"), Profile: one.shownText("profile"),
			NeedsPlan: one.flag("plan_model"),
		}
		text, textRead := one.text("instructions")
		agent.Instructions = sidecarShownText(text)
		agent.HiddenCount = sidecarHiddenCount(text)
		if agent.Name == "" || names[agent.Name] || !textRead || agent.NeedsPlan && (agent.Model == "" || proposal.Name == "") {
			return nil, errSidecarReview
		}
		names[agent.Name] = true
		if diff := newSidecarLineDiff(sidecarShownText(original[agent.Name]), agent.Instructions); 0 < diff.Len() {
			agent.Diff = diff
		}
		proposal.Agents.Add(agent)
	}
	for _, name := range order {
		if !names[name] {
			proposal.Agents.Add(&SidecarProposalAgent{Name: name, LeftOut: true, Diff: newSidecarLineDiff(sidecarShownText(original[name]), "")})
		}
	}
	for _, one := range citations {
		citation := &SidecarProposalCitation{Agent: one.shownText("agent")}
		citation.Key = one.exactText("id")
		if citation.Key == "" || slices.ContainsFunc(proposal.Citations.getAll(), func(held *SidecarProposalCitation) bool { return held.Key == citation.Key }) {
			return nil, errSidecarReview
		}
		proposal.Citations.Add(citation)
	}
	// what was accepted is what was shown
	if accepted && (before == nil || !before.sameProgram(held)) {
		return nil, errSidecarReview
	}
	held.setCanAccept()
	return held, nil
}

// Whether two proposals are of the same agents and edges.
func (self *sidecarHeldProposal) sameProgram(other *sidecarHeldProposal) bool {
	said := func(held *sidecarHeldProposal) []SidecarProposalAgent {
		agents := []SidecarProposalAgent{}
		for _, agent := range held.shown.Agents.getAll() {
			one := *agent
			one.PlanAccepted = false
			agents = append(agents, one)
		}
		return agents
	}
	return self.programId == other.programId && reflect.DeepEqual(said(self), said(other)) && reflect.DeepEqual(self.shown.Edges, other.shown.Edges)
}

func (self *sidecarHeldProposal) setCanAccept() {
	self.shown.CanAccept = !self.shown.Accepted &&
		!slices.ContainsFunc(self.shown.Agents.getAll(), func(agent *SidecarProposalAgent) bool { return agent.NeedsPlan && !agent.PlanAccepted })
}

// The proposal with a plan accepted for one agent, or that taken back.
func (self *sidecarHeldProposal) withPlan(name string, accepted bool) *sidecarHeldProposal {
	next := *self
	shown := *self.shown
	next.shown = &shown
	shown.Agents = NewSidecarProposalAgentList()
	for _, agent := range self.shown.Agents.getAll() {
		if agent.Name == name && agent.NeedsPlan && agent.PlanAccepted != accepted {
			one := *agent
			one.PlanAccepted = accepted
			agent = &one
		}
		shown.Agents.Add(agent)
	}
	next.setCanAccept()
	return &next
}

// The accepted proposal with a piece of history chosen, or left out again.
func (self *sidecarHeldProposal) withCitation(key string, included bool) *sidecarHeldProposal {
	next := *self
	shown := *self.shown
	next.shown = &shown
	shown.Citations = NewSidecarProposalCitationList()
	for _, citation := range self.shown.Citations.getAll() {
		if citation.Key == key && citation.Included != included {
			one := *citation
			one.Included = included
			citation = &one
		}
		shown.Citations.Add(citation)
	}
	return &next
}

// The plans accepted, by agent: exactly those the proposal shown needs.
func (self *sidecarHeldProposal) plans() map[string]string {
	plans := map[string]string{}
	for _, agent := range self.shown.Agents.getAll() {
		if agent.NeedsPlan && agent.PlanAccepted {
			plans[agent.Name] = agent.Model
		}
	}
	return plans
}
