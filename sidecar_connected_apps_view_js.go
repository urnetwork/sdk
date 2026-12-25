//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_connected_apps_view_js.go -- the Connected apps page in a browser: the sites
// are the account's, so whoever is signed in may end what they allowed.

// The sites of the person signed in to this Api. Close it with the page.
func (self *Api) OpenSidecarConnectedAppsViewController() *SidecarConnectedAppsViewController {
	return NewSidecarConnectedAppsViewController(self)
}

// Who is signed in to api, "" for nobody and for a device's own credential.
func sidecarConnectedAppsMemberId(api *Api) string {
	credential := api.networkCredential()
	if memberId, ok := credentialMemberId(credential); ok && !credentialNamesClient(credential) {
		return memberId.String()
	}
	return ""
}

// Whose page it is: it ends with the sign-in that it opened under.
func newSidecarConnectedAppsMember(api *Api) sidecarViewMember {
	return newSidecarViewPersonMember(nil, api)
}
