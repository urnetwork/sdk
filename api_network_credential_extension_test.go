//go:build ios_extension

package sdk

// The cases of apiCredentialCases whose calls the iOS network extension's
// binding (ios_extension) leaves out: none in that build. Every other build
// takes them from api_network_credential_no_extension_test.go.
func apiCredentialNoExtensionCases() []apiCredentialCase {
	return nil
}
