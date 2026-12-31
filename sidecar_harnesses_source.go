//go:build !ios_extension && !js

package sdk

// sidecar_harnesses_source.go -- the harnesses screen's reads and the review of this device's SSH key: the member's
// list from the core or the daemon, and this device's own harness, the one the bot opened on this Sidecar.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

// See sidecarHarnessesSource.
func (self *sidecarHarnessesListSource) here(ctx context.Context) (*SidecarHarnessHere, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return &SidecarHarnessHere{Status: SidecarHarnessNotOpen}, nil
	}
	agents := harness.agentStates()
	here := &SidecarHarnessHere{Status: SidecarHarnessReady, AgentCount: sidecar.HarnessSessionCount(agents)}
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
		!sidecarIsId(preview.Network) || idTextOf(preview.Network) != idTextOf(networkId) ||
		!sidecarIsId(preview.Device) || idTextOf(preview.Device) != idTextOf(deviceId) {
		return nil, preview.Reference, errSidecarHarnessKeyReview
	}
	return &sidecarHarnessKeyReview{
		networkId:   idTextOf(preview.Network),
		deviceId:    idTextOf(preview.Device),
		fingerprint: preview.Fingerprint,
	}, preview.Reference, nil
}
