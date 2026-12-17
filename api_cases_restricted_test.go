//go:build ios_extension || js

// Neither the browser nor the network extension builds the crash reporter
// or fleet client. Both run the shared credential and retry cases.
package sdk

const apiTestsIncludeNativeCalls = false

var nativeApiCredentialCases []apiCredentialCase
var nativeApiMoneyCases []apiMoneyCase
