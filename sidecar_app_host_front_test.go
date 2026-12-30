//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func TestSidecarAppWindowBudget(t *testing.T) {
	for _, c := range []struct {
		kindId    string
		remaining int64
		want      int64
	}{
		{SidecarAppWindowSend, -1, SidecarAppSendWindowMillis},
		{SidecarAppWindowSend, 600_000, SidecarAppSendWindowMillis},
		{SidecarAppWindowSend, 30_000, 28_000},
		{SidecarAppWindowSend, 2_000, 0},
		{SidecarAppWindowSend, 0, 0},
		{SidecarAppWindowWake, 30_000, SidecarAppWakeWindowMillis},
		{SidecarAppWindowWake, 10_000, 8_000},
		{SidecarAppWindowSearch, -1, SidecarAppSearchWindowMillis},
		{"camera", 600_000, 0},
	} {
		if got := SidecarAppWindowBudgetMillis(c.kindId, c.remaining); got != c.want {
			t.Errorf("%s with %d ms left: %d, not %d", c.kindId, c.remaining, got, c.want)
		}
	}
}

// Leaving with a mail on its way asks for the system's time, and the host ends that window itself: once the mail is out, and
// when the app is in front again. Without one nothing is asked.
func TestSidecarAppHostAsksForTimeForAMailAlone(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		sends := func(sending bool) {
			core := newTestAppCore(role.memberId, "online", "")
			core.sendingMail = sending
			role.saysAll(core)
		}
		sends(false)
		connect.AssertEqual(t, host.LeaveForeground(), false)
		host.SetForeground(true)

		sends(true)
		role.called()
		connect.AssertEqual(t, host.LeaveForeground(), true)
		host.SetWindow(SidecarAppWindowSend, 25000)
		connect.AssertEqual(t, role.called(), "back send:25s")
		sends(false)
		testAppAfter(time.Second)
		connect.AssertEqual(t, role.called(), "end-send")

		host.SetForeground(true)
		sends(true)
		role.called()
		connect.AssertEqual(t, host.LeaveForeground(), true)
		host.SetWindow(SidecarAppWindowSend, 25000)
		connect.AssertEqual(t, role.called(), "back send:25s")
		host.SetForeground(true)
		role.called()
		host.SetForeground(false)
		// the window from before is over, so the Sidecar rests as after any other leaving
		connect.AssertEqual(t, role.called(), "back")
	})
}
