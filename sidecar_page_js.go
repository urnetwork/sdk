//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_page_js.go -- the sidecar screens' controllers in ur.io's page Worker,
// which has the core in its own process. sdk.wasm has none, and there a Sidecar
// is the extension's port to a daemon (sidecar_remote_js.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// What a js Sidecar has of the page's Worker.
type sidecarPageCore struct {
	core *sidecar.Sidecar
	// made at the first call, under the Sidecar's stateLock
	programs *SidecarPrograms
}

// What a compute wrapper calls: the page's core, and no daemon.
type sidecarComputeArgs struct {
	ctx    context.Context
	local  *sidecar.Sidecar
	remote sidecarBackend
}

var errSidecarPageRemote = errors.New("the page's sidecar has no daemon")

// A Sidecar over the page Worker's core, to open the screens' controllers from.
// They end with ctx or its Close, neither of which closes the core.
func NewSidecarOfPage(ctx context.Context, core *sidecar.Sidecar) *Sidecar {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &Sidecar{
		ctx:             cancelCtx,
		cancel:          cancel,
		settings:        DefaultSidecarSettings(),
		sidecarPageCore: sidecarPageCore{core: core},
		listeners:       map[int]SidecarEventListener{},
		// it answers as one whose daemon is gone, and nothing dials
		remote: newSidecarRemoteBackend(cancelCtx, func(ctx context.Context) (sidecarControlChannel, error) {
			return nil, errSidecarPageRemote
		}, defaultSidecarRemoteSettings(), nil, nil),
	}
}

// The core, and no daemon.
func (self *Sidecar) backends() (core *sidecar.Sidecar, remote sidecarBackend) {
	return self.core, nil
}

// The person's programs in the page's core. They end with the Sidecar's ctx.
func (self *Sidecar) Programs() *SidecarPrograms {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.programs == nil {
		self.programs = newSidecarPrograms(&sidecarComputeArgs{ctx: self.ctx, local: self.core})
	}
	return self.programs
}
