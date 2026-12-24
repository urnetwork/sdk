//go:build !ios_extension && !js

package sdk

// sidecar_model_tuning_watch.go -- the long poll that follows the tunings of a
// computer with ur, on a session of its own apart from the page's other calls.

import (
	"context"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar/tuning"
)

type sidecarTuningWatchSettings struct {
	// between two tries while ur does not answer
	RetryMinInterval time.Duration
	RetryMaxInterval time.Duration
}

func defaultSidecarTuningWatchSettings() *sidecarTuningWatchSettings {
	return &sidecarTuningWatchSettings{RetryMinInterval: time.Second, RetryMaxInterval: 30 * time.Second}
}

func (self *sidecarTuningBackend) watch(ctx context.Context, tell func(status *tuning.StatusView)) {
	if self.remote == nil {
		return
	}
	settings := defaultSidecarTuningWatchSettings()
	poll := newSidecarHarnessRemotePoll(self.remote)
	defer poll.close()
	params := &tuning.Params{Network: sidecarBackendNetwork(self.remote)}
	failureCount := 0
	for ctx.Err() == nil {
		status := &tuning.StatusView{}
		if err := poll.call(ctx, tuning.MethodStatus, params, status); err != nil {
			failureCount += 1
			wait := settings.RetryMinInterval
			for i := 1; i < failureCount && wait < settings.RetryMaxInterval; i += 1 {
				wait *= 2
			}
			reconnect := connect.NewPacedReconnect(min(wait, settings.RetryMaxInterval))
			select {
			case <-ctx.Done():
				return
			case <-reconnect.After():
			}
			continue
		}
		failureCount = 0
		if params.After == nil || *params.After != status.Revision {
			tell(status)
		}
		params.After = &status.Revision
	}
}
