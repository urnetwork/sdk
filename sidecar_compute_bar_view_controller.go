//go:build !ios_extension

package sdk

// sidecar_compute_bar_view_controller.go -- the compute balance bar, which an app
// draws under each transfer balance bar: what was used of the network's compute
// credit in the period under way, what is set aside and what is available. A tap
// opens the balance's page (sidecar_compute_view_controller.go).
//
// One controller serves every bar of an app. It makes one small request, and not
// the page's: when it starts, with the transfer balance at most once a minute, and
// when something moved the balance. An account with no credit is asked about more
// seldom, since only an act or a payment changes it.

import (
	"context"
	"errors"
	"math"
	"math/bits"
	"time"
)

type SidecarComputeBarViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ComputeBarChanged()
}

// What Used counts from (SidecarComputeBarSnapshot.Period). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// the compute plan's last renewal
	SidecarComputeBarPeriodPlan = "plan"
	// the last 30 days, without a plan
	SidecarComputeBarPeriodRecent = "recent"
)

const (
	// the whole width of the bar
	sidecarComputeBarPoints = 10_000
	// the least of a part that is not 0, so that it can be seen
	sidecarComputeBarLeastPoints = 150
	// the most that one part may be: three of them still add up
	sidecarComputeBarMaxNanoUsd = math.MaxInt64 / 3
)

// The tunables of the bar.
type sidecarComputeBarSettings struct {
	view *sidecarViewSettings
	// The least time between two reads that nothing but the transfer balance asked
	// for.
	PollInterval time.Duration
	// The same for an account with no credit, and for a person who may not see it.
	IdleInterval time.Duration
	// The least time between two reads when the balance moves again and again, or
	// after a read that failed.
	MoveInterval time.Duration
}

func defaultSidecarComputeBarSettings() *sidecarComputeBarSettings {
	return &sidecarComputeBarSettings{
		view:         defaultSidecarViewSettings(),
		PollInterval: time.Minute,
		IdleInterval: 10 * time.Minute,
		MoveInterval: 10 * time.Second,
	}
}

// Where the bar reads.
type sidecarComputeBarSource interface {
	sidecarViewMember
	amounts(ctx context.Context) (*sidecarComputeBarAmounts, error)
	// polled is a time to read when the last one is old, and moved one to read soon;
	// version is the balance's as it is now, 0 for unknown.
	listen(polled func(), moved func(version int64)) Sub
}

// The balance and its period, of one moment. Money is in nano-USD.
type sidecarComputeBarAmounts struct {
	// rises at each change
	version int64
	// active, low, grace, suspended or closed
	state string
	// whether the period is the compute plan's
	plan bool
	// midnight UTC of its first day
	startMillis      int64
	usedNanoUsd      int64
	setAsideNanoUsd  int64
	availableNanoUsd int64
	updateMillis     int64
}

// The service has no compute balance to show: none yet, or it is one of before
// the bar.
var errSidecarComputeBarNone = &sidecarReadError{state: SidecarReadUnavailable}

// The person's role does not see what the network used.
var errSidecarComputeBarNotAllowed = &sidecarReadError{state: SidecarReadNotAllowed}

var errSidecarComputeBarAnswer = errors.New("the compute balance's period lacks what it must have")

// The amounts held to what they may be. What an account with no credit has is 0,
// and no part is ever below 0 but what is available.
func (self *sidecarComputeBarAmounts) checked() (*sidecarComputeBarAmounts, error) {
	if self.startMillis <= 0 || self.usedNanoUsd < 0 || self.setAsideNanoUsd < 0 {
		return nil, errSidecarComputeBarAnswer
	}
	checked := *self
	checked.usedNanoUsd = min(self.usedNanoUsd, sidecarComputeBarMaxNanoUsd)
	checked.setAsideNanoUsd = min(self.setAsideNanoUsd, sidecarComputeBarMaxNanoUsd)
	checked.availableNanoUsd = max(-sidecarComputeBarMaxNanoUsd, min(self.availableNanoUsd, sidecarComputeBarMaxNanoUsd))
	return &checked, nil
}

