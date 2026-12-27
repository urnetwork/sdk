//go:build !ios_extension && !js

package sdk

// A session on a phone goes on after its person left the app or the screen went dark (DESIGN-COMPUTE §6.5, §20.7): its
// harness, and where the OS allows it a model of the phone's own. Without this it pauses at its next step and goes on when
// the app is in front again, which is also how each of the ends below leaves it: nothing is lost, and nothing is done twice.
//
// The app asks its OS for the time, and the host decides everything else. As the person leaves, the app reports
// SetForeground(false) and reads SidecarAppHostSnapshot.Work:
//
//	MayGoOn          it asks the OS for time, with a notice where the OS wants one, and says so with BeginWork. An OS that
//	                 gives none is EndWork
//	StateId          running: the notice stands, with a button that calls StopWork. Anything else: the app lets go of the
//	                 OS's time at once
//	                 paused: ReasonId says why, and the sessions go on when the person comes back
//	                 done: they ended by themselves, and have an answer or a question for the person
//	Notify, Quiet    the app shows a notice of the end now, and without a sound
//
// They pause by themselves while the battery is low or saved and the phone is hot (SetPower), and once the time is over.
// Nothing starts here: a session that nobody left running is not taken up by it, and once it has ended nothing keeps the
// phone awake.

import (
	"time"

	"github.com/urnetwork/sidecar"
)

// SidecarAppWork.StateId.
const (
	SidecarAppWorkNone    = ""
	SidecarAppWorkRunning = "running"
	SidecarAppWorkPaused  = "paused"
	SidecarAppWorkDone    = "done"
)

// Why the sessions paused: SidecarAppWork.ReasonId.
const (
	// the battery is low and doesn't charge
	SidecarAppWorkBattery = "battery"
	// the person saves the battery
	SidecarAppWorkPowerSave = "power_save"
	SidecarAppWorkHot       = "hot"
	// the time is over that the OS gives, or that this app takes
	SidecarAppWorkTime = "time"
	// the OS gave no time, or took it back
	SidecarAppWorkOs = "os"
	// the person said so on the notice
	SidecarAppWorkStopped = "stopped"
	// this phone runs its own models only for the app in front
	SidecarAppWorkModel = "model"
)

// How hot the phone is, as its OS says it: SidecarAppPower.HeatId.
const (
	SidecarAppHeatNormal   = ""
	SidecarAppHeatWarm     = "warm"
	SidecarAppHeatHot      = "hot"
	SidecarAppHeatCritical = "critical"
)

const (
	// the window of a grant, beside the SidecarAppWindow* that the apps report themselves
	sidecarAppWindowWork = sidecar.SidecarWindowWork
	// the least charge, in percent, with which sessions go on, and with which a model of the phone's own does
	sidecarAppWorkBatteryMin      = 10
	sidecarAppWorkModelBatteryMin = 20
	// the longest that sessions go on after the person left, whatever the OS gives, and what is kept of its time to pause in
	sidecarAppWorkMax    = 6 * time.Hour
	sidecarAppWorkMargin = 2 * time.Second
	// how long nothing is at work before that counts as the end: a session that pauses as the app leaves takes itself up
	// again, and one that ends may wake the one that launched it
	sidecarAppWorkSettle = 3 * time.Second
	// The steps after which half of the progress has passed: an event of a session is one, and so is each
	// sidecarAppWorkStepTime. Nobody knows how long a session takes
	sidecarAppWorkHalfStepCount = 200
	sidecarAppWorkStepTime      = 5 * time.Second
	// what the whole progress is
	SidecarAppWorkProgressWhole = 10_000
)

// How the phone stands, for SetPower.
type SidecarAppPower struct {
	// 0 to 100, and less than 0 where the phone doesn't say
	BatteryPercent int  `json:"battery_percent"`
	Charging       bool `json:"charging"`
	// the OS's battery saver or low power mode is on
	PowerSave bool `json:"power_save"`
	// a SidecarAppHeat* value
	HeatId string `json:"heat_id"`
}

func NewSidecarAppPower() *SidecarAppPower {
	return &SidecarAppPower{BatteryPercent: -1}
}

