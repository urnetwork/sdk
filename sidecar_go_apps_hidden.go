//go:build !ios_extension && !js

package sdk

// Whether this app shows no Go apps at all, as SidecarAppHost.SetGoAppsHidden says. A page that is open keeps what it opened
// with.
func (self *Sidecar) hidesGoApps() bool {
	return self.goAppsHidden.Load()
}

// See fileViewGoApps.
func (self *fileViewSidecar) hidesGoApps() bool {
	return self.owner.hidesGoApps()
}
