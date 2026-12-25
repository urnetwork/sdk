//go:build js && sidecar_page

package sdk

// The member's devices' names by their ids, from the page's own core: a page has no approvals of the app's kind, and no
// daemon. Those that can't be read stay out.
func (self *sidecarProviderKeysCoreSource) deviceNames() map[string]string {
	names := map[string]string{}
	if self.core == nil {
		return names
	}
	devices, err := self.core.Devices()
	if err != nil {
		return names
	}
	for _, device := range devices {
		names[device.SidecarId.String()] = sidecarShownText(device.Name)
	}
	return names
}