// The person's sessions at work on this phone. Immutable.
type SidecarAppWork struct {
	// SidecarAppWork* values. "" with the app in front, and before BeginWork
	StateId  string `json:"state_id"`
	ReasonId string `json:"reason_id"`
	// how many there are, or were as the person left; whether one of them is on a model of the phone's own
	Count   int  `json:"count"`
	OnModel bool `json:"on_model"`
	// they would go on without the person: the app asks its OS for the time as they leave
	MayGoOn bool `json:"may_go_on"`
	// How far the running ones are, of SidecarAppWorkProgressWhole, for an OS that ends what seems to stand still. It always
	// grows, with each report of the app's too (SetPower), and is no promise.
	Progress int `json:"progress"`
	// the app shows a notice of the end, where the OS lets it, and without a sound
	Notify bool `json:"notify"`
	Quiet  bool `json:"quiet"`
}

// What the host keeps of it, under stateLock.
type sidecarAppWorkState struct {
	power SidecarAppPower
	// the person isn't here, and what was at work as they left
	left     bool
	leftWith sidecar.HarnessSessionsAtWork
	// what is at work now
	now sidecar.HarnessSessionsAtWork

	stateId  string
	reasonId string
	began    time.Time
	// the phone's own models go on too
	ownModels bool
	// counts the begins and ends, so that a timer acts on its own alone
	turn int
	// nothing is at work, and the end is waited for; which wait that is
	resting bool
	restId  int
}

// How the phone's battery and heat stand. The app reports them as the person leaves, before BeginWork, and at each change until
// the work has ended.
func (self *SidecarAppHost) SetPower(power *SidecarAppPower) {
	if power == nil {
		return
	}
	now := *power
	self.update(func() { self.work.power = now })
}

// The OS lets the app run on for limitMillis, and with ownModels it lets the phone's own models run too. After
// SetForeground(false), for sessions that MayGoOn; else it changes nothing. Where the OS then gives more time than it gave at
// first, the app says so with another BeginWork, which changes how long they go on and nothing else, and never makes it shorter.
func (self *SidecarAppHost) BeginWork(limitMillis int64, ownModels bool) {
	self.update(func() {
		// what the report before this one changed
		self.followWorkWithLock()
		work := &self.work
		isMore := work.stateId == SidecarAppWorkRunning
		if !work.left || work.stateId != SidecarAppWorkNone && !isMore || work.leftWith.Count == 0 || limitMillis <= 0 {
			return
		}
		if !isMore && !ownModels && work.leftWith.OwnModelCount == work.leftWith.Count {
			self.pauseWorkWithLock(SidecarAppWorkModel)
			return
		}
		limit := sidecarAppWorkMax
		if limitMillis < (sidecarAppWorkMax + sidecarAppWorkMargin).Milliseconds() {
			limit = max(0, time.Duration(limitMillis)*time.Millisecond-sidecarAppWorkMargin)
		}
		now := self.platform.now()
		if isMore {
			// from the start of the work on, so that no number of them makes it longer than sidecarAppWorkMax
			limit = min(limit, work.began.Add(sidecarAppWorkMax).Sub(now))
			if !now.Add(limit).After(self.windows[sidecarAppWindowWork]) {
				return
			}
		} else {
			work.began, work.ownModels = now, ownModels
		}
		work.stateId, work.resting = SidecarAppWorkRunning, false
		work.turn += 1
		self.windows[sidecarAppWindowWork] = now.Add(limit)
		self.workLaterWithLock(limit, func() { self.pauseWorkWithLock(SidecarAppWorkTime) })
	})
}

// The OS gives the app no time, or takes it back: SidecarAppWorkTime where the time is over, or SidecarAppWorkOs.
func (self *SidecarAppHost) EndWork(reasonId string) {
	if reasonId != SidecarAppWorkTime {
		reasonId = SidecarAppWorkOs
	}
	self.update(func() {
		self.followWorkWithLock()
		self.pauseWorkWithLock(reasonId)
	})
}

// The person's word on the notice: the sessions pause until the app is in front again.
func (self *SidecarAppHost) StopWork() {
	self.update(func() {
		if self.work.stateId == SidecarAppWorkRunning {
			self.pauseWorkWithLock(SidecarAppWorkStopped)
		}
	})
}

// Calls end after wait, unless the work has begun or ended anew by then.
func (self *SidecarAppHost) workLaterWithLock(wait time.Duration, end func()) {
	turn := self.work.turn
	self.platform.after(wait, func() {
		self.update(func() {
			if self.work.turn == turn && self.work.stateId == SidecarAppWorkRunning {
				end()
			}
		})
	})
}

func (self *SidecarAppHost) pauseWorkWithLock(reasonId string) {
	work := &self.work
	if work.left && 0 < work.leftWith.Count && (work.stateId == SidecarAppWorkNone || work.stateId == SidecarAppWorkRunning) {
		self.endWorkWithLock(SidecarAppWorkPaused, reasonId)
	}
}

