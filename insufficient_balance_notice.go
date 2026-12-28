//go:build !sidecar_page

package sdk

// insufficient_balance_notice.go -- the quiet time of the out of data notice.
//
// Every app posts a local notification while the account is out of data, or a
// paying account is at a data limit, and a connection is requested: the
// insufficient balance notice ("Insufficient balance", "Data limit reached").
// Each app decides when the notice shows and when it goes, once per episode of
// refusal. Near the end of the data the refusal comes and goes: data that open
// contracts give back clears it for a while, that data gets used up, and the
// refusal is back. Each return used to alert again.
//
// InsufficientBalanceNoticeQuietTime decides whether a notice that goes up
// alerts, the same on every platform (owner, 2026-12-04). A notice that comes
// back within the quiet time (10 minutes) of the last one going away shows
// again without alerting: no banner, no sound, no pop-up. Every other notice
// alerts: the first one, one after the quiet time, and the first one after
// 00:00 UTC (when the free data refreshes) since the last one went away, so
// each day's new run out is announced. A correction of a notice that shows
// (new words in place) never alerts, and stays the app's own.
//
// The quiet time is real time, sleep included: a phone or computer that slept
// through it is past it. Go's monotonic clock stops in sleep on darwin, linux
// and android, and the wall clock can be set back, so both are read, and a
// notice is quiet only while both say the quiet time has not passed.
//
// The browser extension runs without the Go sdk and uses the TypeScript twin
// (js/src/insufficient_balance_notice.ts). Both replay
// js/test/insufficient_balance_notice_vectors.json.

import (
	"sync"
	"time"
)

// insufficientBalanceNoticeSettings holds the quiet time.
type insufficientBalanceNoticeSettings struct {
	// A notice that comes back within this long of the last one going away
	// shows without alerting. 10 minutes is the time the owner chose
	// (2026-12-04): it spans the returns of a balance that runs dry, and a new
	// run out on another day still alerts. A non-positive value turns the
	// quiet time off: every notice alerts.
	QuietTime time.Duration
}

func defaultInsufficientBalanceNoticeSettings() *insufficientBalanceNoticeSettings {
	return &insufficientBalanceNoticeSettings{
		QuietTime: 10 * time.Minute,
	}
}

// InsufficientBalanceNoticeQuietTime is told when the app's notice goes up and
// when it goes away, and answers whether it alerts. An app keeps one for the
// notice, whichever words it says.
//
// Safe for concurrent use.
type InsufficientBalanceNoticeQuietTime struct {
	settings *insufficientBalanceNoticeSettings

	stateLock sync.Mutex
	// a notice shows
	shown bool
	// a notice showed and went away at removeTime
	removed    bool
	removeTime time.Time
}

func NewInsufficientBalanceNoticeQuietTime() *InsufficientBalanceNoticeQuietTime {
	return newInsufficientBalanceNoticeQuietTimeWithSettings(defaultInsufficientBalanceNoticeSettings())
}

func newInsufficientBalanceNoticeQuietTimeWithSettings(
	settings *insufficientBalanceNoticeSettings,
) *InsufficientBalanceNoticeQuietTime {
	return &InsufficientBalanceNoticeQuietTime{
		settings: settings,
	}
}

// Post is called when the notice goes up where none shows. It returns true
// when the notice alerts, and false when it shows without alerting.
func (self *InsufficientBalanceNoticeQuietTime) Post() bool {
	return self.post(time.Now())
}

// Remove is called when the notice that shows goes away.
func (self *InsufficientBalanceNoticeQuietTime) Remove() {
	self.remove(time.Now())
}

func (self *InsufficientBalanceNoticeQuietTime) post(now time.Time) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.shown {
		// it went up already, and alerted then or not
		return false
	}
	self.shown = true
	return !self.removed || insufficientBalanceNoticeAlerts(self.removeTime, now, self.settings.QuietTime)
}

func (self *InsufficientBalanceNoticeQuietTime) remove(now time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if !self.shown {
		// nothing went away: a notice that never showed starts no quiet time
		return
	}
	self.shown = false
	self.removed = true
	self.removeTime = now
}

// insufficientBalanceNoticeAlerts reports whether a notice that goes up at now
// alerts, the last one having gone away at removeTime. It is quiet only while
// both clocks put now less than quietTime after removeTime, on the same UTC day.
func insufficientBalanceNoticeAlerts(removeTime time.Time, now time.Time, quietTime time.Duration) bool {
	// the monotonic clock when both times have a reading of it, which stops in
	// sleep on some platforms
	elapsed := now.Sub(removeTime)
	// the wall clock, which runs in sleep but can be set back
	wallElapsed := now.Round(0).Sub(removeTime.Round(0))
	// a clock that went back says nothing about the time between
	if elapsed < 0 || quietTime <= elapsed {
		return true
	}
	if wallElapsed < 0 || quietTime <= wallElapsed {
		return true
	}
	// the free data refreshes at 00:00 UTC: a run out on a new day is new
	return !now.Truncate(24 * time.Hour).Equal(removeTime.Truncate(24 * time.Hour))
}
