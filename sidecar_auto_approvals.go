//go:build !ios_extension && !js

// The person's automatic approvals for the apps (DESIGN-COMPUTE §15.3, §27). The native methods use the local member
// replica for the preference and disclosure state.

package sdk

import (
	"context"
	"sync"
)

// The person's automatic approvals for the apps. Made once per Sidecar at AutoApprovals()'s first call and safe for
// concurrent use.
type SidecarAutoApprovals struct {
	args   *sidecarComputeArgs
	ctx    context.Context
	cancel context.CancelFunc

	// held whole while a view controller saves the mode, and shared by its reads,
	// so a page opened as an earlier one's save is out shows what was saved
	saveLock sync.RWMutex
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarAutoApprovals(args *sidecarComputeArgs) *SidecarAutoApprovals {
	ctx := args.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	return &SidecarAutoApprovals{args: args, ctx: ctx, cancel: cancel}
}

// Ends the controller's native settings operations with its owner.
func (self *SidecarAutoApprovals) close() {
	self.cancel()
}
