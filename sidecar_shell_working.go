//go:build !ios_extension && !sidecar_page

package sdk

// The moving icons of Bot and Burner (DESIGN-ICON.md 5) as the shell's tabs say them, SidecarShellTab.Working: Bot's
// while an agent is at work on any of the person's devices, Burner's while this device takes a message in, sends one or
// unsubscribes. A yes stands for at least WorkingHold, so that one arriving message is seen. Nothing is asked and
// nothing moves while the app is hidden (SetForeground).
//
// Bot's dot, SidecarShellTab.NeedsYou, comes from the same source: an agent on any of the person's devices waits for the
// person (Q-UI-12). It is no motion, so it is held for no time.

import (
	"time"
)

// The tunables of the shell.
type sidecarShellSettings struct {
	View *sidecarViewSettings
	// How long Working stays true once it is, however short what it tells of. Burner's wheel turns by one face in it.
	WorkingHold time.Duration
}

func defaultSidecarShellSettings() *sidecarShellSettings {
	return &sidecarShellSettings{
		View:        defaultSidecarViewSettings(),
		WorkingHold: time.Second,
	}
}

// What a Sidecar tells of the two icons: that Bot's or Burner's source is at work, and that it no longer is. What
// lasts no time is told as a yes and a no. And whether an agent waits for the person.
type sidecarShellWorkingChanged struct {
	bot         func(working bool)
	burner      func(working bool)
	botNeedsYou func(needsYou bool)
}

// One icon's source and until when its last yes shows.
type sidecarShellWorking struct {
	working bool
	until   time.Time
	// a look at until is on its way
	waiting bool
}

// Whether the app is shown, true at first: the app says it each time it comes to the front and goes behind. Hidden, both
// icons are still, and neither the core nor the daemon is asked for them; shown again, they start from what is so then,
// so what came meanwhile moves nothing.
func (self *SidecarShellViewController) SetForeground(foreground bool) {
	self.do(func() {
		if self.hidden != foreground {
			return
		}
		self.hidden = !foreground
		if self.hidden {
			self.leaveWorking()
		} else if self.following {
			self.followWorking()
		}
	})
}

func (self *SidecarShellViewController) followWorking() {
	if self.owner == nil || self.hidden || self.workingSub != nil {
		return
	}
	workingId := self.workingId
	told := func(held *sidecarShellWorking, show func(state *sidecarShellState, working bool)) func(working bool) {
		return func(working bool) {
			self.do(func() {
				if self.workingId == workingId {
					self.setWorking(held, working, show)
				}
			})
		}
	}
	self.workingSub = self.owner.listenWorking(sidecarShellWorkingChanged{
		bot: told(&self.botWorking, func(state *sidecarShellState, working bool) {
			state.botWorking = working
		}),
		burner: told(&self.burnerWorking, func(state *sidecarShellState, working bool) {
			state.burnerWorking = working
		}),
		botNeedsYou: func(needsYou bool) {
			self.do(func() {
				if self.workingId == workingId {
					self.change(func(state *sidecarShellState) { state.botNeedsYou = needsYou })
				}
			})
		},
	})
}

// Stops hearing what moves the icons, which are still at once. The dot goes with them, and is told anew.
func (self *SidecarShellViewController) leaveWorking() {
	self.workingId += 1
	if self.workingSub != nil {
		self.workingSub.Close()
		self.workingSub = nil
	}
	self.botWorking, self.burnerWorking = sidecarShellWorking{}, sidecarShellWorking{}
	self.change(func(state *sidecarShellState) {
		state.botWorking, state.burnerWorking, state.botNeedsYou = false, false, false
	})
}

// Shows what a source said last: a yes at once, a no once the last yes has stood for WorkingHold.
func (self *SidecarShellViewController) setWorking(held *sidecarShellWorking, working bool, show func(state *sidecarShellState, working bool)) {
	held.working = working
	now := time.Now()
	if working {
		held.until = now.Add(self.workingHold)
	}
	wait := held.until.Sub(now)
	self.change(func(state *sidecarShellState) {
		show(state, working || 0 < wait)
	})
	if working || wait <= 0 || held.waiting {
		return
	}
	held.waiting = true
	workingId := self.workingId
	time.AfterFunc(wait, func() {
		self.do(func() {
			if self.workingId != workingId {
				return
			}
			held.waiting = false
			if !held.working {
				self.setWorking(held, false, show)
			}
		})
	})
}
