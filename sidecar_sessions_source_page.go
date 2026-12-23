//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_sessions_source_page.go -- the sessions of the harness in the core of ur.io's page Worker, and those
// that the member's other devices and enclaves have open.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarSessionsHarness.
type sidecarSessionsPageHarness struct {
	ctx     context.Context
	core    *sidecar.Sidecar
	harness *sidecar.Harness
}

func sidecarSessionsHarnessOf(owner *Sidecar, member sidecarViewMember) func() (sidecarSessionsHarness, error) {
	return func() (sidecarSessionsHarness, error) {
		core, _ := owner.viewBackends()
		if core == nil {
			return nil, errSidecarSessionsNoHarness
		}
		harness, err := core.Harness()
		if err != nil {
			return nil, errSidecarSessionsNoHarness
		}
		return &sidecarSessionsPageHarness{ctx: owner.ctx, core: core, harness: harness}, nil
	}
}

// The member's admission on this page's verified rows, with the state it stands in: nil where the page has none, as one
// that was opened as a burner.
func (self *sidecarSessionsPageHarness) admission() (*sidecar.ConfigState, *sidecar.AclSidecar) {
	replica := self.core.MemberReplica()
	if replica == nil {
		return nil, nil
	}
	config := replica.Config()
	if config == nil {
		return nil, nil
	}
	state := config.State()
	return state, sidecar.PageDeviceAdmission(state, self.core.Identity(), false)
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
	agents := []sidecarSessionAgent{}
	for _, agent := range self.harness.Agents() {
		tokens, window := sidecar.HarnessAgentContext(self.ctx, agent)
		agents = append(agents, sidecarSessionAgent{
			agentId:       agent.Id().String(),
			name:          sidecarSessionLine(agent.Name()),
			runId:         agent.Run().Id().String(),
			running:       agent.Running(),
			contextTokens: tokens,
			contextWindow: window,
		})
	}
	return agents
}

// See sidecarSessionsHarness. The list is of the member's own vault, and only while this page may read it.
func (self *sidecarSessionsPageHarness) runs(ctx context.Context) (*sidecar.SessionSizes, error) {
	state, own := self.admission()
	if own == nil {
		return nil, errSidecarSessionsNoHarness
	}
	storage, err := self.core.SessionStorage()
	if err != nil {
		return nil, err
	}
	sizes, err := storage.Sizes(ctx, &sidecar.SessionSizesFilter{})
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

// See sidecarSessionsHarness.
func (self *sidecarSessionsPageHarness) deviceNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	devices, err := self.core.Devices()
	if err != nil {
		return names
	}
	for _, device := range devices {
		names[device.SidecarId.String()] = sidecarSessionLine(device.Name)
	}
	return names
}

// See sidecarSessionsHarness. The list is for the member that this page is admitted as; one refused, as while the
// enrollment changes, lists nothing.
func (self *sidecarSessionsPageHarness) elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error) {
	_, own := self.admission()
	if own == nil {
		return nil, errSidecarSessionsNoHarness
	}
	list, err := self.core.RemoteHarnessListForMember(ctx, own.MemberId)
	if errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	answer, err := sidecarHarnessesAnswerOf(string(encoded))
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