func (self *SidecarAppHost) endWorkWithLock(stateId string, reasonId string) {
	work := &self.work
	work.stateId, work.reasonId, work.resting = stateId, reasonId, false
	work.turn += 1
	delete(self.windows, sidecarAppWindowWork)
}

// Why sessions don't go on without the person as the phone stands now, "" where they do.
func (self *sidecarAppWorkState) powerReason(onModel bool) string {
	least := sidecarAppWorkBatteryMin
	if onModel {
		least = sidecarAppWorkModelBatteryMin
	}
	switch power := self.power; {
	case power.HeatId == SidecarAppHeatHot, power.HeatId == SidecarAppHeatCritical:
		return SidecarAppWorkHot
	case power.Charging:
		return ""
	case power.PowerSave:
		return SidecarAppWorkPowerSave
	case 0 <= power.BatteryPercent && power.BatteryPercent < least:
		return SidecarAppWorkBattery
	}
	return ""
}

// Takes what is at work now, and ends the work that the phone's state or its own end ends.
func (self *SidecarAppHost) followWorkWithLock() {
	work := &self.work
	work.now = sidecar.HarnessSessionsAtWork{}
	if session := self.session; session != nil && session.kindId == sidecarAppSessionApp && session.shown && session.core != nil {
		work.now = session.core.sessions
	}
	if self.foreground || self.closed || !self.gateOpen || self.account == nil {
		if work.left {
			self.endWorkWithLock(SidecarAppWorkNone, "")
			work.left, work.leftWith, work.ownModels = false, sidecar.HarnessSessionsAtWork{}, false
		}
		return
	}
	if !work.left {
		work.left, work.leftWith = true, work.now
	}
	if work.stateId == SidecarAppWorkNone {
		if reasonId := work.powerReason(0 < work.leftWith.OwnModelCount); reasonId != "" {
			self.pauseWorkWithLock(reasonId)
		}
	}
	if work.stateId != SidecarAppWorkRunning {
		return
	}
	if reasonId := work.powerReason(work.ownModels && 0 < work.leftWith.OwnModelCount); reasonId != "" {
		self.pauseWorkWithLock(reasonId)
		return
	}
	if 0 < work.now.Count {
		work.resting = false
		return
	}
	if work.resting {
		return
	}
	work.resting = true
	work.restId += 1
	restId := work.restId
	self.workLaterWithLock(sidecarAppWorkSettle, func() {
		if !self.work.resting || self.work.restId != restId {
			return
		}
		switch work := &self.work; {
		case work.leftWith.EndedCount < work.now.EndedCount:
			self.endWorkWithLock(SidecarAppWorkDone, "")
		case !work.ownModels && 0 < work.leftWith.OwnModelCount:
			self.endWorkWithLock(SidecarAppWorkPaused, SidecarAppWorkModel)
		default:
			self.endWorkWithLock(SidecarAppWorkNone, "")
			// nothing is left that would go on
			work.leftWith = work.now
		}
	})
}

func (self *SidecarAppHost) workSnapshotWithLock() *SidecarAppWork {
	work := &self.work
	sessions := work.now
	if work.left && (work.now.Count == 0 || work.stateId != SidecarAppWorkRunning) {
		sessions = work.leftWith
	}
	snapshot := &SidecarAppWork{StateId: work.stateId, ReasonId: work.reasonId, Count: sessions.Count, OnModel: 0 < sessions.OwnModelCount}
	switch work.stateId {
	case SidecarAppWorkNone:
		snapshot.MayGoOn = 0 < sessions.Count && !self.keepRunning && work.powerReason(snapshot.OnModel) == ""
	case SidecarAppWorkRunning:
		snapshot.MayGoOn = true
		steps := max(0, int64(work.now.StepCount-work.leftWith.StepCount)) + int64(self.platform.now().Sub(work.began)/sidecarAppWorkStepTime)
		snapshot.Progress = int(SidecarAppWorkProgressWhole * steps / (steps + sidecarAppWorkHalfStepCount))
	default:
		instance := self.place.instance
		wanted, _ := self.wantedNoticesWithLock(instance)
		// what the person stopped themselves is no news, and an end that they want no notices of is none either
		snapshot.Notify = work.stateId == SidecarAppWorkPaused && work.reasonId != SidecarAppWorkStopped || work.stateId == SidecarAppWorkDone && wanted.finishes
		now := self.zone.at(self.platform.now().UnixMilli())
		snapshot.Quiet = self.noticeSettings[instance].quietAt(60*now.Hour() + now.Minute())
	}
	return snapshot
}
