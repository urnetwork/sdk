//go:build !ios_extension && !js

package sdk

// sidecar_attached_source_opened.go -- the attached runs of this Sidecar's core, or of the daemon.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarAttachedCalls.
type sidecarAttachedOwnerCalls struct {
	owner *Sidecar
}

func newSidecarAttachedSource(owner *Sidecar) sidecarAttachedSource {
	return &sidecarAttachedRunsSource{sidecarAttachedCalls: &sidecarAttachedOwnerCalls{owner: owner}, sidecarModelTiersOwner: &sidecarModelTiersOwner{owner: owner}}
}

type sidecarAttachedChanged func()

// See SidecarHarnessRunsListener.
func (self sidecarAttachedChanged) HarnessRunsChanged() {
	self()
}

// See sidecarAttachedCalls.
func (self *sidecarAttachedOwnerCalls) watch(changed func()) Sub {
	return self.owner.HarnessRuns().AddListener(sidecarAttachedChanged(changed))
}

// See sidecarAttachedCalls.
func (self *sidecarAttachedOwnerCalls) call(ctx context.Context, method string, requestJson string) (string, error) {
	answer, err := self.owner.HarnessRuns().call(ctx, method, requestJson)
	if errors.Is(err, ErrSidecarComputeNotBuilt) {
		// said the way the core says it, as the page's half has no other
		err = sidecar.ErrAgentsUnavailable
	}
	return answer, err
}

// See sidecarAttachedCalls.
func (self *sidecarAttachedOwnerCalls) isLocal() bool {
	return self.owner.HarnessRuns().args.local != nil
}

// See sidecarAttachedCalls.
func (self *sidecarAttachedOwnerCalls) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, id)
}
