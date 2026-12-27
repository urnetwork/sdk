//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_harnesses_rows.go -- the member's list of harnesses as the core answers it, read for a screen.

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The refusal code of a list the expected member does not own.
const sidecarRemoteHarnessesCodeRefused = "refused"

// Why a list was refused.
type sidecarRemoteHarnessesRefusal struct {
	Code string `json:"code"`
}

// The list answered something this build cannot place, so none of it is shown.
var errSidecarHarnessesAnswer = errors.New("the harnesses' answer cannot be read")

// The list as the screen has it. A row of a kind, a status or a reach that this build does not know, or one that says
// two things that cannot both be so, fails the whole of it: a harness is not shown as what it may not be.
func sidecarHarnessesAnswerOf(answerJson string) (*sidecarHarnessesAnswer, error) {
	listed := struct {
		sidecar.RemoteHarnessList
		Refusal *sidecarRemoteHarnessesRefusal `json:"refusal"`
	}{}
	if err := json.Unmarshal([]byte(answerJson), &listed); err != nil {
		return nil, err
	}
	if listed.Refusal != nil && listed.Refusal.Code == sidecarRemoteHarnessesCodeRefused {
		return &sidecarHarnessesAnswer{refused: true}, nil
	}
	if listed.Refusal != nil || listed.Harnesses == nil || listed.NotBuilt == nil {
		return nil, errSidecarHarnessesAnswer
	}
	answer := &sidecarHarnessesAnswer{
		enclavesListed: !slices.Contains(listed.NotBuilt, "enclaves"), devicesDeniedBy: sidecarHarnessesDeniedByOf(listed.DevicesDeniedBy),
	}
	keys := map[string]bool{}
	for _, entry := range listed.Harnesses {
		row, ok := sidecarHarnessRowOf(entry)
		if !ok || keys[row.Key] {
			return nil, errSidecarHarnessesAnswer
		}
		keys[row.Key] = true
		answer.rows = append(answer.rows, row)
	}
	return answer, nil
}

// Why none of the devices can be opened from here, as a screen has it: "" for none, and for a reason that this build has
// no words for.
func sidecarHarnessesDeniedByOf(reason string) string {
	if reason == sidecar.HarnessLinkUnlockUnsupported {
		return SidecarUnlockUnsupported
	}
	return sidecarHarnessDeniedByOf(reason)
}

// The core's reason as a screen has it, "" for one that this build has no words for.
func sidecarHarnessDeniedByOf(deniedBy string) string {
	switch deniedBy {
	case sidecar.RemoteHarnessDeniedByFeature:
		return SidecarHarnessDeniedByFeature
	case sidecar.RemoteHarnessDeniedByPolicy:
		return SidecarHarnessDeniedByPolicy
	case SidecarHarnessDeniedByDevice:
		return SidecarHarnessDeniedByDevice
	}
	return ""
}

