//go:build js && sidecar_page

package sdk

// See the apps' own. ur.io shows Go apps.
func (self *Sidecar) hidesGoApps() bool {
	return false
}
