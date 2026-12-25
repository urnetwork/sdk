//go:build js && wasm && sidecar_page

// ur.io's page sends its member's mail to addresses outside URnetwork itself, while it is open (sidecar's DESIGN 14.9,
// D-SMTP-18; owner decision 1214). The proof is made in the page Worker, with nothing fetched first, and gives the
// Worker's event loop a turn every 40 ms, so the network's own work goes on beside it.

package main

import (
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/smtpproof"
)

// Registers the part, which every opened network on this leg then takes.
func init() {
	registerPageComponent(&pageComponentRegistration{name: "smtp-prover", configure: configurePageSmtpProver})
}

// Gives the network's Sidecar its prover.
func configurePageSmtpProver(settings *sidecar.SidecarSettings) error {
	settings.Connect.SmtpProver = smtpproof.NewProverF2(smtpproof.DefaultProverSettings(), nil)
	return nil
}
