//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_agent.go -- a teammate's request for one of the person's
// sessions, as Pending approvals shows it: who asks and on which device, for
// which session, whether they only see it work or also give it tasks, up to
// which limit and until when, and what they have there already. It is one of the
// core's own requests and is decided like any other, yes or no to what is
// asked: a shorter time, another level or another limit can't be chosen.

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// What a request for a session asks. The names of the person and of their device
// are the network's own. Reason is what the person wrote.
type SidecarApprovalAgent struct {
	// the session's name on this very device, "" for one that isn't open here
	AgentName string `json:"agent_name"`
	// the address of who asks, and their device's name; "" where the network has
	// none. The access is for that device alone
	PersonName string `json:"person_name"`
	DeviceName string `json:"device_name"`
	// a SidecarAgentLevel* value
	LevelId string `json:"level_id"`
	// at the prompt level the most their work may cost, in dollars, else ""
	LimitText string `json:"limit_text"`
	// the harness that the session is in, "" where it isn't known here, and whether
	// that is another maker's: a copy of the session is worked on, not it
	HarnessName string `json:"harness_name"`
	IsCopied    bool   `json:"is_copied"`
	// when the access ends, in unix milliseconds
	UntilMillis int64  `json:"until_millis"`
	Reason      string `json:"reason"`
	// they have access there already, which an approval ends: at which level, and
	// until when
	Replaces            bool   `json:"replaces"`
	ReplacesLevelId     string `json:"replaces_level_id"`
	ReplacesUntilMillis int64  `json:"replaces_until_millis"`
}

// nil for nil.
func sidecarApprovalAgentOf(facts *sidecar.TeamAgentRequestFacts) *SidecarApprovalAgent {
	if facts == nil {
		return nil
	}
	levelId := string(facts.Level)
	agent := &SidecarApprovalAgent{
		AgentName: sidecarViewLine(facts.AgentName), PersonName: sidecarViewLine(facts.MemberName), DeviceName: sidecarViewLine(facts.DeviceName),
		LevelId: levelId, LimitText: sidecarTeamAgentLimitText(levelId, sidecarTeamAgentNanoUsd(facts.LimitNanoUsd)),
		HarnessName: sidecarTeamAgentHarnessName(facts.HarnessName), IsCopied: facts.Copied,
		UntilMillis: facts.UntilMillis, Reason: sidecarShownText(facts.Reason),
	}
	if stands := facts.Replaces; stands != nil {
		agent.Replaces, agent.ReplacesLevelId, agent.ReplacesUntilMillis = true, string(stands.Level), stands.UntilMillis
	}
	return agent
}

// Shows a teammate's request for a session, beside what the core's own page says
// of it. nil for every other item.
func (self *SidecarApprovalDetail) showAgent(agent *SidecarApprovalAgent) {
	if agent == nil {
		return
	}
	self.KindId, self.ActionId = SidecarApprovalKindAgentRequest, SidecarApprovalKindAgentRequest
	if agent.DeviceName != "" {
		self.DeviceName = agent.DeviceName
	}
	self.Subject = agent.AgentName
	if agent.Reason != "" && !slices.ContainsFunc(self.Fields.getAll(), func(field *SidecarApprovalField) bool { return field.LabelId == SidecarApprovalFieldReason }) {
		self.addField(SidecarApprovalFieldReason, agent.Reason)
	}
	self.Agent = agent
}

// A value of its own for an app. nil for nil.
func (self *SidecarApprovalAgent) copied() *SidecarApprovalAgent {
	if self == nil {
		return nil
	}
	copied := *self
	return &copied
}
