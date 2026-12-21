//go:build !ios_extension

// The tests of pro_features_status_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of pro_features_status_test.go
// builds there.
package sdk

// The pins of TestProFeaturesConstants that the iOS network extension's
// binding (ios_extension) leaves out: the Pro features screen's errors.
func proFeaturesNoExtensionConstantPins() map[string][2]string {
	return map[string][2]string{
		"ProFeaturesErrorNone":           {ProFeaturesErrorNone, ""},
		"ProFeaturesErrorSignInRequired": {ProFeaturesErrorSignInRequired, "sign_in_required"},
		"ProFeaturesErrorLoadFailed":     {ProFeaturesErrorLoadFailed, "load_failed"},
	}
}
