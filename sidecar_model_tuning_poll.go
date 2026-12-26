//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar/tuning"
)

// The daemon's answer to params on a session of its own, until close.
func (self *sidecarTuningBackend) poll(ctx context.Context, params *tuning.Params) (read func() (*tuning.StatusView, error), closePoll func()) {
	poll := newSidecarHarnessRemotePoll(self.remote)
	params.Network = sidecarBackendNetwork(self.remote)
	return func() (*tuning.StatusView, error) {
		status := &tuning.StatusView{}
		return status, poll.call(ctx, tuning.MethodStatus, params, status)
	}, poll.close
}
