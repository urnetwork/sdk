//go:build !ios_extension && !js

package sdk

// The member's devices' names by their ids, as the approvals have them.
func (self *sidecarProviderKeysCoreSource) deviceNames() map[string]string {
	names := map[string]string{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		if devices := approvals.GetDevices(); devices != nil {
			for i := range devices.Len() {
				device := devices.Get(i)
				names[device.SidecarId.IdStr] = sidecarShownText(device.Name)
			}
		}
	}
	return names
}