// The widths of parts, none below 0, in points of the whole bar: together exactly
// the whole, or all 0 when there is nothing. A part that isn't 0 has at least the
// least width, which the widest gives.
func sidecarComputeBarShares(parts [3]int64) [3]int64 {
	total := uint64(parts[0]) + uint64(parts[1]) + uint64(parts[2])
	points := [3]int64{}
	if total == 0 {
		return points
	}
	widest, left := 0, int64(sidecarComputeBarPoints)
	for i, part := range parts {
		if part == 0 {
			continue
		}
		high, low := bits.Mul64(uint64(part), sidecarComputeBarPoints)
		share, _ := bits.Div64(high, low, total)
		points[i] = max(sidecarComputeBarLeastPoints, int64(share))
		left -= points[i]
		if parts[widest] < part {
			widest = i
		}
	}
	points[widest] += left
	return points
}

type sidecarComputeBarState struct {
	read    sidecarRead
	amounts sidecarComputeBarAmounts
}

// The compute balance bar. It is safe for concurrent use.
type SidecarComputeBarViewController struct {
	*sidecarView[sidecarComputeBarState]

	settings *sidecarComputeBarSettings
	source   sidecarComputeBarSource
	amounts  sidecarReader[sidecarComputeBarState, *sidecarComputeBarAmounts]

	// when it was last asked, the zero time for never
	askedAt time.Time
	// a read that waits for its time
	waitAsks sidecarViewAsks

	// the Sidecar that is attached, by what listens to it, nil for none
	owner     func(moved func()) Sub
	ownerSub  Sub
	following bool
}

func newSidecarComputeBarViewController(ctx context.Context, source sidecarComputeBarSource, settings *sidecarComputeBarSettings) *SidecarComputeBarViewController {
	self := &SidecarComputeBarViewController{settings: settings, source: source}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarComputeBarState{}, sidecarViewHooks[sidecarComputeBarState]{
		member: source,
		left: func(state *sidecarComputeBarState) {
			state.read.fail(errSidecarComputeBarNotAllowed, time.Time{})
		},
		start: self.start,
		stop:  self.stop,
	})
	self.amounts = sidecarReader[sidecarComputeBarState, *sidecarComputeBarAmounts]{
		view:   self.sidecarView,
		readOf: func(state *sidecarComputeBarState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarComputeBarAmounts, error) {
			amounts, err := source.amounts(ctx)
			if errors.Is(err, errSidecarComputeBarNone) && self.current().read.answered {
				// it had a balance a moment ago, so it is out for a while and not without one
				return nil, errSidecarComputeBarAnswer
			}
			if err != nil {
				return nil, err
			}
			return amounts.checked()
		},
		set: func(state *sidecarComputeBarState, amounts *sidecarComputeBarAmounts) bool {
			state.amounts = *amounts
			return amounts.usedNanoUsd == 0 && amounts.setAsideNanoUsd == 0 && amounts.availableNanoUsd == 0
		},
	}
	return self
}

func (self *SidecarComputeBarViewController) AddListener(listener SidecarComputeBarViewListener) Sub {
	return self.listen(listener.ComputeBarChanged)
}

func (self *SidecarComputeBarViewController) start() {
	self.following = true
	self.keep(self.source.listen(func() {
		self.do(self.polled)
	}, func(version int64) {
		self.do(func() {
			self.moved(version)
		})
	}))
	self.followOwner()
	self.ask(false)
}

func (self *SidecarComputeBarViewController) stop() {
	self.following = false
	self.leaveOwner()
}

// Hears of what owner's own acts did, in place of the one before; nil for none.
func (self *SidecarComputeBarViewController) attach(owner func(moved func()) Sub) {
	self.do(func() {
		self.leaveOwner()
		self.owner = owner
		if self.following {
			self.followOwner()
		}
	})
}

func (self *SidecarComputeBarViewController) followOwner() {
	if self.owner == nil {
		return
	}
	self.ownerSub = self.owner(func() {
		self.do(func() {
			self.moved(0)
		})
	})
}

func (self *SidecarComputeBarViewController) leaveOwner() {
	if self.ownerSub != nil {
		self.ownerSub.Close()
		self.ownerSub = nil
	}
}

// Reads the balance again, for the person's pull or Retry.
func (self *SidecarComputeBarViewController) Refresh() {
	self.do(func() {
		self.ask(true)
	})
}

