//go:build !ios_extension && !js

package sdk

// sidecar_other_devices_view_source.go -- Other devices over one Sidecar, on its
// core or its daemon (SidecarApprovals).

import (
	"context"
	"slices"

	"github.com/urnetwork/sidecar"
)

type sidecarOtherDevicesCoreSource struct {
	owner *Sidecar
}

// Opens Other devices for the member signed in to api. It shows nothing once
// they are not.
func (self *Sidecar) OpenOtherDevicesViewController(api *Api) *SidecarOtherDevicesViewController {
	return newSidecarOtherDevicesViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarOtherDevicesCoreSource{owner: self},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// The Sidecar's events, as a page hears those that may change its devices.
type sidecarOtherDevicesHears func()

func (self sidecarOtherDevicesHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && slices.Contains(sidecarApprovalEventKinds, event.Kind) {
		self()
	}
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarOtherDevicesHears(changed)).Close)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) devices(ctx context.Context) ([]*SidecarDevice, error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.ReadTimeout)
	defer cancel()
	return approvals.backend.devices(ctx)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) preview(ctx context.Context, device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return sidecarRevokeRefusalOf(errSidecarApprovalsUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.CallTimeout)
	defer cancel()
	return approvals.previewRevoke(ctx, sidecar.Id(device.SidecarId.id), ask.reason, ask.heldAtMillis, ask.sinceN)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) revoke(ctx context.Context, plan *SidecarRevokePlan, keyIds [][]byte) *SidecarResult {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return sidecarApprovalsResultOf("", errSidecarApprovalsUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.CallTimeout)
	defer cancel()
	return approvals.revoke(ctx, sidecar.Id(plan.PlanId.id), keyIds)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) hasPresence() bool {
	approvals := self.owner.GetApprovals()
	return approvals != nil && approvals.signer != nil && self.owner.ownPresenceId() != SidecarPresenceKeyLost
}
