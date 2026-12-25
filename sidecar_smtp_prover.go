//go:build !ios_extension && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/smtpproof"
)

// What proves the member's mail to addresses outside URnetwork on this device (DESIGN.md 14.9; owner decision 1214).
// It has no key files to fetch, and the core times it at idle only once mail is on here.
func newSidecarSmtpProver() sidecar.SmtpProver {
	return smtpproof.NewProverF2(smtpproof.DefaultProverSettings(), nil)
}
