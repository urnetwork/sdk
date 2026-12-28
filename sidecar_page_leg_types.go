//go:build !ios_extension && js && sidecar_page

package sdk

// What the sidecar's own signatures name of the rest of this package, which
// ur.io's page Worker does not link (sidecar_page_leg_test.go). The Worker has
// none of them: an argument of these types is nil there.

type Device interface{}

type NetworkSpace struct{}

type Api struct{}
