//go:build ios_extension

package sdk

import "reflect"

// The types of TestHostedDeviceRpcCarriesNoUserEndpoints that the iOS network
// extension's binding (ios_extension) leaves out: none in that build. Every
// other build takes them from hosted_user_endpoints_no_extension_test.go.
func hostedNoExtensionUserEndpointTypes() map[reflect.Type]bool {
	return nil
}
