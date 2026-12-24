//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_use.go -- the keychain's idle lock as the pages meet it (DESIGN.md §5.9's auto-lock, owner decision 284).
// After ten minutes with no use the core drops its keys. What a page shows stays, and what the person does next opens
// the keychain again without a question: a touch (SidecarAppHost.Used), a page that opens, a refresh, a send. What a
// page reads by itself waits for that, or the keys would never leave memory.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long what the person asked for waits for the Sidecar to come back. Past it the call says itself what is wrong.
const sidecarUseTimeout = 5 * time.Second

// See sidecarViewUser. A daemon opens its own keychain at each request, so only a Sidecar with a core here has one.
type sidecarViewUse struct {
	core *sidecar.Sidecar
}

// The ctx of a Sidecar over core: every view that opens under it uses core's keychain.
func sidecarViewUseContext(ctx context.Context, core *sidecar.Sidecar) context.Context {
	if core == nil {
		return ctx
	}
	return context.WithValue(ctx, sidecarViewUserKey{}, sidecarViewUser(sidecarViewUse{core: core}))
}

// See sidecarViewUser.
func (self sidecarViewUse) use(ctx context.Context, sends bool) {
	ctx, cancel := context.WithTimeout(ctx, sidecarUseTimeout)
	defer cancel()
	if err := self.core.Use(ctx); err == nil && sends {
		self.core.AwaitResumed(ctx)
	}
}

// See sidecarViewUser.
func (self sidecarViewUse) awaitUse(ctx context.Context) {
	self.core.AwaitUse(ctx)
}
