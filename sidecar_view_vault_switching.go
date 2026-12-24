//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"github.com/urnetwork/sidecar"
)

func sidecarStorageFailureOfCore(core *sidecar.Sidecar, err error) error {
	return core.StorageFailure(err)
}
