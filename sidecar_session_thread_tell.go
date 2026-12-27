//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_tell.go -- what the person tells the agent of a thread that OpenHarnessThreadViewController
// opened, for a screen: each call returns at once, and Snapshot.Told says what became of it. By the thread's own link and
// no other, so that nothing reaches an agent whose thread is not the one on the screen.
//
// Snapshot.Can says which calls there are. A thread of this device's own agent refuses them all: its run's controller
// takes those.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// How Say's text reaches the agent.
const (
	// as the person's next message
	SidecarThreadSayPrompt = "prompt"
	// for the agent to read after what it does now
	SidecarThreadSaySteer = "steer"
	// for once the agent has no more work
	SidecarThreadSayFollowUp = "follow_up"
)

// What of SidecarThreadTold failed.
const (
	SidecarThreadToldSay    = "say"
	SidecarThreadToldStop   = "stop"
	SidecarThreadToldAnswer = "answer"
)

// Why it did.
const (
	// it was not sent, or not to this agent: nothing of it arrived
	SidecarThreadTellNotSent = "not_sent"
	// it was sent and no answer came that says it arrived. The thread shows it if it did, so nothing sends it again by itself
	SidecarThreadTellUnsure = "unsure"
)

// What became of what the person told the agent. Immutable.
type SidecarThreadTold struct {
	// a text is on its way: another one waits until it is there
	Sending bool `json:"sending"`
	// how many texts arrived. The composer clears when it rises, if it still holds exactly what was sent
	SentCount int64 `json:"sent_count"`
	// the end of the turn was asked for, and is not known to have arrived
	Stopping bool `json:"stopping"`
	// the dialog whose answer is on its way, "" for none
	AnsweringId string `json:"answering_id"`
	// the last of them that failed, a SidecarThreadTold* value, "" for none and once the same is tried again; why, a
	// SidecarThreadTell* value; and the dialog, for an answer
	Failed    string `json:"failed"`
	FailedId  string `json:"failed_id"`
	RequestId string `json:"request_id"`
}

type sidecarThreadTeller interface {
	tell(mode string, text string) error
	respond(response *sidecar.HarnessUiResponse) error
}

// Sends text, a SidecarThreadSay* value saying how. The composer keeps it until Told.SentCount rises.
func (self *SidecarSessionThreadViewController) Say(how string, text string) {
	self.do(func() {
		can := self.current().can()
		isOffered := how == SidecarThreadSayPrompt && can.Prompt || slices.Contains([]string{SidecarThreadSaySteer, SidecarThreadSayFollowUp}, how) && can.Steer
		if self.current().told.Sending || strings.TrimSpace(text) == "" {
			return
		}
		mode := map[string]string{
			SidecarThreadSayPrompt: sidecar.HarnessRpcPrompt, SidecarThreadSaySteer: sidecar.HarnessRpcSteer,
			SidecarThreadSayFollowUp: sidecar.HarnessRpcFollowUp,
		}[how]
		self.told(SidecarThreadToldSay, "", isOffered, func(told *SidecarThreadTold, isSent bool) {
			told.Sending = !isSent
		}, func(teller sidecarThreadTeller) error {
			return teller.tell(mode, text)
		}, func(told *SidecarThreadTold) {
			told.SentCount += 1
		})
	})
}

// Ends the agent's turn.
func (self *SidecarSessionThreadViewController) StopTurn() {
	self.do(func() {
		if self.current().told.Stopping {
			return
		}
		self.told(SidecarThreadToldStop, "", self.current().can().Stop, func(told *SidecarThreadTold, isSent bool) {
			told.Stopping = !isSent
		}, func(teller sidecarThreadTeller) error {
			return teller.tell(sidecar.HarnessRpcAbort, "")
		}, nil)
	})
}

// Answers a dialog in Snapshot.Waiting, by its id, with one of value, confirmed and cancelled, as SidecarHarness.RespondUi
// takes them. An answer is sent once: a dialog whose answer failed stays as it is, for the agent's own device.
func (self *SidecarSessionThreadViewController) AnswerDialog(requestId string, responseJson string) {
	self.do(func() {
		if self.current().told.AnsweringId != "" {
			return
		}
		answer := &struct {
			Value     *string `json:"value,omitempty"`
			Confirmed *bool   `json:"confirmed,omitempty"`
			Cancelled bool    `json:"cancelled,omitempty"`
		}{}
		isAnswer := sidecarComputeDecode(responseJson, answer) == nil
		isWaiting := slices.ContainsFunc(self.current().facts.waiting, func(row *SidecarThreadRow) bool {
			return row.Request != nil && row.Request.RequestId == requestId
		})
		self.told(SidecarThreadToldAnswer, requestId, isAnswer && isWaiting && self.current().can().Answer, func(told *SidecarThreadTold, isSent bool) {
			told.AnsweringId = requestId
			if isSent {
				told.AnsweringId = ""
			}
		}, func(teller sidecarThreadTeller) error {
			return teller.respond(&sidecar.HarnessUiResponse{
				Id: requestId, Value: answer.Value, Confirmed: answer.Confirmed, Cancelled: answer.Cancelled,
			})
		}, nil)
	})
}

// Sends one thing for what, and keeps in the state what became of it. mark sets that it is on its way, or no more.
func (self *SidecarSessionThreadViewController) told(
	what string,
	requestId string,
	isOffered bool,
	mark func(told *SidecarThreadTold, isSent bool),
	send func(teller sidecarThreadTeller) error,
	arrived func(told *SidecarThreadTold),
) {
	change := func(change func(told *SidecarThreadTold)) {
		self.change(func(state *sidecarThreadState) { change(&state.told) })
	}
	teller, isLinked := self.source.(sidecarThreadTeller)
	if !isOffered || !isLinked {
		change(func(told *SidecarThreadTold) {
			told.Failed, told.FailedId, told.RequestId = what, SidecarThreadTellNotSent, requestId
		})
		return
	}
	change(func(told *SidecarThreadTold) {
		mark(told, false)
		if told.Failed == what {
			told.Failed, told.FailedId, told.RequestId = "", "", ""
		}
	})
	// a stop never waits for a text before it
	sends := &self.says
	if what == SidecarThreadToldStop {
		sends = &self.stops
	}
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, send(teller)
	}, func(_ struct{}, err error) {
		change(func(told *SidecarThreadTold) {
			mark(told, true)
			switch {
			case err == nil && arrived != nil:
				arrived(told)
			case err != nil:
				told.Failed, told.FailedId, told.RequestId = what, sidecarThreadTellFailedId(err), requestId
			}
		})
	})
}

// This device's own refusals come before anything is sent. Whatever the call to the other device ended with can follow a
// text that arrived.
func sidecarThreadTellFailedId(err error) string {
	for _, is := range []error{errSidecarThreadLinkLost, errSidecarHarnessAgent, errSidecarHarnessRequest, errSidecarViewLeft} {
		if errors.Is(err, is) {
			return SidecarThreadTellNotSent
		}
	}
	return SidecarThreadTellUnsure
}
