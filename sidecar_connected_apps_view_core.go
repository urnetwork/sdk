//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_connected_apps_view_core.go -- the Connected apps page of an app: beside a
// Sidecar, whose sites live as long as it does, or on the sign-in alone.

func newSidecarConnectedAppsViewSource(owner *Sidecar, api *Api) *sidecarConnectedAppsCoreSource {
	return newSidecarConnectedAppsCoreSource(owner.ConnectedApps, api)
}

// Who is signed in to api, "" for nobody.
func sidecarConnectedAppsMemberId(api *Api) string {
	if person, ok := api.signedIn().person(); ok {
		return person.memberId.String()
	}
	return ""
}

// Whose page it is on api alone, in the network that the person signed in to.
func newSidecarConnectedAppsMember(api *Api) sidecarViewMember {
	person := sidecarViewPerson{}
	if api != nil {
		person, _ = api.signedIn().person()
	}
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		return sidecarViewEnrollment{networkId: person.networkId}, true
	})
}
