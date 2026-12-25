//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The person's check for taking a device's access back, which the network's log keeps: the browser's passkey, asked while
// the page that asked is shown.
func sidecarStandingCheckOf(ctx context.Context, owner *Sidecar) sidecar.SidecarPresenceCheck {
	openCtx, cancel := sidecarViewOpenCtx(ctx)
	context.AfterFunc(ctx, cancel)
	return owner.PagePresenceCheck(openCtx)
}
