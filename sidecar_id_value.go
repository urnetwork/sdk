//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// The bound id of a core id, nil for the zero id.
func sidecarIdOfValue(id sidecar.Id) *Id {
	if id == (sidecar.Id{}) {
		return nil
	}
	return newId([16]byte(id))
}
