//go:build ios_extension

package sdk

// The pins of TestProFeaturesConstants that the iOS network extension's binding
// (ios_extension) leaves out: none in that build. Every other build takes them
// from pro_features_status_no_extension_test.go.
func proFeaturesNoExtensionConstantPins() map[string][2]string {
	return nil
}
