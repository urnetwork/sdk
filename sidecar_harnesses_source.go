//go:build !ios_extension && !js

package sdk

// sidecar_harnesses_source.go -- the harnesses screen's reads and the review of this device's SSH key: the member's
// list from the core or the daemon, and this device's own harness, the one the bot opened on this Sidecar.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/sidecar"
)

// See sidecarHarnessesSource.
type sidecarHarnessesListSource struct {
	owner *Sidecar
	// whose list it is, as the app is signed in
	person sidecarViewPerson
}

func newSidecarHarnessesSource(owner *Sidecar, member sidecarViewMember) sidecarHarnessesSource {
	self := &sidecarHarnessesListSource{owner: owner}
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		self.person = signedIn.person
	}
	return self
}

// The list answered something this build cannot place, so none of it is shown.
var errSidecarHarnessesAnswer = errors.New("the harnesses' answer cannot be read")

// See sidecarHarnessesSource.
func (self *sidecarHarnessesListSource) here(ctx context.Context) (*SidecarHarnessHere, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return &SidecarHarnessHere{Status: SidecarHarnessNotOpen}, nil
	}
	agents := harness.agentStates()
	here := &SidecarHarnessHere{Status: SidecarHarnessReady, AgentCount: len(agents)}
	for _, agent := range agents {
		if agent.Running {
			here.Status = SidecarHarnessWorking
		}
	}
	return here, nil
}

// See sidecarHarnessesSource.
func (self *sidecarHarnessesListSource) list(ctx context.Context) (*sidecarHarnessesAnswer, error) {
	answerJson, err := self.owner.RemoteHarnesses().ListForMember(self.person.memberId.String())
	switch {
	case errors.Is(err, sidecar.ErrMemberTeamScopeRefused):
		// the paired list says it so
		return &sidecarHarnessesAnswer{refused: true}, nil
	case errors.Is(err, errSidecarRemoteOffline):
		return nil, &sidecarReadError{offline: true}
	case errors.Is(err, ErrSidecarComputeNotBuilt), errors.Is(err, errSidecarRemoteHarnessesNoCore):
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	case err != nil:
		return nil, err
	}
	return sidecarHarnessesAnswerOf(answerJson)
}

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
	for i := range entry.Agents {
		agent := &entry.Agents[i]
		shown := &SidecarHarnessAgentRow{
			AgentId: agent.Id.String(),
			Name:    sidecarSessionLine(agent.Name),
			Model:   sidecarSessionLine(agent.Model),
			Status:  string(agent.Status),
		}
		offline := agent.Status == sidecar.AgentStateOffline
		if agent.Id == (sidecar.Id{}) || agentIds[agent.Id] || shown.Name == "" || agent.Run == (sidecar.Id{}) && !offline {
			return nil, false
		}
		switch agent.Status {
		case sidecar.AgentStateWorking:
			row.Status = SidecarHarnessWorking
		case sidecar.AgentStateWaiting, sidecar.AgentStateIdle, sidecar.AgentStateBlocked, sidecar.AgentStateOffline:
		default:
			return nil, false
		}
		agentIds[agent.Id] = true
		row.Agents.Add(shown)
	}
	return row, true
}

// Whether text is an id, written as the core writes one.
func sidecarIsId(text string) bool {
	id, err := sidecar.ParseId(text)
	return err == nil && id != (sidecar.Id{}) && id.String() == text
}

// The member's list and this device's agents.
type sidecarHarnessesWatcher struct {
	changed func()
}

func (self *sidecarHarnessesWatcher) OnChange(changeJson string) {
	self.changed()
}

// See sidecarHarnessesSource.
func (self *sidecarHarnessesListSource) watch(changed func()) Sub {
	return self.owner.RemoteHarnesses().AddListenerForMember(self.person.memberId.String(), &sidecarHarnessesWatcher{changed: changed})
}

// See sidecarHarnessesSource. The reference of the review stays here, with the harness that gave it.
func (self *sidecarHarnessesListSource) reviewKey(ctx context.Context) (*sidecarHarnessKeyReview, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	previewJson, err := harness.PreviewRemoteKey()
	if err != nil {
		return nil, err
	}
	deviceId := ""
	if id := self.owner.GetSidecarId(); id != nil {
		deviceId = id.String()
	}
	review, reference, err := sidecarHarnessKeyReviewOf(previewJson, self.person.networkId.String(), deviceId)
	if err != nil {
		if reference != "" {
			harness.RegisterRemoteKey(reference, false)
		}
		return nil, err
	}
	once := sync.Once{}
	review.decide = func(ctx context.Context, agreed bool) error {
		err := errSidecarHarnessRequest
		once.Do(func() {
			err = harness.RegisterRemoteKey(reference, agreed)
		})
		return err
	}
	return review, nil
}

var errSidecarHarnessKeyReview = errors.New("the key's review is not of this device")

// The review of a key for SSH that is this device's in this network, with its fingerprint written the one way there is,
// so that what the person compares is the key. The reference is given with an error too, to decline it.
func sidecarHarnessKeyReviewOf(previewJson string, networkId string, deviceId string) (*sidecarHarnessKeyReview, string, error) {
	preview := &sidecar.HarnessRemoteKeyPreview{}
	if err := json.Unmarshal([]byte(previewJson), preview); err != nil {
		return nil, "", err
	}
	encoded, ok := strings.CutPrefix(preview.Fingerprint, "SHA256:")
	digest, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
	if !ok || err != nil || len(digest) != 32 || preview.Purpose != "ssh" || !sidecarIsId(preview.Reference) ||
		!sidecarIsId(preview.Network) || preview.Network != networkId || !sidecarIsId(preview.Device) || preview.Device != deviceId {
		return nil, preview.Reference, errSidecarHarnessKeyReview
	}
	return &sidecarHarnessKeyReview{
		networkId:   preview.Network,
		deviceId:    preview.Device,
		fingerprint: preview.Fingerprint,
	}, preview.Reference, nil
}
