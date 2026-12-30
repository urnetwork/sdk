//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_account_sign_ins_source_page_js.go -- the sign-ins that go with the account on ur.io, over the core of the page's
// Worker. A token that this browser holds no copy of isn't ended at its company from here: that sign-in is named with its
// page there, and the deletion waits until the person goes on without it.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// See sidecarAccountSignInsSource.
type sidecarAccountSignInsPageSource struct {
	*sidecarNetworkMember
	owner *Sidecar
}

// The sign-ins of the member that the Worker's core is enrolled as.
func (self *Sidecar) OpenAccountSignInsViewController(api *Api) *SidecarAccountSignInsViewController {
	return newSidecarAccountSignInsViewController(self.ctx,
		&sidecarAccountSignInsPageSource{sidecarNetworkMember: newSidecarNetworkMember(self, api), owner: self}, defaultSidecarViewSettings())
}

// See sidecarAccountSignInsSource. The Worker holds no sign-in to the account: the page asks it before its press.
func (self *sidecarAccountSignInsPageSource) refused(ctx context.Context) bool {
	return false
}

func (self *sidecarAccountSignInsPageSource) connectionLeave() (context.Context, *sidecar.Sidecar, *sidecar.ConnectionLeave, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, nil, nil, errSidecarViewUnavailable
	}
	leave, err := core.ConnectionLeave()
	return self.owner.ctx, core, leave, err
}

// See sidecarAccountSignInsSource.
func (self *sidecarAccountSignInsPageSource) leavePlan() (string, error) {
	ctx, core, leave, err := self.connectionLeave()
	if err != nil {
		return "", err
	}
	plan, err := sidecar.SettledConnectionRead(ctx, core, leave.Plan)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(plan)
	return string(data), err
}

// See sidecarAccountSignInsSource. What a Leave left standing is an error here, and the view reads what that is.
func (self *sidecarAccountSignInsPageSource) leave(planJson string, anyway bool) (string, error) {
	plan := &sidecar.ConnectionLeavePlan{}
	if err := json.Unmarshal([]byte(planJson), plan); err != nil {
		return "", err
	}
	if plan.Connections == nil {
		return "", errSidecarAccountSignInsPlan
	}
	ctx, _, leave, err := self.connectionLeave()
	if err != nil {
		return "", err
	}
	left, err := leave.Leave(ctx, &sidecar.ConnectionLeaveArgs{Origin: sidecar.SidecarActConfirmed, RepoIds: plan.RepoIds(), LinkRepoIds: plan.LinkRepoIds(),
		Anyway: anyway})
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(left)
	return string(data), err
}
