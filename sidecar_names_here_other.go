//go:build !(darwin && (!ios || macos)) && !ios_extension && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// On Windows and Linux ur's daemon opens the computer's names and links, and a phone opens none (sidecar_names_own.go).
const sidecarOpensToOthersHere = false

// ur's daemon has the certificate authority's client for a domain of the person's own.
func addSidecarOwnDomains(local *sidecar.Sidecar, publish *sidecar.TlsPublishArgs) {
}
