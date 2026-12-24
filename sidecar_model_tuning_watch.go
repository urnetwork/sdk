//go:build !ios_extension && !js

package sdk

// sidecar_model_tuning_watch.go -- follows the tunings: those of a computer with
// ur by a long poll, on a session of its own apart from the page's other calls,
// and the app's own by the same wait without one.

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
	if !self.runs() {
		return
	}
	settings := defaultSidecarTuningWatchSettings()
	params := &tuning.Params{}
	read := func() (*tuning.StatusView, error) {
		return sidecarTuningCall[tuning.StatusView](ctx, self, tuning.MethodStatus, false, params)
	}
	if self.here == nil {
		poll := newSidecarHarnessRemotePoll(self.remote)
		defer poll.close()
		params.Network = sidecarBackendNetwork(self.remote)
		read = func() (*tuning.StatusView, error) {
			status := &tuning.StatusView{}
			return status, poll.call(ctx, tuning.MethodStatus, params, status)
		}
	}
	failureCount := 0
	for ctx.Err() == nil {
		status, err := read()
		if err != nil {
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
