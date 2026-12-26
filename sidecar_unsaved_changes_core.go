//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The acts on a change that wasn't saved, on the core in this process. The person asked
// for each in the app.

func sidecarUnsavedActInCore(
	core *sidecar.Sidecar,
	changeId string,
	act func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error),
) (*sidecarUnsavedChangeEnd, error) {
	queueId, err := sidecar.ParseId(changeId)
	if err != nil {
		return nil, err
	}
	end, err := act(core, queueId)
	if errors.Is(err, sidecar.ErrEvsQueueKeptAbsent) {
		return nil, errSidecarUnsavedAbsent
	}
	if err != nil {
		return nil, err
	}
	return end, nil
}

func sidecarUnsavedRetryInCore(ctx context.Context) func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error) {
	return func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error) {
		retried, err := core.RetryUnsavedChange(ctx, queueId, sidecar.SidecarActConfirmed)
		if err != nil {
			return nil, err
		}
		return &sidecarUnsavedChangeEnd{path: retried.Path, beside: retried.Beside, waits: retried.Queued}, nil
	}
}

func sidecarUnsavedDiscardInCore(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error) {
	return nil, core.DiscardUnsavedChange(queueId, sidecar.SidecarActConfirmed)
}
