//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_acts.go -- what the person does to one thing inside a run that goes on (sidecar DESIGN-COMPUTE.md §7.10; DESIGN-UI.md
// T25): stop one job of it, and take back a message of theirs that the agent has not been given. The bot's own session has the two
// calls in its run's controller (SidecarBotRunViewController), a session elsewhere in its thread's (SidecarSessionThreadViewController),
// as every other call of theirs. Both say here what became of them.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The two acts (SidecarRunActs.Failed). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarRunActStopJob  = "stop_job"
	SidecarRunActTakeBack = "take_back"
)

// Why one did nothing (SidecarRunActs.FailedId).
const (
	// the agent was given the message before: it is in the session and stays there
	SidecarRunActTaken = "taken"
	// the device that has the session is from before these acts
	SidecarRunActOlder = "older"
	// this job is no more, or was never one that a person can stop, or the message isn't the person's
	SidecarRunActRefused = "refused"
	// it was not sent: nothing changed
	SidecarRunActNotSent = "not_sent"
	// it was sent and no answer came. The session shows what became of it
	SidecarRunActUnsure = "unsure"
)

// How a message waits (SidecarQueuedMessage.How): SidecarThreadSaySteer or SidecarThreadSayFollowUp.

// A message that the agent has not been given. Never logged.
type SidecarQueuedMessage struct {
	Id string `json:"id"`
	// a SidecarThreadSay* value: steer, for its next step, or follow_up, for once it has no other work
	How  string `json:"how"`
	Text string `json:"text"`
	// the person wrote it and nobody else, so TakeBack is offered
	CanTakeBack bool `json:"can_take_back"`
}

type SidecarQueuedMessageList struct {
	exportedList[*SidecarQueuedMessage]
}

func NewSidecarQueuedMessageList() *SidecarQueuedMessageList {
	return &SidecarQueuedMessageList{
		exportedList: *newExportedList[*SidecarQueuedMessage](),
	}
}

// What became of the acts. Immutable.
type SidecarRunActs struct {
	// the jobs the person told to stop: each one's row says when it has. A job whose row has ended is of no interest here
	StoppingJobIds *StringList `json:"stopping_job_ids"`
	// the messages on their way back
	TakingBackIds *StringList `json:"taking_back_ids"`
	// how many came back, and the text of the last. The bot's own composer has it already (SidecarBotRunSnapshot.DraftVersion). Beside a
	// session elsewhere the app's composer takes SidecarReturnedDraft(ReturnedText, what it holds) once each time that this rises
	ReturnedCount int64  `json:"returned_count"`
	ReturnedText  string `json:"returned_text"`
	// the last act that did nothing, a SidecarRunAct* value, "" for none and once another is tried; why, one of those below it; and the job
	// or the message
	Failed   string `json:"failed"`
	FailedId string `json:"failed_id"`
	OfId     string `json:"of_id"`
}

// Whether the person told this job to stop.
func (self *SidecarRunActs) IsStopping(jobId string) bool {
	return jobId != "" && slices.Contains(self.StoppingJobIds.getAll(), jobId)
}

// Whether this message is on its way back.
func (self *SidecarRunActs) IsTakingBack(messageId string) bool {
	return messageId != "" && slices.Contains(self.TakingBackIds.getAll(), messageId)
}

// The composer's text with a message that came back: the message first, since it was written first, and what the person wrote since below it.
func SidecarReturnedDraft(returned string, draft string) string {
	if strings.TrimSpace(draft) == "" {
		return returned
	}
	if strings.TrimSpace(returned) == "" {
		return draft
	}
	return returned + "\n\n" + draft
}

// The same in a view's state. A change makes other slices.
type sidecarRunActsState struct {
	stopping      []string
	takingBack    []string
	returnedCount int64
	returnedText  string
	failed        string
	failedId      string
	ofId          string
}

func (self *sidecarRunActsState) snapshot() *SidecarRunActs {
	acts := &SidecarRunActs{
		StoppingJobIds: NewStringList(), TakingBackIds: NewStringList(),
		ReturnedCount: self.returnedCount, ReturnedText: self.returnedText,
		Failed: self.failed, FailedId: self.failedId, OfId: self.ofId,
	}
	acts.StoppingJobIds.addAll(self.stopping...)
	acts.TakingBackIds.addAll(self.takingBack...)
	return acts
}

// Another session is shown: its jobs and messages have no part in the last one's.
func (self *sidecarRunActsState) leave() {
	self.stopping, self.takingBack = nil, nil
	self.fail("", "", "")
}

func (self *sidecarRunActsState) busy(act string) *[]string {
	if act == SidecarRunActStopJob {
		return &self.stopping
	}
	return &self.takingBack
}

func (self *sidecarRunActsState) fail(act string, ofId string, failedId string) {
	self.failed, self.failedId, self.ofId = act, failedId, ofId
}

// Where the acts are done. The answer is the core's (sidecar.HarnessRunActReply).
type sidecarRunActor interface {
	runAct(ctx context.Context, agentId string, act string, ofId string) (*sidecar.HarnessRunActReply, error)
}