func sidecarHarnessRowOf(entry *sidecar.RemoteHarnessListEntry) (*SidecarHarnessRow, bool) {
	if entry == nil {
		return nil, false
	}
	row := &SidecarHarnessRow{
		Key:    entry.Id,
		Kind:   entry.Kind,
		Name:   sidecarSessionLine(entry.Name),
		Agents: NewSidecarHarnessAgentRowList(),
	}
	if entry.Kind == SidecarHarnessEnclave {
		row.TierId, row.TierOff = sidecarModelTierIdOf(entry.Tier), entry.TierOff
	}
	target, ok := strings.CutPrefix(entry.Id, entry.Kind+":")
	if !ok || target == "" || strings.ContainsFunc(target, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return nil, false
	}
	answers := false
	switch {
	case entry.Kind == SidecarHarnessDevice && entry.State == "reachable" && sidecarIsId(target),
		entry.Kind == SidecarHarnessEnclave && entry.State == "running":
		answers = true
		row.Status = SidecarHarnessReady
	case entry.Kind == SidecarHarnessEnclave && entry.State == "unavailable":
		row.Status = SidecarHarnessStopped
	case entry.State == "unknown" && (entry.Kind == SidecarHarnessEnclave || sidecarIsId(target)):
		row.Status = SidecarHarnessUnknown
	case entry.State == "not answering" && (entry.Kind == SidecarHarnessEnclave || sidecarIsId(target)):
		row.Status = SidecarHarnessNotAnswering
	default:
		return nil, false
	}
	if entry.Kind != SidecarHarnessDevice && entry.Kind != SidecarHarnessEnclave {
		return nil, false
	}
	switch entry.Reach {
	case "allowed":
		// it was asked, so something is known of it
		if row.Status == SidecarHarnessUnknown {
			return nil, false
		}
	case "denied":
		if answers {
			return nil, false
		}
		row.Status = SidecarHarnessDenied
		row.DeniedBy = sidecarHarnessDeniedByOf(entry.DeniedBy)
	case sidecar.RemoteHarnessReachUnknown:
		if answers {
			return nil, false
		}
	default:
		return nil, false
	}
	if !answers && 0 < len(entry.Agents) {
		return nil, false
	}
	agentIds := map[sidecar.Id]bool{}
	sessions := sidecarSessionLeadsOf(entry.Agents, func(agent *sidecar.HarnessManageAgent) (sidecar.Id, sidecar.Id) {
		if agent.Parent == nil {
			return agent.Id, sidecar.Id{}
		}
		return agent.Id, *agent.Parent
	})
	shownOf := map[sidecar.Id]*SidecarHarnessAgentRow{}
	for i := range entry.Agents {
		agent := &entry.Agents[i]
		shown := &SidecarHarnessAgentRow{
			AgentId: agent.Id.String(),
			Name:    sidecarSessionLine(agent.Name),
			Model:   sidecarSessionLine(agent.Model),
			Status:  string(agent.Status),

			AgentCount: 1,
		}
		shown.ModelName = sidecarModelShownName(nil, shown.Model)
		offline := agent.Status == sidecar.AgentStateOffline
		if agent.Id == (sidecar.Id{}) || agentIds[agent.Id] || shown.Name == "" || agent.Run == (sidecar.Id{}) && !offline {
			return nil, false
		}
		if agent.Run != (sidecar.Id{}) {
			shown.RunId = agent.Run.String()
		}
		switch agent.Status {
		case sidecar.AgentStateWorking:
			row.Status = SidecarHarnessWorking
		case sidecar.AgentStateWaiting, sidecar.AgentStateIdle, sidecar.AgentStateBlocked, sidecar.AgentStateOffline:
		default:
			return nil, false
		}
		agentIds[agent.Id] = true
		session := shownOf[sessions[i]]
		if session == nil {
			shownOf[sessions[i]] = shown
			row.Agents.Add(shown)
			continue
		}
		// one session is one row: the leading agent's where it is there, with what any of its agents does
		shown.AgentCount += session.AgentCount
		if sidecarHarnessAgentRank(session.Status) > sidecarHarnessAgentRank(shown.Status) {
			shown.Status = session.Status
		}
		if agent.Id != sessions[i] {
			shown.AgentId, shown.RunId, shown.Name = session.AgentId, session.RunId, session.Name
			shown.Model, shown.ModelName = session.Model, session.ModelName
		}
		*session = *shown
	}
	return row, true
}

// What a session's row says first of its agents: one that waits for the person, then one that works, then one that is
// blocked.
func sidecarHarnessAgentRank(status string) int {
	return slices.Index([]string{SidecarHarnessAgentOffline, SidecarHarnessAgentIdle, SidecarHarnessAgentBlocked, SidecarHarnessAgentWorking, SidecarHarnessAgentWaiting}, status)
}

// The session of each of agents, by the agent that leads it: the first of those that started one another, also where it
// is not among them any more. idsOf answers an agent's own id and that of the one that started it, the zero one for none.
func sidecarSessionLeadsOf[T any, K comparable](agents []T, idsOf func(agent *T) (K, K)) []K {
	var none K
	startedBy := make(map[K]K, len(agents))
	for i := range agents {
		id, by := idsOf(&agents[i])
		startedBy[id] = by
	}
	leads := make([]K, len(agents))
	for i := range agents {
		lead, _ := idsOf(&agents[i])
		// other devices write these, so a loop among them ends too
		for range agents {
			by := startedBy[lead]
			if by == none || by == lead {
				break
			}
			lead = by
		}
		leads[i] = lead
	}
	return leads
}

// Whether text is an id, written as the core writes one.
func sidecarIsId(text string) bool {
	id, err := sidecar.ParseId(text)
	return err == nil && id != (sidecar.Id{}) && id.String() == text
}
