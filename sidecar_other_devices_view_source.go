//go:build !ios_extension && !js

package sdk

// sidecar_other_devices_view_source.go -- Other devices over one Sidecar, on its
// core or its daemon (SidecarApprovals).

import (
	"context"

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
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, approvals.settings.CallTimeout)
	defer cancel()
	if ask.alarmId != nil {
		return approvals.previewAlarm(ctx, sidecar.Id(ask.alarmId.id))
	}
	return approvals.previewRevoke(ctx, sidecar.Id(device.SidecarId.id), ask.reason, ask.heldAtMillis, ask.sinceN)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) keep(ctx context.Context, plan *SidecarRevokePlan) (*sidecarRevokeKeep, error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return nil, errSidecarApprovalsUnavailable
	}
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, approvals.settings.CallTimeout)
	defer cancel()
	return approvals.revokeKeep(ctx, sidecar.Id(plan.PlanId.id))
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) canKeep() bool {
	return true
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) revoke(ctx context.Context, plan *SidecarRevokePlan, choice *sidecarRevokeChoice) (*SidecarResult, *sidecarRevokeOutcome) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return sidecarApprovalsResultOf("", errSidecarApprovalsUnavailable), nil
	}
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, approvals.settings.CallTimeout)
	defer cancel()
	return approvals.revoke(ctx, sidecar.Id(plan.PlanId.id), choice)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) hasPresence() bool {
	approvals := self.owner.GetApprovals()
	return approvals != nil && approvals.signer != nil && self.owner.ownPresenceId() != SidecarPresenceKeyLost
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesCoreSource) replaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	return self.owner.connectionReplaces(ctx)
}
