//go:build ((js && sidecar_page) || (!js && ((ios && !macos) || android || (sdk_mobile_bind && !macos && (!darwin || ios))))) && !ios_extension && !sidecar_http

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// A phone and a page give no names to ports, since they are there only while they are open (sidecar_names_own.go).
func sidecarNamesOwnPorts(owner *Sidecar, core *sidecar.Sidecar) bool {
	return false
}

func newSidecarPublishNameOwn(core *sidecar.Sidecar) sidecarPublishNameSource {
	return nil
}
