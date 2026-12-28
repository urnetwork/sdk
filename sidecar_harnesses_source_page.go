//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_harnesses_source_page.go -- the harnesses screen's reads from the core of ur.io's page Worker. A browser has
// no key for SSH.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarHarnessesSource.
type sidecarHarnessesPageSource struct {
	owner *Sidecar
}

func newSidecarHarnessesSource(owner *Sidecar, member sidecarViewMember) sidecarHarnessesSource {
	return &sidecarHarnessesPageSource{owner: owner}
}

// See sidecarHarnessesSource.
func (self *sidecarHarnessesPageSource) here(ctx context.Context) (*SidecarHarnessHere, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return &SidecarHarnessHere{Status: SidecarHarnessNotOpen}, nil
	}
	agents := page.harness.AgentStates(ctx)
	here := &SidecarHarnessHere{Status: SidecarHarnessReady, AgentCount: sidecar.HarnessSessionCount(agents)}
	for _, agent := range agents {
		if agent.Running {
			here.Status = SidecarHarnessWorking
		}
	}
	return here, nil
}

// See sidecarHarnessesSource.
func (self *sidecarHarnessesPageSource) list(ctx context.Context) (*sidecarHarnessesAnswer, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	_, own := sidecarPageAdmission(core)
	if own == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return sidecarPageHarnessesOf(ctx, core, own.MemberId)
}

// See sidecarHarnessesSource. The list's watch does not hear of the page's own agents.
func (self *sidecarHarnessesPageSource) watch(changed func()) Sub {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return newSub(func() {})
	}
	unwatch := core.WatchRemoteHarnesses(changed)
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return newSub(unwatch)
	}
	events := listenSidecarPageEvents(page.harness, func(event *sidecar.HarnessEvent) {
		switch event.Type {
		case sidecar.HarnessEventAgentStart, sidecar.HarnessEventAgentSettled:
			changed()
		}
	}, changed)
	return newSub(func() {
		events.close()
		unwatch()
	})
}

// See sidecarHarnessesSource.
func (self *sidecarHarnessesPageSource) reviewKey(ctx context.Context) (*sidecarHarnessKeyReview, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}
