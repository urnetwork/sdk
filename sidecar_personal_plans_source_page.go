//go:build js && sidecar_page && !ios_extension

package sdk

// sidecar_personal_plans_source_page.go -- the plans' page of ur.io, over the page's own
// core. The Worker's plan host (sidecar.NewPlanPageHost) lets that core open a login, and
// its requests leave through the network. A browser has no address that ChatGPT's page
// can come back to and no gateway for other apps (DESIGN-COMPUTE 30.12), so
// SidecarPlans says neither is here.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The person's plans in the page's core. They end with the Sidecar's ctx.
func (self *Sidecar) Plans() *SidecarPlans {
	return sidecarComputeWrapperOf(self, &self.plans, func(args *sidecarComputeArgs) *SidecarPlans { return newSidecarPlans(args, self) })
}

// None: a page's tab is no session that a company's page returns to.
func (self *Sidecar) planConnectHost() SidecarConnectHost {
	return nil
}

// See sidecar_page_opener.go: a desktop app's, which signs in through a daemon. The page has no daemon.
type SidecarPageOpener interface {
	OpenPage(pageUrl string) bool
}

func (self *Sidecar) pageOpenerNow() SidecarPageOpener {
	return nil
}

func (self *Sidecar) personalPlanDisclosures(ctx context.Context) (*sidecar.ComputeDisclosureList, error) {
	core, _ := self.viewBackends()
	if core == nil {
		return nil, errSidecarModelsNoCore
	}
	return core.ComputeDisclosures(ctx, self.disclosureMemoryOf().localeNow())
}

// The names of the person's own devices by id.
func (self *Sidecar) personalPlanDeviceNames() map[string]string {
	names := map[string]string{}
	core, _ := self.viewBackends()
	if core == nil {
		return names
	}
	// without them a device stays without a name
	devices, _ := core.Devices()
	for _, device := range devices {
		names[device.SidecarId.String()] = sidecarShownText(device.Name)
	}
	return names
}
