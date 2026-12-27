//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The person's check for an act that the network's log keeps, such as taking a device's access back or stopping an
// enclave: the browser's passkey, asked while the page that asked is shown.
func sidecarStandingCheckOf(ctx context.Context, owner *Sidecar) sidecar.SidecarPresenceCheck {
	openCtx, cancel := sidecarViewOpenCtx(ctx)
	context.AfterFunc(ctx, cancel)
	return owner.PagePresenceCheck(openCtx)
}
