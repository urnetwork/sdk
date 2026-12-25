//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A wrong clock crosses with the key and the duration an app fills its own language's sentence with, and the English
// ones; a clock not known to be wrong crosses as right, with no text.
func TestSidecarDeviceClockNamesTheSentence(t *testing.T) {
	for _, check := range []struct {
		name string
		skew sidecar.DeviceClockSkew
		goos string
		want string
	}{
		{name: "nothing measured", goos: "ios", want: `{"v":1,"wrong":false}`},
		{name: "off by less than the threshold", goos: "android", want: `{"v":1,"wrong":false}`,
			skew: sidecar.DeviceClockSkew{Known: true, DeviceAheadMillis: time.Minute.Milliseconds()}},
		{name: "ahead on a phone", goos: "ios",
			skew: sidecar.DeviceClockSkew{Known: true, Wrong: true, DeviceAheadMillis: (8 * time.Hour).Milliseconds()},
			want: `{"v":1,"wrong":true,"device_ahead_ms":28800000,"text_key":"device_clock_ahead","duration":"8 hours",` +
				`"messages":["This device's clock is 8 hours ahead. Turn on setting the date and time automatically, then connect again."]}`},
	} {
		encoded, err := json.Marshal(sidecarDeviceClockOf(check.skew, check.goos))
		if err != nil || string(encoded) != check.want {
			t.Errorf("%s: %s, %v, want %s", check.name, encoded, err, check.want)
		}
	}
	behind := sidecar.DeviceClockSkew{Known: true, Wrong: true, DeviceAheadMillis: -(72 * time.Minute).Milliseconds()}
	if reply := sidecarDeviceClockOf(behind, "windows"); reply.TextKey != "device_clock_behind" || reply.Duration != "1 hour 12 minutes" ||
		len(reply.Messages) != 2 || reply.Messages[1] != sidecar.DeviceClockDualBootText {
		t.Errorf("behind on Windows: %+v", reply)
	}
}

// On the remote backend the daemon's status says it, asked unconfirmed; a status that names no clock is a right one,
// and a daemon that refuses is an error, never a right clock.
func TestSidecarDeviceClockReadsTheDaemonsStatus(t *testing.T) {
	read := func(daemon *testAuthFeaturesDaemon) *sidecarDeviceClockReply {
		t.Helper()
		encoded, err := (&Sidecar{remote: daemon}).DeviceClock()
		if err != nil {
			t.Fatal(err)
		}
		reply := &sidecarDeviceClockReply{}
		if err := json.Unmarshal([]byte(encoded), reply); err != nil {
			t.Fatalf("%q: %v", encoded, err)
		}
		return reply
	}
	wrong := &testAuthFeaturesDaemon{replies: map[string]any{sidecarControlMethodStatus: map[string]any{
		"instance": "default", "clock_skew": &sidecar.DeviceClockSkew{Known: true, Wrong: true, DeviceAheadMillis: (2 * time.Hour).Milliseconds()},
	}}}
	if reply := read(wrong); !reply.Wrong || reply.TextKey != "device_clock_ahead" || reply.Duration != "2 hours" || len(reply.Messages) == 0 {
		t.Errorf("the daemon's wrong clock: %+v", reply)
	}
	if calls := wrong.taken(); len(calls) != 1 || calls[0].method != "status" || calls[0].confirmed {
		t.Errorf("it sent %+v", calls)
	}
	right := &testAuthFeaturesDaemon{replies: map[string]any{sidecarControlMethodStatus: map[string]any{"instance": "default"}}}
	if reply := read(right); reply.Wrong || reply.TextKey != "" || len(reply.Messages) != 0 {
		t.Errorf("a status naming no clock: %+v", reply)
	}
	if encoded, err := (&Sidecar{remote: &testAuthFeaturesDaemon{}}).DeviceClock(); err == nil {
		t.Errorf("a daemon that refuses answered %q", encoded)
	}
}

// The local backend reads its own core, which measured nothing before api answered it, and a closed Sidecar answers
// the same rather than fail an app's screen.
func TestSidecarDeviceClockOnTheLocalBackend(t *testing.T) {
	local := newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{})
	for _, state := range []string{"open", "closed"} {
		if encoded, err := local.DeviceClock(); err != nil || encoded != `{"v":1,"wrong":false}` {
			t.Errorf("%s: %q, %v", state, encoded, err)
		}
		local.Close()
	}
}
