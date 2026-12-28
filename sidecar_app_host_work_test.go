//go:build !ios_extension && !js && !ios && !android

package sdk

// Sessions that go on after the person left, around a scripted Sidecar: when they may, what pauses them, and what the app
// shows of their end.

import (
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The core says that count sessions are at work, own of them on the phone's own model, and that ended ones have ended.
func (self *testAppRole) works(count int, own int, ended int, steps int64) {
	core := newTestAppCore(testAppMemberId, "online", "")
	core.sessions = sidecar.HarnessSessionsAtWork{Count: count, OwnModelCount: own, EndedCount: ended, StepCount: steps}
	self.saysAll(core)
}

// An app in front with sessions at work.
func (self *testAppHost) frontAtWork(count int, own int) *testAppRole {
	self.t.Helper()
	role := self.front("online", "")
	role.works(count, own, 0, 0)
	role.called()
	return role
}

func (self *testAppHost) atWork() string {
	work := self.GetSnapshot().Work
	return strings.TrimSpace(work.StateId + " " + work.ReasonId)
}

// A session goes on under the OS's grant until it has ended, and the app then tells of its answer. While it pauses and takes
// itself up again as the app leaves, nothing is over.
func TestSidecarAppHostWorksOnAfterThePersonLeft(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(&SidecarNotificationsAllowed{Finishes: true})
		role := host.frontAtWork(1, 1)
		connect.AssertEqual(t, host.GetSnapshot().Work.MayGoOn, true)
		host.SetForeground(false)
		role.works(0, 0, 0, 0)
		work := host.GetSnapshot().Work
		connect.AssertEqual(t, []any{work.StateId, work.MayGoOn, work.Count, work.OnModel}, []any{"", true, 1, true})
		connect.AssertEqual(t, role.called(), "back")
		host.BeginWork((24 * time.Hour).Milliseconds(), true)
		connect.AssertEqual(t, role.called(), "work:6h0m0s:true")
		testAppAfter(time.Second)
		role.works(1, 1, 0, 200)
		connect.AssertEqual(t, host.GetSnapshot().Work.Progress, SidecarAppWorkProgressWhole/2)
		// also while a session waits long for its model
		testAppAfter(time.Minute)
		host.SetPower(NewSidecarAppPower())
		connect.AssertEqual(t, SidecarAppWorkProgressWhole/2 < host.GetSnapshot().Work.Progress, true)
		// past the time after which a paused Sidecar closes, and past a search of the OS's
		testAppAfter(time.Hour)
		host.SetWindow(SidecarAppWindowSearch, 60000)
		host.SetWindow(SidecarAppWindowSearch, 0)
		connect.AssertEqual(t, host.atWork(), "running")
		connect.AssertEqual(t, role.called(), "")

		role.works(0, 0, 1, 300)
		connect.AssertEqual(t, host.atWork(), "running")
		testAppAfter(sidecarAppWorkSettle)
		connect.AssertEqual(t, host.atWork(), "done")
		connect.AssertEqual(t, host.GetSnapshot().Work.Notify, true)
		connect.AssertEqual(t, strings.HasPrefix(role.called(), "end-work"), true)
		host.SetForeground(true)
		connect.AssertEqual(t, host.atWork(), "")
	})
}

// An iPhone gives some seconds at once and more a moment later: the sessions go on without a stop, up to the end of the longer.
func TestSidecarAppHostTakesMoreTimeForTheWork(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontAtWork(1, 0)
		host.SetForeground(false)
		host.BeginWork(20000, false)
		testAppAfter(time.Second)
		host.BeginWork(time.Hour.Milliseconds(), false)
		host.BeginWork(1000, false)
		connect.AssertEqual(t, role.called(), "back work:6h0m0s:false")
		testAppAfter(time.Minute)
		connect.AssertEqual(t, host.atWork(), "running")
		testAppAfter(time.Hour)
		connect.AssertEqual(t, host.atWork(), "paused time")
		// the few minutes that a left Sidecar stays paused are long over (owner decision 1097)
		connect.AssertEqual(t, role.called(), "end-work close")
	})
}

