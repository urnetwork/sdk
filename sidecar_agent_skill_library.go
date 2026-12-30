//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_skill_library.go -- the skill library's switch on an agent's page
// (DESIGN-UI.md's T8; DESIGN-COMPUTE.md §60.4): whether the agent's session may use the
// library, from its next search on.
//
// A session goes by the agent at its top, the one that the person started, so the agents
// that it started have no switch. Neither has one of another device, nor any on a device
// that keeps no library.

import (
	"context"
)

type sidecarAgentSkillLibrarySource interface {
	// Whether the session of a run may use the library. isHere is false for a run that this
	// device doesn't hold, and where it keeps no library.
	sessionLibraryOn(ctx context.Context, runId string) (on bool, isHere bool, err error)
	setSessionLibraryOn(ctx context.Context, runId string, on bool) error
}

// The switch of the run it was read for. Immutable.
type sidecarAgentSkillLibrary struct {
	// "" for an agent that has none
	runId     string
	canSet    bool
	on        sidecarSkillLibrarySwitch
	errorId   string
	errorText string
}

// The run whose session the page's switch is about, "" for none.
func (self *sidecarAgentState) librarySessionRunId() string {
	if self.facts == nil || !self.here || self.facts.Retired || self.facts.ParentName != "" {
		return ""
	}
	return self.facts.RunId
}

// Reads the switch by itself, with each read of the card. One that fails leaves what is
// shown.
func (self *SidecarAgentViewController) readSkillLibrary() {
	runId := self.current().librarySessionRunId()
	if runId != self.current().skillLibrary.runId {
		self.change(func(state *sidecarAgentState) {
			state.skillLibrary = sidecarAgentSkillLibrary{runId: runId}
		})
	}
	self.libraryReads.drop()
	if runId == "" {
		return
	}
	self.asking(true, func() {
		sidecarViewAsk(self.sidecarView, &self.libraryReads, func(ctx context.Context) (*sidecarAgentSkillLibrary, error) {
			on, isHere, err := self.source.sessionLibraryOn(ctx, runId)
			return &sidecarAgentSkillLibrary{canSet: isHere, on: sidecarSkillLibrarySwitch{saved: on}}, err
		}, func(answer *sidecarAgentSkillLibrary, err error) {
			if err != nil {
				return
			}
			self.change(func(state *sidecarAgentState) {
				state.skillLibrary.canSet, state.skillLibrary.on.saved = answer.canSet, answer.on.saved
			})
		})
	})
}

// Sets whether the agent's session may use the skill library, for that session alone. It
// shows at once, and goes back when it was not saved.
func (self *SidecarAgentViewController) SetSkillLibraryOn(on bool) {
	self.do(func() {
		library := self.current().skillLibrary
		if !library.canSet || library.on.on() == on {
			return
		}
		set := &on
		self.change(func(state *sidecarAgentState) {
			state.skillLibrary.on.set, state.skillLibrary.errorId, state.skillLibrary.errorText = set, "", ""
		})
		sidecarViewSend(self.sidecarView, &self.librarySets, func(ctx context.Context) (bool, error) {
			return true, self.source.setSessionLibraryOn(ctx, library.runId, on)
		}, func(_ bool, err error) {
			if self.current().skillLibrary.runId != library.runId {
				// another session of the agent's is shown by now
				return
			}
			self.change(func(state *sidecarAgentState) {
				held := &state.skillLibrary
				if err == nil {
					held.on.saved, held.errorId, held.errorText = on, "", ""
				} else {
					held.errorId, held.errorText = sidecarSkillLibraryErrorOf(err)
				}
				if held.on.set == set {
					held.on.set = nil
				}
			})
			// a read that is out may be of before
			self.readSkillLibrary()
		})
	})
}
