//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_end.go -- End agent on an agent's page (DESIGN-UI.md's T8; DESIGN-COMPUTE §20.5, owner decision 1423): the
// person ends an agent of theirs on the device it works on. Its key there is deleted, its runs that are at work stop, and it
// leaves the lists. It can't be undone: an agent that takes the name later is a new one. A session of another program, such as
// Claude Code, is that program's and goes on without the agent's name.
//
// The page asks the person first. No agent reaches this: it is a call of the app's own, and the daemon takes its method as
// the person's confirmed act alone.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// What came of End (SidecarAgentSnapshot.EndOutcome). NotHere is the error_id of SidecarAgents.End too. Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarAgentEndNone = ""
	// it has ended: EndStoppedCount and EndRetired say more
	SidecarAgentEndDone = "done"
	// nothing happened: it works on another device, or it ended before
	SidecarAgentEndNotHere = "not_here"
	SidecarAgentEndFailed  = "failed"
	// the answer was lost: whether it has ended is not known, and the page shows it if it did
	SidecarAgentEndUnsure = "unsure"
)

// The daemon may have ended the agent: its answer was lost.
var errSidecarAgentEndUnsure = errors.New("whether the agent has ended is not known")

type sidecarAgentEnding struct {
	running bool
	// a SidecarAgentEnd* value
	outcome      string
	stoppedCount int64
	retired      bool
}

func (self *sidecarAgentState) canEnd() bool {
	return self.here && !self.ending.running
}

// Ends the agent for good, once the person said yes to it. How it goes is the snapshot's Ending and EndOutcome. Nothing
// happens before the agent is read, while it ends, and once it has.
func (self *SidecarAgentViewController) End() {
	self.do(func() {
		now := self.current()
		if now.facts == nil || now.ending.running || !now.here && now.ending.outcome == SidecarAgentEndDone {
			return
		}
		if !now.here {
			// it ended while the person was asked, or was never one of this device's
			self.change(func(state *sidecarAgentState) { state.ending = sidecarAgentEnding{outcome: SidecarAgentEndNotHere} })
			return
		}
		self.change(func(state *sidecarAgentState) { state.ending = sidecarAgentEnding{running: true} })
		sidecarViewSend(self.sidecarView, &self.ends, func(ctx context.Context) (*sidecar.AgentEnd, error) {
			return self.source.end(ctx, self.name)
		}, self.ended)
	})
}

func (self *SidecarAgentViewController) ended(end *sidecar.AgentEnd, err error) {
	ending := sidecarAgentEnding{outcome: SidecarAgentEndFailed}
	switch {
	case err == nil && end != nil:
		ending = sidecarAgentEnding{outcome: SidecarAgentEndDone, stoppedCount: int64(end.Stopped), retired: end.Retired}
	case errors.Is(err, sidecar.ErrAgentNotHere):
		ending.outcome = SidecarAgentEndNotHere
	case errors.Is(err, errSidecarAgentEndUnsure):
		ending.outcome = SidecarAgentEndUnsure
	}
	self.change(func(state *sidecarAgentState) {
		state.ending = ending
		// the next read may show a new agent of the name, which can be ended too
		state.here = state.here && ending.outcome != SidecarAgentEndDone && ending.outcome != SidecarAgentEndNotHere
	})
	if self.isStarted {
		self.cards.ask(false)
		self.runReads.ask(false)
	}
}
