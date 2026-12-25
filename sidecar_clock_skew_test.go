//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A daemon whose status is reply, or whose call fails with err.
type testClockRemote struct {
	testSidecarRemote
	reply   string
	err     error
	methods []string
}

func (self *testClockRemote) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.methods = append(self.methods, method)
	if self.err != nil {
		return self.err
	}
	return json.Unmarshal([]byte(self.reply), result)
}

// An app's own core knows nothing of the clock before its network's api answered; a desktop app takes what its daemon's
// status names, and a daemon that finds nothing wrong names nothing; a closed Sidecar asks nobody.
func TestSidecarClockSkew(t *testing.T) {
	read := func(device *Sidecar) sidecar.DeviceClockSkew {
		t.Helper()
		answer, err := device.ClockSkew()
		if err != nil {
			t.Fatal(err)
		}
		skew := sidecar.DeviceClockSkew{}
		if err := json.Unmarshal([]byte(answer), &skew); err != nil {
			t.Fatal(err)
		}
		return skew
	}
	if skew := read(newTestSidecarWorld(t).open(t)); skew != (sidecar.DeviceClockSkew{}) {
		t.Errorf("a core that heard no api answered %+v", skew)
	}

	remote := &testClockRemote{reply: `{"state": "online", "clock_skew": {"known": true, "device_ahead_ms": -7200000, "uncertainty_ms": 31000, "wrong": true}}`}
	desktop := &Sidecar{remote: remote}
	if skew := read(desktop); skew != (sidecar.DeviceClockSkew{Known: true, DeviceAheadMillis: -7200000, UncertaintyMillis: 31000, Wrong: true}) {
		t.Errorf("the daemon's clock two hours behind read as %+v", skew)
	}
	remote.reply = `{"state": "online"}`
	if skew := read(desktop); skew != (sidecar.DeviceClockSkew{}) {
		t.Errorf("a daemon with a right clock read as %+v", skew)
	}
	remote.err = errSidecarRemoteOffline
	if answer, err := desktop.ClockSkew(); !errors.Is(err, errSidecarRemoteOffline) || answer != "" {
		t.Errorf("with no daemon: %q, %v", answer, err)
	}
	asked := len(remote.methods)
	if asked != 3 || remote.methods[0] != sidecarControlMethodStatus {
		t.Errorf("the daemon was asked %v", remote.methods)
	}
	desktop.closed = true
	if skew := read(desktop); skew != (sidecar.DeviceClockSkew{}) || len(remote.methods) != asked {
		t.Errorf("a closed Sidecar answered %+v and asked %v", skew, remote.methods)
	}
}
