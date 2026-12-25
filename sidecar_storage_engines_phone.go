//go:build !ios_extension && !macos && (android || ios)

package sdk

import (
	"github.com/urnetwork/sidecar/storageengines"
)

func init() {
	sidecarPhoneStorageEngines = storageengines.New
}
