//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_settings_defaults.go -- the defaults of the person's runs, between the core and Settings > Agents.

import (
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

// The defaults as the core gives them. A group with a choice or a field that
// this build does not know is not shown, so that saving another one does not
// write over it.
func sidecarAgentDefaultsOf(word string) (*sidecarAgentDefaults, error) {
	view := &struct {
		Text      string          `json:"text"`
		Vault     sidecar.Id      `json:"vault"`
		ChangedAt time.Time       `json:"changed_at"`
		Parallel  json.RawMessage `json:"parallel"`
		Deadline  json.RawMessage `json:"deadline"`
	}{}
	if err := json.Unmarshal([]byte(word), view); err != nil {
		return nil, err
	}
	defaults := &sidecarAgentDefaults{
		vault: view.Vault.String(), writable: view.Vault != sidecar.Id{}, instructionsByteCount: len(view.Text), instructionsChangedTime: view.ChangedAt,
	}
	parallel := &sidecar.HarnessParallelDefaults{}
	if sidecarAgentGroupOf(view.Parallel, parallel, "hedge", "when_busy") {
		if shown := (sidecarAgentParallel{hedge: string(parallel.Hedge), whenBusy: string(parallel.WhenBusy)}); shown.valid() {
			defaults.parallel = &shown
		}
	}
	deadline := &sidecar.HarnessDeadlineDefaults{}
	if sidecarAgentGroupOf(view.Deadline, deadline, "default_minutes", "proposal_cap_minutes", "notify_first_pass") {
		shown := sidecarAgentDeadlines{defaultMinutes: deadline.DefaultMinutes, proposalCapMinutes: deadline.ProposalCapMinutes, notifyFirstPass: deadline.NotifyFirstPass}
		if shown.valid() {
			defaults.deadlines = &shown
		}
	}
	return defaults, nil
}

// Reads a group that has exactly these fields, each with a value.
func sidecarAgentGroupOf(word json.RawMessage, group any, names ...string) bool {
	fields := map[string]json.RawMessage{}
	if len(word) == 0 || json.Unmarshal(word, &fields) != nil || len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		if field, ok := fields[name]; !ok || string(field) == "null" {
			return false
		}
	}
	return json.Unmarshal(word, group) == nil
}

func (self sidecarAgentParallel) core() sidecar.HarnessParallelDefaults {
	return sidecar.HarnessParallelDefaults{Hedge: sidecar.HarnessHedge(self.hedge), WhenBusy: sidecar.HarnessWhenBusy(self.whenBusy)}
}

func (self sidecarAgentDeadlines) core() sidecar.HarnessDeadlineDefaults {
	return sidecar.HarnessDeadlineDefaults{DefaultMinutes: self.defaultMinutes, ProposalCapMinutes: self.proposalCapMinutes, NotifyFirstPass: self.notifyFirstPass}
}
