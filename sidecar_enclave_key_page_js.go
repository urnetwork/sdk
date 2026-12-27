//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_enclave_key_page_js.go -- the launch of the network's indexer from ur.io's page. Its key is made with the
// Owner's or Admin's own sign-in in an app (sidecar_enclave_key.go), which the page's Worker never holds, so the page
// starts nothing that needs one.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

var errSidecarEnclaveKeySignIn = errors.New("the indexer's key takes the sign-in of the Owner or Admin this device belongs to")

// Runs launch, but for an enclave whose review says that it needs a key.
func (self *SidecarEnclaves) launchWithKey(ctx context.Context, network string, review *sidecar.EnclaveLaunchReview, launch func(ctx context.Context) error) error {
	if review.NeedsKey {
		return errSidecarEnclaveKeySignIn
	}
	return launch(ctx)
}
