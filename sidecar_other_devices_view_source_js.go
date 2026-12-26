//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_other_devices_view_source_js.go -- Other devices in ur.io's page
// Worker, on the core beside it.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarOtherDevicesPageSettings struct {
	// one read of the devices, or one plan
	ReadTimeout time.Duration
	// a revocation, with the person's passkey and the posts
	RevokeTimeout time.Duration
}

func defaultSidecarOtherDevicesPageSettings() *sidecarOtherDevicesPageSettings {
	return &sidecarOtherDevicesPageSettings{
		ReadTimeout:   10 * time.Second,
		RevokeTimeout: 2 * time.Minute,
	}
}

type sidecarOtherDevicesPageSource struct {
	owner *Sidecar
	// the person's own passkey, for as long as the page shows this
	check    sidecar.SidecarPresenceCheck
	settings *sidecarOtherDevicesPageSettings
}

// Opens Other devices for the member that the page's Worker is enrolled as, with the
// check that a revocation takes. The Worker ends the controller with the enrollment.
func (self *Sidecar) OpenOtherDevicesViewController(check sidecar.SidecarPresenceCheck) *SidecarOtherDevicesViewController {
	return newSidecarOtherDevicesViewController(
		self.ctx,
		nil,
		&sidecarOtherDevicesPageSource{owner: self, check: check, settings: defaultSidecarOtherDevicesPageSettings()},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesPageSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarOtherDevicesHears(changed)).Close)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesPageSource) devices(ctx context.Context) ([]*SidecarDevice, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	memberDevices, err := core.Devices()
	if err != nil {
		return nil, err
	}
	return sidecarDevicesOf(memberDevices), nil
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesPageSource) preview(ctx context.Context, device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return sidecarRevokeRefusalOf(errSidecarApprovalsUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	heldAt := time.Time{}
	if ask.heldAtMillis != 0 {
		heldAt = time.UnixMilli(ask.heldAtMillis)
	}
	plan, err := core.PreviewDeviceRevoke(ctx, sidecar.Id(device.SidecarId.id), ask.reason, heldAt, uint64(ask.sinceN))
	if err != nil {
		return sidecarRevokeRefusalOf(err)
	}
	return sidecarRevokePlanOf(plan)
}

// See sidecarOtherDevicesViewSource. The controller asks only once the person
// has confirmed the plan on the page.
func (self *sidecarOtherDevicesPageSource) revoke(ctx context.Context, plan *SidecarRevokePlan, keyIds [][]byte) *SidecarResult {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return sidecarApprovalsResultOf("", errSidecarApprovalsUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.RevokeTimeout)
	defer cancel()
	revocation, err := core.RevokeDevicePlan(ctx, sidecar.Id(plan.PlanId.id), keyIds, sidecar.SidecarActConfirmed, self.check)
	return sidecarRevokeResultOf(ctx, sidecarRevokeOutcomeOf(revocation), err)
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesPageSource) hasPresence() bool {
	return self.owner.pagePresenceHeld()
}

// See sidecarOtherDevicesViewSource.
func (self *sidecarOtherDevicesPageSource) replaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	return self.owner.connectionReplaces(ctx)
}
