//go:build !ios_extension && (!js || sidecar_page)

// Bind a T57 action to the enrolled controller's current private card.
// An import name, an old review or a caller-supplied address grants nothing.
package sdk

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Require one spelling and one occurrence of every public input field.
// In particular the app can never choose the network or a billing agent.
func sidecarPackFields(text string, talk bool) bool {
	if !json.Valid([]byte(text)) {
		return false
	}
	d := json.NewDecoder(strings.NewReader(text))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	fields := map[string]bool{}
	var action string
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || fields[k] {
			return false
		}
		switch k {
		case "input", "review", "session", "action", "amount_nano_usd":
		default:
			return false
		}
		fields[k] = true
		if k == "action" {
			if d.Decode(&action) != nil {
				return false
			}
		} else if d.Decode(new(json.RawMessage)) != nil {
			return false
		}
	}
	if !fields["input"] || !fields["review"] {
		return false
	}
	if talk {
		return fields["session"] && len(fields) == 3
	}
	return fields["action"] && !fields["session"] && fields["amount_nano_usd"] == (action == "raise")
}

// A remote name is fixed before the read and carried through dispatch.
// A closing or changed backend cannot provide a result to this caller.
func (self *SidecarPrograms) packCurrent(network string) bool {
	return self.ctx().Err() == nil && (self.args.local != nil || self.args.remote != nil && network == sidecarSupportNetwork(self.args.remote))
}

// Read the actual installation in the same personal scope as the act.
func (self *SidecarPrograms) reviewedPack(name, network string) (*sidecar.ProgramImportProgress, error) {
	if name == "" || !self.packCurrent(network) {
		return nil, errSidecarProgramsRequest
	}
	var items []*sidecar.ProgramImportProgress
	if local := self.args.local; local != nil {
		settings, err := local.ProgramPacks()
		if err != nil {
			return nil, err
		}
		items, err = settings.InstalledPacks(self.ctx(), name)
		if err != nil {
			return nil, err
		}
	} else {
		request := &sidecar.ProgramPackRequest{Network: network, Input: name}
		err := self.args.remote.call(self.ctx(), sidecar.DaemonMethodPackList, request, false, &items)
		if err != nil {
			return nil, err
		}
	}
	if !self.packCurrent(network) || len(items) != 1 || !sidecarPackReady(items[0], name) || items[0].Live.RaiseOutcome != "" {
		return nil, errSidecarProgramsRequest
	}
	return items[0], nil
}

// Ordinary lists can show signed-only installations. Personal actions
// require the current receipt, the sealed version and its accounting.
func sidecarPackReady(item *sidecar.ProgramImportProgress, name string) bool {
	if item == nil || item.Reference == nil || item.Live == nil || item.Live.Budget == nil {
		return false
	}
	r, b := item.Reference, item.Live.Budget
	snapshot, err := hex.DecodeString(r.Snapshot)
	if err != nil || len(snapshot) != len(sidecar.ProgramSha256{}) || sidecar.ProgramSha256(snapshot) == (sidecar.ProgramSha256{}) || sidecar.ProgramSha256(snapshot).String() != r.Snapshot {
		return false
	}
	if _, err := time.Parse("2006-01", b.Period); err != nil {
		return false
	}
	id, err := sidecar.ParseId(r.Enclave)
	if err != nil || id == (sidecar.Id{}) || id.String() != r.Enclave || r.Task != "build" || r.Name != name || r.Removed || r.Fields == nil || r.Fields.Model == "" ||
		b.LimitNanoUsd == 0 || b.SpentNanoUsd != item.MonthSpentNanoUsd {
		return false
	}
	switch item.Phase {
	case "ready", "running", "failed", "stopped", "waking", "stopping":
		return true
	}
	return false
}

// Choose exactly one current action. Only a reviewed increase may supply
// a new ceiling, and the effective limit comes from the current ledger.
func sidecarPackPermits(item *sidecar.ProgramImportProgress, r *sidecar.ProgramPackControl) bool {
	var found bool
	for _, action := range item.Live.Actions {
		if action.Action != r.Action && action.Review != r.Review {
			continue
		}
		if found || action.Action != r.Action || action.Review != r.Review {
			return false
		}
		if r.Action == "pull" && (action.Pull == nil || action.Branch == "" || action.Pull.Branch != action.Branch) {
			return false
		}
		found = true
	}
	if !found {
		return false
	}
	b := item.Live.Budget
	switch r.Action {
	case "stop":
		return item.Phase == "running" || item.Phase == "ready"
	case "retry":
		return item.Phase == "failed"
	case "pull":
		return true
	case "raise":
		return b.SpentNanoUsd >= b.LimitNanoUsd && r.AmountNanoUsd > b.LimitNanoUsd && r.AmountNanoUsd <= math.MaxInt64
	}
	return false
}

// A service receipt cannot replace the approved source or the installed
// enclave. Echoed authority from a stale installation is never a result.
func sidecarPackReceipt(before, after *sidecar.ProgramImportProgress, r *sidecar.ProgramPackControl) bool {
	if !sidecarPackReady(after, r.Input) {
		return false
	}
	a, err := json.Marshal(before.Reference)
	if err != nil {
		return false
	}
	b, err := json.Marshal(after.Reference)
	if err != nil || !bytes.Equal(a, b) {
		return false
	}
	for _, act := range after.Live.Actions {
		if act.Review == r.Review {
			return false
		}
	}
	if r.Action == "raise" {
		old, now := before.Live.Budget, after.Live.Budget
		if old.Period != now.Period || before.Phase != after.Phase {
			return false
		}
		switch after.Live.RaiseOutcome {
		case "approval_pending":
			return now.LimitNanoUsd == old.LimitNanoUsd
		case "done":
			return now.LimitNanoUsd == r.AmountNanoUsd
		}
		return false
	}
	if after.Live.RaiseOutcome != "" {
		return false
	}
	switch r.Action {
	case "stop":
		return (after.Phase == "stopped" || after.Phase == "stopping") && !after.Live.Talk
	case "retry":
		return after.Phase == "ready" || after.Phase == "waking" || after.Phase == "running"
	case "pull":
		return true
	}
	return false
}
