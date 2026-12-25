//go:build !ios_extension && !js

// Whether this device's clock is wrong (DESIGN-MCP.md R-AG-29, §51.27; LIFE-7), for an app to say with the apps' own
// words, device_clock_ahead or device_clock_behind: a phone hours off has its writes refused and sent again for the
// better part of an hour, and its person saw nothing but a chat that does not arrive.
//
//	ClockSkew()   {"known", "device_ahead_ms", "uncertainty_ms", "wrong"} (sidecar.DeviceClockSkew): wrong is the core's
//	              own verdict, off by more than five minutes beyond the uncertainty, and device_ahead_ms is negative for a
//	              clock that is behind. known is false until api answered this device something, and where a desktop's
//	              daemon finds nothing wrong
//
// The local backend's core measures by the answers its network's api already gave, with no request of its own; the
// remote one asks ur daemon's status, which measures the same way. An app reads it where it reads CheckClock's moments:
// as it comes to the foreground and when the clock is set, and again once it is online. Closed, nothing is known.

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// This device's clock against api's, as JSON (the file's comment).
func (self *Sidecar) ClockSkew() (string, error) {
	return traceWithReturnError(func() (string, error) {
		skew, err := self.clockSkew(self.badgesCtx())
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(skew)
		return string(encoded), err
	})
}

// The skew, the core's or the daemon's.
func (self *Sidecar) clockSkew(ctx context.Context) (*sidecar.DeviceClockSkew, error) {
	local, remote, closed := self.areasBackends()
	switch {
	case closed || remote == nil && local == nil:
		return &sidecar.DeviceClockSkew{}, nil
	case remote != nil:
		status := &sidecarControlClockStatus{}
		if err := remote.call(ctx, sidecarControlMethodStatus, nil, false, status); err != nil {
			return nil, err
		}
		if status.ClockSkew == nil {
			return &sidecar.DeviceClockSkew{}, nil
		}
		return status.ClockSkew, nil
	}
	skew := local.DeviceClockSkew()
	return &skew, nil
}

// status's reply, as far as ClockSkew reads it: the daemon names a clock it has measured wrong alone.
type sidecarControlClockStatus struct {
	ClockSkew *sidecar.DeviceClockSkew `json:"clock_skew,omitempty"`
}
