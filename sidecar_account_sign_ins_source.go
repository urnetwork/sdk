//go:build !ios_extension && !js

package sdk

// sidecar_account_sign_ins_source.go -- the sign-ins that go with the account, over the device's own connections, in this
// process or its daemon's.

import "context"

// The sign-ins of the person signed in to api on this device. A device whose Sidecar isn't open holds none: the app
// doesn't open it there.
func (self *Sidecar) OpenAccountSignInsViewController(api *Api) *SidecarAccountSignInsViewController {
	return newSidecarAccountSignInsViewController(self.ctx, &sidecarAccountSignInsCoreSource{
		sidecarNetworkMember: newSidecarNetworkMember(self, api), api: api, connections: self.Connections()}, defaultSidecarViewSettings())
}

type sidecarAccountSignInsCoreSource struct {
	*sidecarNetworkMember
	api         *Api
	connections *SidecarConnections
}

func (self *sidecarAccountSignInsCoreSource) refused(ctx context.Context) bool {
	return self.api.deletionRefused(ctx)
}

func (self *sidecarAccountSignInsCoreSource) leavePlan() (string, error) {
	return self.connections.LeavePlan()
}

func (self *sidecarAccountSignInsCoreSource) leave(planJson string, anyway bool) (string, error) {
	return self.connections.Leave(planJson, anyway)
}
