//go:build !ios_extension

// The tests of crypto_pay_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of crypto_pay_test.go
// builds there.
package sdk

// The pins of TestCryptoPayConstants that the iOS network extension's binding
// (ios_extension) leaves out: the crypto invoice screen's phases.
func cryptoPayNoExtensionConstantPins() map[string][2]string {
	return map[string][2]string{
		"CryptoInvoicePhaseNone":     {CryptoInvoicePhaseNone, "none"},
		"CryptoInvoicePhaseStarting": {CryptoInvoicePhaseStarting, "starting"},
		"CryptoInvoicePhaseOpen":     {CryptoInvoicePhaseOpen, "open"},
		"CryptoInvoicePhasePaid":     {CryptoInvoicePhasePaid, "paid"},
		"CryptoInvoicePhaseFailed":   {CryptoInvoicePhaseFailed, "failed"},
	}
}
