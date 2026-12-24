//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_disclosures_page.go -- what ur.io's Disclosures offers to acknowledge. It is
// apart from the page's source (sidecar_disclosures_view_source_js.go), which no native
// test builds.

// Leaves each disclosure that isn't acknowledged on this device to another one of the
// person's, which its page says.
func (self *sidecarDisclosureRead) acknowledgeElsewhere(here func(id string) bool) {
	for _, item := range self.items {
		if !here(item.text.Id) {
			item.ackElsewhere, item.canAcknowledge = item.canAcknowledge, false
		}
	}
}
