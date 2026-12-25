//go:build !ios_extension && !js

// The device's clock, named as the cause (sidecar's DESIGN-MCP.md §51.27, "Telling the person"; D-AG-36): a phone whose
// clock is hours off has its writes refused and sent again for many minutes, and a person who reads "Can't reach
// URnetwork" looks for the fault in the network. DeviceClock says how far the clock is off the platform's:
//
//	{"v": 1, "wrong": false}    a right clock, or one nothing has measured yet
//	{"v": 1, "wrong": true, "device_ahead_ms", "text_key", "duration", "messages"}
//	                            off by more than 5 minutes: text_key is urnetwork/localizations' key of the sentence to
//	                            show, device_clock_ahead or device_clock_behind, duration its field in English
//	                            ("8 hours"), and messages the sentences in English for an app with no such text yet
//
// The measure is the core's, from the answers of api it already got (sidecar's sidecar_clock.go), so reading it costs
// no request and nothing new reaches the server; on the remote backend it is ur daemon's, from its status. An app reads
// it wherever it would say that the platform can't be reached or that a write waits, and shows the sentence in its
// place. It reads right as soon as the person has set the clock.

package sdk

import (
	"context"
	"encoding/json"
	"runtime"

	"github.com/urnetwork/sidecar"
)

// The clock's version.
const sidecarDeviceClockVersion = 1

// ur daemon's status method, as ur names it (sidecar/cli/cmd_daemon.go), which the sdk cannot import.
const sidecarControlMethodStatus = "status"

// status' reply, as far as the clock goes: named only while it is wrong.
type sidecarControlClockReply struct {
	ClockSkew *sidecar.DeviceClockSkew `json:"clock_skew"`
}

// The clock as DeviceClock answers it (the file's comment).
type sidecarDeviceClockReply struct {
	Version           int      `json:"v"`
	Wrong             bool     `json:"wrong"`
	DeviceAheadMillis int64    `json:"device_ahead_ms,omitempty"`
	TextKey           string   `json:"text_key,omitempty"`
	Duration          string   `json:"duration,omitempty"`
	Messages          []string `json:"messages,omitempty"`
}

// The device's clock against the platform's now, as versioned JSON (the file's comment). A closed Sidecar answers a
// right clock, since nothing measures it.
func (self *Sidecar) DeviceClock() (string, error) {
	return traceWithReturnError(func() (string, error) {
		skew, err := self.deviceClockSkew()
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(sidecarDeviceClockOf(skew, runtime.GOOS))
		return string(encoded), err
	})
}

// The measure: the local core's, or the daemon's on the remote backend.
func (self *Sidecar) deviceClockSkew() (sidecar.DeviceClockSkew, error) {
	local, remote, closed := self.areasBackends()
	switch {
	case closed:
	case remote != nil:
		ctx, cancel := context.WithTimeout(self.badgesCtx(), defaultSidecarAreasSettings().ReadTimeout)
		defer cancel()
		reply := &sidecarControlClockReply{}
		if err := remote.call(ctx, sidecarControlMethodStatus, struct{}{}, false, reply); err != nil {
			return sidecar.DeviceClockSkew{}, err
		}
		if reply.ClockSkew != nil {
			return *reply.ClockSkew, nil
		}
	case local != nil:
		return local.DeviceClockSkew(), nil
	}
	return sidecar.DeviceClockSkew{}, nil
}

// skew as an app on goos shows it.
func sidecarDeviceClockOf(skew sidecar.DeviceClockSkew, goos string) *sidecarDeviceClockReply {
	reply := &sidecarDeviceClockReply{Version: sidecarDeviceClockVersion}
	textKey := sidecar.DeviceClockTextKey(skew)
	if textKey == "" {
		return reply
	}
	reply.Wrong = true
	reply.DeviceAheadMillis = skew.DeviceAheadMillis
	reply.TextKey = textKey
	reply.Duration = sidecar.DeviceClockDurationWords(skew.DeviceAheadMillis)
	reply.Messages = sidecar.DeviceClockMessages(skew, goos)
	return reply
}
