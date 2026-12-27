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

// The core's id of id, nil for nil.
func sidecarCoreIdOf(id *Id) *sidecar.Id {
	if id == nil {
		return nil
	}
	coreId := sidecar.Id(id.id)
	return &coreId
}
