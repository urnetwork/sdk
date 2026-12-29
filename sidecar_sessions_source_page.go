//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_sessions_source_page.go -- the sessions of the harness in the core of ur.io's page Worker, and those
// that the member's other devices and enclaves have open.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarSessionsHarness.
type sidecarSessionsPageHarness struct {
	*sidecarPageHarness
}

func sidecarSessionsHarnessOf(owner *Sidecar, member sidecarViewMember) func() (sidecarSessionsHarness, error) {
	return func() (sidecarSessionsHarness, error) {
		page, err := sidecarPageHarnessOf(owner)
		if err != nil {
			return nil, errSidecarSessionsNoHarness
		}
		return &sidecarSessionsPageHarness{sidecarPageHarness: page}, nil
	}
}

// See sidecarSessionsHarnessSource. The page opens such a session as a whole thread, which says why it can't.
func sidecarSessionsDevicesDeniedByOf(owner *Sidecar, member sidecarViewMember) func() string {
	return nil
}

// See sidecarSessionsHarnessSource. The page's harness is its own.
func sidecarSessionsFilesElsewhereOf(owner *Sidecar) func() bool {
	return nil
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsPageHarness) deviceId() string {
	if identity := self.core.Identity(); identity != nil {
		return identity.SidecarId.String()
	}
	return ""
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsPageHarness) agents() []sidecarSessionAgent {
	agents := sidecarSessionWaitingAgents(self.harness.WaitingRuns())
	for _, state := range self.harness.AgentStates(self.ctx) {
		agents = append(agents, sidecarSessionAgent{
			agentId:       state.Agent,
			name:          sidecarSessionLine(state.Name),
			runId:         state.Run,
			running:       state.Running,
			cutOff:        state.CutOff,
			contextTokens: state.ContextTokens,
			contextWindow: state.ContextWindow,
			helper:        state.Session != "" || state.SessionElsewhere,
		})
	}
	return agents
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsPageHarness) runs(ctx context.Context) (*sidecar.SessionSizes, error) {
	return self.sizes(ctx, &sidecar.SessionSizesFilter{})
}

// The member's runs that filter names, of the member's own vault, and only while this page may read it.
func (self *sidecarSessionsPageHarness) sizes(ctx context.Context, filter *sidecar.SessionSizesFilter) (*sidecar.SessionSizes, error) {
	state, own := self.admission()
	if own == nil {
		return nil, errSidecarSessionsNoHarness
	}
	storage, err := self.core.SessionStorage()
	if err != nil {
		return nil, err
	}
	sizes, err := storage.Sizes(ctx, filter)
	if err != nil || sizes == nil {
		return nil, errors.Join(errSidecarSessionsRequest, err)
	}
	auth, sidecarId := sidecar.NewRecordAuthView(state), self.core.Identity().SidecarId
	if vault, ok := auth.Vault(own.MemberId); !ok || vault != sizes.LogId || !auth.Consented(vault, sidecarId) || !auth.Reads(vault, sidecarId) {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return sizes, nil
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsPageHarness) search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error) {
	state, own := self.admission()
	if own == nil {
		return nil, errSidecarSessionsNoHarness
	}
	return sidecarSessionsSearch(ctx, self.core, self.harness, state.NetworkId(), own.MemberId, query)
}

// See sidecarSessionsHarness.
func (self *sidecarSessionsPageHarness) plan(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinuePlan, error) {
	continues, err := self.core.SessionContinue()
	if err != nil {
		return nil, err
	}
	return continues.Plan(ctx, spec)
}

// See sidecarSessionsHarness. The person confirmed it on the page.
func (self *sidecarSessionsPageHarness) continueRun(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinued, error) {
	continues, err := self.core.SessionContinue()
	if err != nil {
		return nil, err
	}
	return continues.ContinueConfirmed(ctx, spec, sidecar.SidecarActConfirmed)
}

// See sidecarSessionsHarness. The list is for the member that this page is admitted as; one refused, as while the
// enrollment changes, lists nothing.
func (self *sidecarSessionsPageHarness) elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error) {
	_, own := self.admission()
	if own == nil {
		return nil, errSidecarSessionsNoHarness
	}
	answer, err := sidecarPageHarnessesOf(ctx, self.core, own.MemberId)
	if err != nil {
		return nil, err
	}
	return sidecarSessionsElsewhereOf(answer), nil
}

// See sidecarSessionsHarness. The page opens such a session itself, as a whole thread, by the row's harness, agent and
// run (js/cmd/sidecarwasm/harness_js.go).
func (self *sidecarSessionsPageHarness) join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error) {
	return nil, errSidecarSessionsNoHarness
}
