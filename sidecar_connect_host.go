//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The app's browser seam for connected services (§25.5): the system's sign-in sessions, which only the person
// completes. CONN-M13-10 adapts it to the root's seam.
type SidecarConnectHost interface {
	// Runs ASWebAuthenticationSession or Chrome's Auth Tab on requestJson and answers its callback, once.
	Open(requestJson string) (string, error)
	// Runs Android's AuthorizationClient on requestJson and answers an access token, held for one call.
	Authorize(requestJson string) (string, error)
}
