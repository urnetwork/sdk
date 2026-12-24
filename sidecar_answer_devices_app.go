//go:build !ios_extension && !js

package sdk

// sidecar_answer_devices_app.go -- the devices that can answer an app's runs, as its approvals know them. The page
// Worker has no approvals of its own and reads them from its core (sidecar_page_harness.go).

import "context"

// The names of the devices that can answer what waits in owner's runs.
func sidecarOwnerAnswerDevices(ctx context.Context, owner *Sidecar) sidecarAnswerDevices {
	approvals := owner.GetApprovals()
	if approvals == nil {
		return sidecarAnswerDevices{}
	}
	devices, err := approvals.backend.devices(ctx)
	if err != nil {
		return sidecarAnswerDevices{}
	}
	return sidecarAnswerDevicesOf(devices, nil)
}
