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

	"google.golang.org/protobuf/proto"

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
	item, err := self.shownPack(name, network)
	if err != nil {
		return nil, err
	}
	if !sidecarPackReady(item, name) || item.Live.RaiseOutcome != "" {
		return nil, errSidecarProgramsRequest
	}
	return item, nil
}

// The page an action is on: an installation's, or that of a setup which failed, whose one action is its Retry.
func (self *SidecarPrograms) controlledPack(request *sidecar.ProgramPackControl, network string) (*sidecar.ProgramImportProgress, error) {
	item, err := self.shownPack(request.Input, network)
	if err != nil {
		return nil, err
	}
	if !sidecarPackReady(item, request.Input) && !(request.Action == "retry" && sidecarPackSetupFailed(item, request.Input)) || item.Live.RaiseOutcome != "" {
		return nil, errSidecarProgramsRequest
	}
	return item, nil
}

// The one page of that name, an installation's or a setup's.
func (self *SidecarPrograms) shownPack(name, network string) (*sidecar.ProgramImportProgress, error) {
	if name == "" || !self.packCurrent(network) {
		return nil, errSidecarProgramsRequest
	}
	var items []*sidecar.ProgramImportProgress
	if local := self.args.local; local != nil {
		settings, err := local.ProgramPacks()
		if err != nil {
			return nil, err
		}
		items, err = settings.ShownPacks(self.ctx(), name)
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
	if !self.packCurrent(network) || len(items) != 1 {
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
	if !sidecarIsId(r.Enclave) || r.Task != "build" || r.Name != name || r.Removed || r.Fields == nil || r.Fields.Model == "" ||
		b.LimitNanoUsd == 0 || b.SpentNanoUsd != item.MonthSpentNanoUsd {
		return false
	}
	switch item.Phase {
	case "ready", "running", "failed", "stopped", "waking", "stopping":
		return true
	}
	return false
}

// A setup that failed installed nothing: it has no enclave, snapshot or month, and offers its Retry alone.
func sidecarPackSetupFailed(item *sidecar.ProgramImportProgress, name string) bool {
	if item == nil || item.Reference == nil || item.Live == nil {
		return false
	}
	r := item.Reference
	return item.Phase == "failed" && r.Task == "build" && r.Name == name && !r.Removed && r.Fields != nil && r.Enclave == "" && r.Snapshot == "" &&
		item.Live.Budget == nil && !item.Live.Talk && item.MonthSpentNanoUsd == 0 && len(item.Live.Actions) == 1 && item.Live.Actions[0].Action == "retry"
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
	case "wake":
		return item.Phase == "stopped"
	case "retry", "setup":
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
	if !sidecarPackSame(before.Reference, after.Reference, r.Action == "setup" || r.Action == "retry" && before.Reference.Enclave == "") {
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
	if r.Action != "wake" && after.Live.StopFirst != nil {
		return false
	}
	switch r.Action {
	case "stop":
		return (after.Phase == "stopped" || after.Phase == "stopping") && !after.Live.Talk
	case "wake":
		if after.Phase == "stopped" {
			// the plan's enclaves all run: it stays stopped, and the answer names another import to stop first
			first := after.Live.StopFirst
			return first != nil && first.Input != "" && first.Input != r.Input && first.Review != (sidecar.ProgramSha256{}) && after.Live.Log != "" && !after.Live.Talk
		}
		return after.Live.StopFirst == nil && (after.Phase == "ready" || after.Phase == "waking" || after.Phase == "running")
	case "retry", "setup":
		return after.Phase == "ready" || after.Phase == "waking" || after.Phase == "running"
	case "pull":
		return true
	}
	return false
}

// Whether both name one import with every choice the same. Where the action set it up, it has a new enclave with a new
// snapshot, and names the commit it was set up from.
func sidecarPackSame(before, after *sidecar.ProgramImportReference, setUp bool) bool {
	if setUp {
		if idTextOf(after.Enclave) == idTextOf(before.Enclave) || after.Snapshot == "" {
			return false
		}
		same := func(reference *sidecar.ProgramImportReference) *sidecar.ProgramImportReference {
			fields := proto.CloneOf(reference.Fields)
			fields.UpdateOf = ""
			return &sidecar.ProgramImportReference{Name: reference.Name, Task: reference.Task, Fields: fields, Removed: reference.Removed}
		}
		if before.Enclave != "" && after.Fields.UpdateOf != before.Fields.Commit || before.Enclave == "" && after.Fields.UpdateOf != before.Fields.UpdateOf {
			return false
		}
		before, after = same(before), same(after)
	} else {
		one, other := *before, *after
		one.Enclave, other.Enclave = idTextOf(one.Enclave), idTextOf(other.Enclave)
		before, after = &one, &other
	}
	a, err := json.Marshal(before)
	if err != nil {
		return false
	}
	b, err := json.Marshal(after)
	return err == nil && bytes.Equal(a, b)
}
