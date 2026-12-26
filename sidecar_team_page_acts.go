//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_page_acts.go -- what became of a removal or an invite that a person decided on in the key origin's own
// sheet (sidecar_team_sheet_view_controller_page.go), for ur.io's page to say (sidecar_team_membership_view_controller_page.go).
// The sheet's controllers have a Sidecar of their own (NewSidecarOfPageFrame) and close with the sheet, so it is kept here,
// for the one core that the Worker runs. The page hears how it went. The link of an invite is a secret for the sheet alone,
// and the page hears only that there is one.

import (
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// One act and what came of it.
type sidecarTeamPageAct struct {
	// SidecarTeamSheetRemove or SidecarTeamSheetInvite
	kind string
	// SidecarTeamStepSending, SidecarTeamStepDone or SidecarTeamStepFailed
	step     string
	memberId string
	email    string
	outcome  *sidecarTeamRemovalOutcome
	err      *sidecarTeamError
}

// Safe for concurrent use.
type sidecarTeamPageActs struct {
	stateLock sync.Mutex
	// whose the rest is: that of another is forgotten
	core    *sidecar.Sidecar
	last    *sidecarTeamPageAct
	link    string
	linkAsk *sidecar.MemberInviteAsk

	listeners *connect.CallbackList[func()]
}

// The Worker has one core at a time.
var sidecarTeamActsOfPage = &sidecarTeamPageActs{listeners: connect.NewCallbackList[func()]()}

// Hears a change, until the answer closes.
func (self *sidecarTeamPageActs) listen(changed func()) Sub {
	callbackId := self.listeners.Add(changed)
	return newSub(func() { self.listeners.Remove(callbackId) })
}

func (self *sidecarTeamPageActs) edit(core *sidecar.Sidecar, change func()) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.core != core {
			self.core, self.last, self.link, self.linkAsk = core, nil, "", nil
		}
		change()
	}()
	for _, changed := range self.listeners.Get() {
		changed()
	}
}

// Says where an act stands, nil to say nothing any more.
func (self *sidecarTeamPageActs) say(core *sidecar.Sidecar, act *sidecarTeamPageAct) {
	self.edit(core, func() { self.last = act })
}

func (self *sidecarTeamPageActs) said(core *sidecar.Sidecar) *sidecarTeamPageAct {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.core != core {
		return nil
	}
	return self.last
}

// Holds the link of the invite that ask made until the person has it, "" once they do.
func (self *sidecarTeamPageActs) holdLink(core *sidecar.Sidecar, link string, ask *sidecar.MemberInviteAsk) {
	self.edit(core, func() { self.link, self.linkAsk = link, ask })
}

func (self *sidecarTeamPageActs) heldLink(core *sidecar.Sidecar) (string, *sidecar.MemberInviteAsk) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.core != core {
		return "", nil
	}
	return self.link, self.linkAsk
}
