//go:build !ios_extension && !js

package sdk

// sidecar_personal_plans_source_app.go -- what the plans' page of an app reads beside
// the plans, in process or through the daemon.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

func (self *Sidecar) personalPlanDisclosures(ctx context.Context) (*sidecar.ComputeDisclosureList, error) {
	word, err := self.Disclosures()
	if err != nil {
		return nil, err
	}
	disclosures := &sidecar.ComputeDisclosureList{}
	if err := json.Unmarshal([]byte(word), disclosures); err != nil {
		return nil, err
	}
	return disclosures, nil
}

// The names of the person's own devices by id.
func (self *Sidecar) personalPlanDeviceNames() map[string]string {
	names := map[string]string{}
	approvals := self.GetApprovals()
	if approvals == nil {
		return names
	}
	if devices := approvals.GetDevices(); devices != nil {
		for i := range devices.Len() {
			device := devices.Get(i)
			names[device.SidecarId.IdStr] = sidecarShownText(device.Name)
		}
	}
	return names
}