func (self *SidecarComputeBarViewController) ask(asked bool) {
	self.waitAsks.drop()
	self.askedAt = time.Now()
	self.amounts.ask(asked)
}

// The transfer balance was read: the bar beside it is, when its own is old.
func (self *SidecarComputeBarViewController) polled() {
	read := &self.current().read
	interval := self.settings.PollInterval
	switch {
	case read.hidden == SidecarReadNotAllowed || read.answered && read.empty && !read.failed:
		interval = self.settings.IdleInterval
	case read.failed && read.hidden == "":
		interval = self.settings.MoveInterval
	}
	if interval <= time.Since(self.askedAt) {
		self.ask(false)
	}
}

// The balance moved: it is read soon, and once for all that moves until then.
func (self *SidecarComputeBarViewController) moved(version int64) {
	state := self.current()
	if !self.following || version != 0 && state.read.answered && version == state.amounts.version {
		return
	}
	wait := self.settings.MoveInterval - time.Since(self.askedAt)
	if wait <= 0 {
		self.ask(false)
		return
	}
	if self.waitAsks.asking() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.waitAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(bool, error) {
		self.ask(false)
	})
}

// The bar at one moment. Money is in nano-USD. Immutable.
type SidecarComputeBarSnapshot struct {
	// Rises at every change, and is never 0.
	Version int64 `json:"version"`
	// Whether there is a bar at all: the service has compute, and this person may
	// see what the network used of it.
	Shown bool              `json:"shown"`
	Read  *SidecarReadState `json:"read"`
	// active, low, grace, suspended or closed, "" before the first answer.
	State string `json:"state"`

	// What Used counts from: a SidecarComputeBarPeriod* value, and its first UTC
	// day, YYYY-MM-DD. Both "" before the first answer.
	Period         string `json:"period"`
	PeriodStartDay string `json:"period_start_day"`

	UsedNanoUsd     int64 `json:"used_nano_usd"`
	SetAsideNanoUsd int64 `json:"set_aside_nano_usd"`
	// Below 0 for a balance that ran under, which is no part of the bar then.
	AvailableNanoUsd int64 `json:"available_nano_usd"`
	// The three parts together.
	TotalNanoUsd int64 `json:"total_nano_usd"`

	// How wide each part is, of 10,000: together exactly that, or all 0 for an
	// empty bar.
	UsedPoints      int64 `json:"used_points"`
	SetAsidePoints  int64 `json:"set_aside_points"`
	AvailablePoints int64 `json:"available_points"`

	// The settlement the amounts are exact to, 0 before the first answer.
	UpdateMillis int64 `json:"update_millis"`
}

func (self *SidecarComputeBarViewController) GetSnapshot() *SidecarComputeBarSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version)
}

func (self *sidecarComputeBarState) snapshot(version int64) *SidecarComputeBarSnapshot {
	snapshot := &SidecarComputeBarSnapshot{Version: version, Read: self.read.snapshot()}
	snapshot.Shown = snapshot.Read.State != SidecarReadUnavailable && snapshot.Read.State != SidecarReadNotAllowed
	if !self.read.answered {
		return snapshot
	}
	amounts := &self.amounts
	available := max(0, amounts.availableNanoUsd)
	points := sidecarComputeBarShares([3]int64{amounts.usedNanoUsd, amounts.setAsideNanoUsd, available})
	snapshot.State = amounts.state
	snapshot.Period = SidecarComputeBarPeriodRecent
	if amounts.plan {
		snapshot.Period = SidecarComputeBarPeriodPlan
	}
	snapshot.PeriodStartDay = time.UnixMilli(amounts.startMillis).UTC().Format(time.DateOnly)
	snapshot.UsedNanoUsd, snapshot.SetAsideNanoUsd, snapshot.AvailableNanoUsd = amounts.usedNanoUsd, amounts.setAsideNanoUsd, amounts.availableNanoUsd
	snapshot.TotalNanoUsd = amounts.usedNanoUsd + amounts.setAsideNanoUsd + available
	snapshot.UsedPoints, snapshot.SetAsidePoints, snapshot.AvailablePoints = points[0], points[1], points[2]
	snapshot.UpdateMillis = amounts.updateMillis
	return snapshot
}
