//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar/sidecartest/realhosts"
)

// Keeps this package's tests off the network: sidecar's sidecartest/realhosts says what its guard holds. A page's names
// are its browser's to look up, and the iOS extension links nothing of sidecartest.
func TestNoTestReachesARealHost(t *testing.T) {
	realhosts.Check(t)
}
