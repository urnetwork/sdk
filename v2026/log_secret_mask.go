//go:build !sidecar_page

package sdk

// Masks the secrets that a log line names, such as a sign-in code, a wallet's
// signature or a payment's client secret, in the exports and the log uploads
// (redactLine, maskLineSecrets, maskLogLine). What a secret is, and where a line
// holds one, is connect's (connect.ScrubLogSecretsFunc), which the server runs too.
// A JWT is found by its form instead (connect.LogIdKindToken).

import (
	"github.com/urnetwork/connect/v2026"
)

// text with every secret as its token, <secret:...>: the same secret is the same
// token throughout one export or upload. The result is text itself when it has
// none.
func (self *logRedactor) maskSecrets(text []byte) []byte {
	return connect.ScrubLogSecretsFunc(text, self.secretToken)
}

func (self *logRedactor) secretToken(value []byte) []byte {
	return self.tokenBytes("<secret:", value)
}
