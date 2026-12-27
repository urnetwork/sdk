//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bot_run_rows.go -- what the core says of the bot's sessions, models and agents, as the run's controller has it.

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

func sidecarBotRunAgentsOf(states []*sidecar.HarnessAgentState) []*sidecarBotRunAgent {
	agents := []*sidecarBotRunAgent{}
	for _, state := range states {
		agents = append(agents, &sidecarBotRunAgent{
			agentId:       state.Agent,
			runId:         state.Run,
			name:          sidecarSessionLine(state.Name),
			model:         state.Model,
			task:          state.Task,
			strengthId:    string(state.Strength),
			running:       state.Running,
			cutOff:        state.CutOff && !state.Running,
			tainted:       state.Tainted,
			contextTokens: max(0, state.ContextTokens),
			contextWindow: max(0, state.ContextWindow),
		})
	}
	return agents
}

// The models as the settings of now let them run: they can refuse one before the next listing says so.
func sidecarBotRunModelsOf(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) *sidecarBotRunModels {
	models := &sidecarBotRunModels{
		picks:        settings.Picks,
		defaultModel: settings.Default,
		teamFloor:    settings.McpReadRule == sidecar.ComputeModelRuleFloor,
		tierOff:      sidecarModelNotPrivateOff(settings) || settings.McpReadRule == sidecar.ComputeModelRuleTier,
		teamTierOff:  sidecarModelNetworkNotPrivateOff(settings),
		noModel:      sidecarNoModelOf(listing),
	}
	switch {
	case settings.McpReadRule == "" || settings.McpReadRule == sidecar.ComputeModelRuleFloor || settings.McpReadRule == sidecar.ComputeModelRuleTier:
		models.unreadable = settings.Unreadable
	default:
		// a rule that this version does not know
		models.unreadable = true
	}
	for _, listed := range listing.Entries {
		if listed == nil || listed.Name == "" {
			continue
		}
		entry := &sidecarBotRunModelEntry{
			name:     listed.Name,
			names:    slices.Clone(listed.Names),
			listed:   listed,
			seen:     sidecarBotModelSeenOf(listed.Label),
			attached: sidecarModelSessionEntry(listed) || sidecarBotAttachedName(listed.Name),
			ready: listed.Kind == sidecar.InferCatalogKindLocal && listed.Signed && listed.Local != nil &&
				listed.Local.State == sidecar.InferPullFileWhole,
		}
		if listed.Alias != "" {
			entry.names = append(entry.names, listed.Alias)
		}
		switch {
		case listed.RefusedBy == "":
		case listed.RefusedBy == sidecar.ComputeModelRuleFloor:
			entry.refused = SidecarBotHoldTeam
		case listed.RefusedBy == sidecar.ComputeModelRuleTier:
			entry.refused = SidecarBotHoldTierOff
		default:
			entry.refused = SidecarBotHoldRefused
		}
		entry.usable = !models.unreadable && listed.Unavailable == "" && listed.RefusedBy == "" &&
			(entry.attached || sidecarModelAllowed(listed, settings.Allow) && !sidecarModelTierIsOff(listed, settings))
		models.entries = append(models.entries, entry)
		// it is recommended by any of its names
		if listing.Recommended != "" && (listed.Name == listing.Recommended || slices.Contains(entry.names, listing.Recommended)) {
			models.recommended = listed.Name
		}
	}
	return models
}

func sidecarBotModelSeenOf(label sidecar.ComputeLabel) string {
	switch label {
	case sidecar.ComputeLabelLocal:
		return SidecarBotModelSeenDevice
	case sidecar.ComputeLabelA1, sidecar.ComputeLabelA2:
		return SidecarBotModelSeenTee
	case sidecar.ComputeLabelAp:
		return SidecarBotModelSeenTrusted
	case sidecar.ComputeLabelNone:
		return SidecarBotModelSeenProvider
	}
	return SidecarBotModelSeenUnknown
}

// The names of those of states whose session is open elsewhere. One that another device started has that one as its card's
// parent, and a connected harness's subagent has none.
func sidecarSubagentNamesOf(states []*sidecar.HarnessAgentState) map[string]bool {
	names := map[string]bool{}
	for _, state := range states {
		if state != nil && state.SessionElsewhere {
			names[state.Name] = true
		}
	}
	return names
}

// The sessions with an agent that is at work or waits, in all. states are the agents open here: a connected harness's
// subagent works in that one's session, which is none of Bot's, and so do its helpers.
func sidecarBotRunActivityOf(list *sidecar.AgentList, states []*sidecar.HarnessAgentState) *sidecarBotRunActivity {
	elsewhere := sidecarSubagentNamesOf(states)
	personName := string(sidecar.AgentNameMe)
	agents := []*sidecar.AgentListEntry{}
	for _, agent := range list.Agents {
		if agent == nil {
			continue
		}
		if agent.Person {
			personName = agent.Name
			continue
		}
		agents = append(agents, agent)
	}
	sessions := sidecar.HarnessSessionLeads(agents, func(agent **sidecar.AgentListEntry) (string, string) {
		if (*agent).Parent == personName {
			return (*agent).Name, ""
		}
		return (*agent).Name, (*agent).Parent
	})
	activity := &sidecarBotRunActivity{}
	active := map[string]bool{}
	for i, agent := range agents {
		if agent.Retired != "" || agent.State == "" || agent.State == string(sidecar.AgentStateOffline) || elsewhere[sessions[i]] {
			continue
		}
		active[sessions[i]] = true
		activity.wait = activity.wait || agent.State == string(sidecar.AgentStateWaiting)
	}
	activity.agentCount = int64(len(active))
	return activity
}

// Whether the first result of runId was just delivered, checked, and not yet looked at.
func sidecarBotFirstPassReady(card *sidecar.HarnessRunCard, runId string) bool {
	if card == nil || card.Clock.Run.String() != runId || card.Reviewed || card.Clock.FirstReady.IsZero() {
		return false
	}
	firsts := []sidecar.HarnessPassResult{}
	for _, result := range card.Results {
		if result.Index == 0 {
			firsts = append(firsts, result)
		}
	}
	return len(firsts) == 1 && firsts[0].Stage == "delivered" && firsts[0].Checks == "passed" && firsts[0].Notice &&
		firsts[0].At.Equal(card.Clock.FirstReady)
}

func sidecarBotSwitchOf(cost *sidecar.HarnessModelSwitchCost) (*sidecarBotRunSwitch, error) {
	shown := &sidecarBotRunSwitch{
		fromModel:     cost.From,
		toModel:       cost.To,
		contextTokens: int64(cost.ContextTokens),
		cachedPercent: int64(cost.CachedPercent),
		writeNanoUsd:  int64(cost.WriteNanoUsd),
		readNanoUsd:   int64(cost.ReadNanoUsd),
	}
	if min(shown.contextTokens, shown.cachedPercent, shown.writeNanoUsd, shown.readNanoUsd) < 0 || 100 < shown.cachedPercent {
		// a price that cannot be is not shown
		return nil, &sidecarReadError{}
	}
	return shown, nil
}
