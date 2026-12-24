//go:build !ios_extension && (!js || sidecar_page)

// The person's redaction decisions on one Sidecar. Apps pass the selected bytes
// to the preview and confirmed action directly, without using the clipboard.
package sdk

import "context"

// Shared by the settings list and run cards. Safe for concurrent use.
type SidecarRedactions struct {
	args   *sidecarComputeArgs
	ctx    context.Context
	cancel context.CancelFunc
	// A single displayed operation may be bound to an earlier paired scope.
	current func() bool
}

// The redaction list for the current network.
func (self *Sidecar) Redactions() *SidecarRedactions {
	wrapper, _ := traceWithReturn(func() *SidecarRedactions {
		return sidecarComputeWrapperOf(self, &self.redactions, newSidecarRedactions)
	})
	return wrapper
}

// Builds the wrapper under the owner's state lock.
func newSidecarRedactions(args *sidecarComputeArgs) *SidecarRedactions {
	ctx := args.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	return &SidecarRedactions{args: args, ctx: ctx, cancel: cancel}
}

// Ends pending calls with the owning Sidecar.
func (self *SidecarRedactions) close() {
	self.cancel()
}

// Verify after capturing the request network as well as before dispatch.
func (self *SidecarRedactions) available() bool {
	return self.ctx.Err() == nil && (self.current == nil || self.current())
}