// Whatever ends the grant leaves the sessions paused, and says why. The person's own word needs no notice.
func TestSidecarAppHostPausesTheWork(t *testing.T) {
	for reasonId, end := range map[string]func(host *testAppHost){
		SidecarAppWorkBattery:   func(host *testAppHost) { host.SetPower(&SidecarAppPower{BatteryPercent: 9}) },
		SidecarAppWorkPowerSave: func(host *testAppHost) { host.SetPower(&SidecarAppPower{BatteryPercent: -1, PowerSave: true}) },
		SidecarAppWorkHot: func(host *testAppHost) {
			host.SetPower(&SidecarAppPower{BatteryPercent: 100, Charging: true, HeatId: SidecarAppHeatHot})
		},
		SidecarAppWorkTime:    func(host *testAppHost) { testAppAfter(time.Minute) },
		SidecarAppWorkOs:      func(host *testAppHost) { host.EndWork("whatever") },
		SidecarAppWorkStopped: func(host *testAppHost) { host.StopWork() },
	} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			t.Log(reasonId)
			role := host.frontAtWork(2, 0)
			host.SetForeground(false)
			host.BeginWork(60000, false)
			connect.AssertEqual(t, role.called(), "back work:6h0m0s:false")
			// enough for a session that isn't on the phone's own model
			host.SetPower(&SidecarAppPower{BatteryPercent: 10})
			connect.AssertEqual(t, host.atWork(), "running")
			end(host)
			connect.AssertEqual(t, host.atWork(), "paused "+reasonId)
			connect.AssertEqual(t, role.called(), "end-work")
			connect.AssertEqual(t, host.GetSnapshot().Work.Notify, reasonId != SidecarAppWorkStopped)
			connect.AssertEqual(t, host.GetSnapshot().Work.MayGoOn, false)
			// it is over until the person is back
			host.BeginWork(60000, false)
			host.SetPower(&SidecarAppPower{BatteryPercent: 100})
			connect.AssertEqual(t, host.atWork(), "paused "+reasonId)
			connect.AssertEqual(t, role.called(), "")
		})
	}
}

// A phone that is already low, one that gives no time, and one that runs its own models only in front say so as the person
// leaves. With nothing at work there is nothing to say.
func TestSidecarAppHostSaysThatTheWorkCantGoOn(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetPower(&SidecarAppPower{BatteryPercent: 19})
		role := host.frontAtWork(1, 1)
		connect.AssertEqual(t, host.GetSnapshot().Work.MayGoOn, false)
		host.SetForeground(false)
		connect.AssertEqual(t, host.atWork(), "paused battery")
		connect.AssertEqual(t, role.called(), "back")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		// an app that says how the phone stands just after the person left
		host.frontAtWork(1, 0)
		host.SetForeground(false)
		host.SetPower(&SidecarAppPower{BatteryPercent: 50, PowerSave: true})
		connect.AssertEqual(t, host.atWork(), "paused power_save")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.frontAtWork(1, 0)
		host.SetForeground(false)
		host.EndWork(SidecarAppWorkOs)
		connect.AssertEqual(t, host.atWork(), "paused os")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontAtWork(1, 1)
		host.SetForeground(false)
		host.BeginWork(30000, false)
		connect.AssertEqual(t, host.atWork(), "paused model")
		connect.AssertEqual(t, role.called(), "back")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		// one on the phone's own model and one that isn't: the second goes on, and the first waits for the person
		role := host.frontAtWork(2, 1)
		host.SetForeground(false)
		host.BeginWork(30000, false)
		role.works(1, 0, 0, 0)
		connect.AssertEqual(t, host.atWork(), "running")
		role.works(0, 0, 0, 0)
		testAppAfter(sidecarAppWorkSettle)
		connect.AssertEqual(t, host.atWork(), "paused model")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontAtWork(0, 0)
		host.SetForeground(false)
		host.BeginWork(30000, true)
		host.EndWork(SidecarAppWorkOs)
		connect.AssertEqual(t, host.atWork(), "")
		connect.AssertEqual(t, role.called(), "back")
	})
}
