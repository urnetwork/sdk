//go:build !ios_extension && (android || ios || macos || (darwin && sdk_mobile_bind))

package sdk

import (
	"github.com/urnetwork/sidecar/storageengines"
)

func init() {
	sidecarAppStorageEngines = storageengines.New
}
