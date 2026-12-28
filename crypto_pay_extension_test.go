//go:build ios_extension

package sdk

// The pins of TestCryptoPayConstants that the iOS network extension's binding
// (ios_extension) leaves out: none in that build. Every other build takes them
// from crypto_pay_no_extension_test.go.
func cryptoPayNoExtensionConstantPins() map[string][2]string {
	return nil
}