// Does act on ofId for view. returned has the text of a message that came back, on the view's goroutine; whether the view keeps it is its own.
func sidecarRunAct[S any](
	view *sidecarView[S],
	sends *sidecarViewSends,
	actsOf func(state *S) *sidecarRunActsState,
	actor sidecarRunActor,
	agentId string,
	act string,
	ofId string,
	returned func(text string),
) {
	if ofId == "" || slices.Contains(*actsOf(view.current()).busy(act), ofId) {
		return
	}
	change := func(change func(acts *sidecarRunActsState)) {
		view.change(func(state *S) { change(actsOf(state)) })
	}
	if actor == nil || agentId == "" {
		change(func(acts *sidecarRunActsState) { acts.fail(act, ofId, SidecarRunActNotSent) })
		return
	}
	change(func(acts *sidecarRunActsState) {
		busy := acts.busy(act)
		*busy = append(slices.Clone(*busy), ofId)
		acts.fail("", "", "")
	})
	sidecarViewSend(view, sends, func(ctx context.Context) (*sidecar.HarnessRunActReply, error) {
		return actor.runAct(ctx, agentId, act, ofId)
	}, func(reply *sidecar.HarnessRunActReply, err error) {
		isReturned := err == nil && act == SidecarRunActTakeBack && reply.State == sidecar.HarnessRunActReturned
		change(func(acts *sidecarRunActsState) {
			isStopping := err == nil && act == SidecarRunActStopJob
			if !isStopping {
				busy := acts.busy(act)
				*busy = slices.DeleteFunc(slices.Clone(*busy), func(id string) bool { return id == ofId })
			}
			switch {
			case err != nil:
				acts.fail(act, ofId, sidecarRunActFailedId(err))
			case isReturned:
				acts.returnedCount += 1
				acts.returnedText = reply.Text
			case act == SidecarRunActTakeBack:
				acts.fail(act, ofId, SidecarRunActTaken)
			}
		})
		if isReturned && returned != nil {
			returned(reply.Text)
		}
	})
}

// This device's own refusals come before anything is sent, and the core's say that nothing changed.
func sidecarRunActFailedId(err error) string {
	var refusal *sidecarControlError
	is := func(errs ...error) bool {
		return slices.ContainsFunc(errs, func(is error) bool {
			return errors.Is(err, is) || errors.As(err, &refusal) && refusal.Message == is.Error()
		})
	}
	switch {
	case is(sidecar.ErrHarnessRunActOutdated):
		return SidecarRunActOlder
	case is(errSidecarHarnessAgent, errSidecarHarnessRequest, errSidecarViewLeft, errSidecarThreadLinkLost), sidecarIsOffline(err):
		return SidecarRunActNotSent
	case errors.As(err, &refusal), is(sidecar.ErrHarnessRunActRefused, sidecar.ErrHarnessAgentUnknown, sidecar.ErrHarnessRpcRefused):
		return SidecarRunActRefused
	}
	return SidecarRunActUnsure
}

// A row of the core's event (sidecar.HarnessQueuedMessage).
type sidecarThreadQueued = sidecar.HarnessQueuedMessage

// The messages that wait, as they are shown. How is a SidecarThreadSay* value already.
func sidecarThreadQueuedOf(rows []*sidecarThreadQueued) []*SidecarQueuedMessage {
	queued := []*SidecarQueuedMessage{}
	for _, row := range rows {
		if row == nil || row.Id == "" {
			continue
		}
		how := SidecarThreadSayFollowUp
		if row.How == sidecar.HarnessQueuedSteer {
			how = SidecarThreadSaySteer
		}
		queued = append(queued, &SidecarQueuedMessage{Id: row.Id, How: how, Text: sidecarShownText(row.Text), CanTakeBack: row.Mine})
	}
	return queued
}

// Stops a job of the session shown, by the JobId of its row in the thread, and lets the agent go on with the rest.
func (self *SidecarBotRunViewController) StopJob(jobId string) {
	self.do(func() { self.runAct(SidecarRunActStopJob, jobId, nil) })
}

// Takes a message back that the agent of the session shown has not been given, by its id in the thread's Queued. Its text is put into the
// composer, above what is written there, and DraftVersion rises. One that the agent was given meanwhile stays: Acts.FailedId is taken.
func (self *SidecarBotRunViewController) TakeBack(messageId string) {
	self.do(func() {
		self.runAct(SidecarRunActTakeBack, messageId, func(text string) {
			// into the composer that is there now, whatever session it shows: nothing else has the text
			draft := SidecarReturnedDraft(text, self.heldDraft())
			self.holdDraft(draft)
			self.change(func(state *sidecarBotRunState) {
				state.draftVersion += 1
				self.meanDraft(state, draft)
			})
		})
	})
}

func (self *SidecarBotRunViewController) runAct(act string, ofId string, returned func(text string)) {
	actor, _ := self.source.(sidecarRunActor)
	sidecarRunAct(self.sidecarView, &self.acts, func(state *sidecarBotRunState) *sidecarRunActsState { return &state.acts },
		actor, self.current().agentId, act, ofId, returned)
}

// See SidecarBotRunViewController.StopJob. For a session elsewhere, and where Can.StopJob says so.
func (self *SidecarSessionThreadViewController) StopJob(jobId string) {
	self.do(func() { self.runAct(SidecarRunActStopJob, jobId, self.current().can().StopJob) })
}

// See SidecarBotRunViewController.TakeBack. The text is in Acts: this controller has no composer.
func (self *SidecarSessionThreadViewController) TakeBack(messageId string) {
	self.do(func() { self.runAct(SidecarRunActTakeBack, messageId, self.current().can().TakeBack) })
}

func (self *SidecarSessionThreadViewController) runAct(act string, ofId string, isOffered bool) {
	actor, _ := self.source.(sidecarRunActor)
	if !isOffered {
		actor = nil
	}
	sidecarRunAct(self.sidecarView, &self.acts, func(state *sidecarThreadState) *sidecarRunActsState { return &state.acts },
		actor, self.agentId, act, ofId, nil)
}
