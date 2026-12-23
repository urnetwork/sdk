//go:build !ios_extension && !js

package sdk

// sidecar_run_deadline_source.go -- the run card's reads and the person's changes, over the harness the bot opened on
// this Sidecar, and the core's card as the screen has it.

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunDeadlineSource.
type sidecarRunDeadlineHarnessSource struct {
	owner *Sidecar

	stateLock sync.Mutex
	// of the devices that ran something for the run, read when another one does
	deviceNames map[string]string
}

func newSidecarRunDeadlineSource(owner *Sidecar) sidecarRunDeadlineSource {
	return &sidecarRunDeadlineHarnessSource{owner: owner}
}

// See sidecarRunDeadlineSource.
func (self *sidecarRunDeadlineHarnessSource) read(ctx context.Context, agentId string) (*SidecarRunCard, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	card, err := harness.runCardOf(&sidecar.HarnessDeadlineParams{Agent: agentId, Card: true})
	switch {
	case errors.Is(err, sidecar.ErrHarnessNotPrompted), errors.Is(err, errSidecarHarnessAgent):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return sidecarRunCardOf(card, self.namesOf(ctx, card.Hosts)), nil
}

func (self *sidecarRunDeadlineHarnessSource) namesOf(ctx context.Context, hosts []sidecar.HarnessHostSample) map[string]string {
	self.stateLock.Lock()
	names := self.deviceNames
	self.stateLock.Unlock()
	isKnown := func(host sidecar.HarnessHostSample) bool {
		_, ok := names[host.SidecarId.String()]
		return ok
	}
	if !slices.ContainsFunc(hosts, func(host sidecar.HarnessHostSample) bool { return !isKnown(host) }) {
		return names
	}
	names = sidecarDeviceNames(ctx, self.owner)
	for _, host := range hosts {
		if !isKnown(host) {
			// it has none, and is not asked for again
			names[host.SidecarId.String()] = ""
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deviceNames = names
	return names
}

// See sidecarRunDeadlineSource.
func (self *sidecarRunDeadlineHarnessSource) change(ctx context.Context, agentId string, change *sidecarRunChange) error {
	harness := self.owner.botHarness()
	if harness == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	run, err := sidecar.ParseId(change.runId)
	if err != nil {
		return errSidecarRunChanged
	}
	params := &sidecar.HarnessDeadlineParams{Agent: agentId, Run: run}
	revision := uint64(change.revision)
	switch {
	case change.review:
		params.Card, params.ReviewRevision = true, revision
	case change.move != nil:
		params.Card = true
		params.Move = &sidecar.HarnessPlanMove{
			Revision:     revision,
			WorkRevision: uint64(change.move.workRevision),
			Step:         change.move.stepId,
			Before:       change.move.beforeStepId,
			MoveBack:     change.move.back,
		}
	default:
		params.Change = &sidecar.HarnessDeadlineChange{
			Revision: revision,
			Extend:   time.Duration(change.extendMinutes) * time.Minute,
			Remove:   change.noDue,
			Stop:     change.stop,
		}
		if 0 < change.dueMillis {
			params.Change.Due = time.UnixMilli(change.dueMillis).UTC()
		}
	}
	if params.Card {
		_, err = harness.runCardOf(params)
	} else {
		_, err = harness.deadlineAction(params)
	}
	if err == nil || sidecarIsOffline(err) {
		return err
	}
	// the core says no in words alone: what the card is now says whether that was for its age
	card, cardErr := harness.runCardOf(&sidecar.HarnessDeadlineParams{Agent: agentId, Card: true})
	if cardErr == nil && (card.Clock.Run != run || card.Clock.Revision != revision) {
		return errSidecarRunChanged
	}
	return err
}

// See sidecarRunDeadlineSource. The card follows its deadline, its plan and its run, not what the agent says.
func (self *sidecarRunDeadlineHarnessSource) watch(agentId string, changed func()) Sub {
	harness := self.owner.botHarness()
	if harness == nil {
		return newSub(func() {})
	}
	return harness.watchEvents(agentId, false, func(event *sidecar.HarnessEvent) {
		switch event.Type {
		case sidecar.HarnessEventDeadline, sidecar.HarnessEventFirstPass, sidecar.HarnessEventWorkUpdate,
			sidecar.HarnessEventAgentStart, sidecar.HarnessEventAgentSettled:
			changed()
		}
	}, changed)
}

var sidecarRunPhases = map[string]string{
	"first pass": SidecarRunFirstPass,
	"later":      SidecarRunLater,
	"finalize":   SidecarRunFinalize,
	"wrap-up":    SidecarRunWrapUp,
	"Overdue":    SidecarRunOverdue,
	"stop":       SidecarRunStopped,
}

var sidecarRunDueSources = map[string]string{
	sidecar.HarnessDeadlinePerson:   SidecarRunDuePerson,
	sidecar.HarnessDeadlineProgram:  SidecarRunDueProgram,
	sidecar.HarnessDeadlineParent:   SidecarRunDueParent,
	sidecar.HarnessDeadlineSpec:     SidecarRunDueSpec,
	sidecar.HarnessDeadlineProposal: SidecarRunDueProposal,
	sidecar.HarnessDeadlineDefault:  SidecarRunDueDefault,
	sidecar.HarnessDeadlineNone:     SidecarRunDueNone,
}

var sidecarRunResultKinds = map[string]string{
	"delivered":       SidecarRunResultFirstPass,
	"kept":            SidecarRunResultLater,
	"tried, not kept": SidecarRunResultNotKept,
}

func sidecarRunMillis(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

// The core's card as the screen has it, its hosts by names.
func sidecarRunCardOf(card *sidecar.HarnessRunCard, names map[string]string) *SidecarRunCard {
	clock := &card.Clock
	shown := &SidecarRunCard{
		RunId:             clock.Run.String(),
		Revision:          int64(clock.Revision),
		WorkRevision:      int64(card.WorkRevision),
		AtMillis:          sidecarRunMillis(card.At),
		Phase:             sidecarRunPhases[clock.Phase],
		DueMillis:         sidecarRunMillis(clock.Due),
		DueFrom:           sidecarRunDueSources[clock.Source],
		ReadyMillis:       sidecarRunMillis(clock.FirstReady),
		RemainingMinutes:  clock.RemainingMinutes,
		BehindMinutes:     clock.BehindMinutes,
		FirstCount:        clock.FirstCount,
		FirstCheckedCount: clock.FirstChecked,
		LaterCount:        clock.LaterCount,
		LaterKeptCount:    clock.LaterKept,
		SkeletonWorking:   card.Fit.SkeletonWorking,
		Reviewed:          card.Reviewed,
		Movable:           NewSidecarRunStepList(),
		Cuts:              NewSidecarRunCutList(),
		Results:           NewSidecarRunResultList(),
		Hosts:             NewSidecarRunHostList(),
		CpuPercent:        -1,
	}
	if shown.Phase == SidecarRunOverdue && !clock.Due.IsZero() && clock.Due.Before(card.At) {
		shown.OverdueMinutes = int((card.At.Sub(clock.Due) + time.Minute - 1) / time.Minute)
	}
	shown.CanChangeDue = shown.Phase != SidecarRunStopped
	shown.CanStop = shown.CanChangeDue
	shown.CanExtend = shown.CanChangeDue && shown.DueMillis != 0
	shown.CanReview = shown.ReadyMillis != 0 && !shown.Reviewed

	// as the core takes a move (movePlan)
	movable := map[string]bool{}
	if shown.ReadyMillis == 0 && 0 < shown.WorkRevision && shown.Phase != SidecarRunStopped && shown.Phase != SidecarRunOverdue && shown.Phase != SidecarRunWrapUp {
		for _, step := range card.Steps {
			if step.Later && step.State == sidecar.AgentWorkTodo && step.Id != "" {
				shown.Movable.Add(&SidecarRunStep{StepId: step.Id, Title: sidecarAskedLine(step.Title), Minutes: step.Estimate})
				movable[step.Id] = true
			}
		}
	}
	titles := map[string]string{}
	for _, step := range card.Steps {
		titles[step.Id] = step.Title
	}
	for _, cut := range card.Fit.Cuts {
		title := titles[cut.Step]
		if title == "" {
			title = cut.Step
		}
		shown.Cuts.Add(&SidecarRunCut{
			StepId:      cut.Step,
			Title:       sidecarAskedLine(title),
			Why:         sidecarAskedLine(cut.Why),
			CanMoveBack: movable[cut.Step],
		})
	}
	for _, result := range card.Results {
		if kind := sidecarRunResultKinds[result.Stage]; kind != "" {
			shown.Results.Add(&SidecarRunResult{
				Kind:     kind,
				AtMillis: sidecarRunMillis(result.At),
				Checks:   sidecarSessionLine(result.Checks),
				Detail:   sidecarRunText(result.Detail),
				Review:   sidecarRunText(result.Review),
			})
		}
	}
	busy, cores := 0.0, 0.0
	for i := range card.Hosts {
		host, hostCores, ok := sidecarRunHostOf(&card.Hosts[i])
		if !ok {
			continue
		}
		host.Name = names[host.DeviceId]
		busy += card.Hosts[i].Load * hostCores
		cores += hostCores
		shown.Hosts.Add(host)
	}
	if 0 < cores {
		shown.CpuPercent = int(math.Round(100 * busy / cores))
	}
	shown.Intent = sidecarRunIntentOf(card)
	return shown
}

// One device's sample, and its cores with what a second thread of one adds; false for one that cannot be.
func sidecarRunHostOf(sample *sidecar.HarnessHostSample) (*SidecarRunHost, float64, bool) {
	if sample.Physical <= 0 || sample.Logical < sample.Physical || !(0 <= sample.Load && sample.Load <= 1) ||
		sample.Total <= 0 || sample.Available < 0 || sample.Total < sample.Available {
		return nil, 0, false
	}
	host := &SidecarRunHost{
		DeviceId:        sample.SidecarId.String(),
		CpuPercent:      int(math.Round(100 * sample.Load)),
		MemoryUsedBytes: sample.Total - sample.Available,
		MemoryBytes:     sample.Total,
	}
	fullest := -1.0
	for _, volume := range sample.Volumes {
		if volume.Total <= 0 || volume.Free < 0 || volume.Total < volume.Free {
			continue
		}
		if share := float64(volume.Total-volume.Free) / float64(volume.Total); fullest < share {
			fullest = share
			host.DiskUsedBytes, host.DiskBytes = volume.Total-volume.Free, volume.Total
		}
	}
	return host, float64(sample.Physical) + 0.25*float64(sample.Logical-sample.Physical), true
}

// What the agent understood; nil when it said nothing, or what it said cannot be shown as it means it.
func sidecarRunIntentOf(card *sidecar.HarnessRunCard) *SidecarRunIntent {
	intent := &SidecarRunIntent{
		Goal:             sidecarAskedText(card.Goal),
		Ask:              sidecarAskedText(card.Ask),
		Done:             sidecarAskedText(card.Done),
		Asks:             NewSidecarRunAskList(),
		FirstPass:        NewStringList(),
		FirstPassMinutes: card.Estimate,
		Later:            NewSidecarRunFurtherList(),
		Also:             NewSidecarRunFurtherList(),
		Unclear:          NewSidecarRunUnclearList(),
	}
	if card.WorkRevision == 0 || intent.Goal == "" || card.Estimate < 0 {
		return nil
	}
	for _, ask := range card.Asks {
		intent.Asks.Add(&SidecarRunAsk{Text: sidecarAskedText(ask.Text), Answered: sidecarAskedText(ask.Answered)})
	}
	for _, step := range card.FirstPass {
		intent.FirstPass.Add(sidecarAskedText(step))
	}
	further := func(list *SidecarRunFurtherList, text string, why string, kind string) bool {
		text = sidecarAskedText(text)
		if text == "" || kind != SidecarRunFurtherDo && kind != SidecarRunFurtherOffer {
			return false
		}
		list.Add(&SidecarRunFurther{Text: text, Why: sidecarAskedText(why), Kind: kind})
		return true
	}
	for _, later := range card.Later {
		if !further(intent.Later, later.Text, later.Why, later.Kind) {
			return nil
		}
	}
	for _, also := range card.Also {
		if !further(intent.Also, also.Text, "", also.Kind) {
			return nil
		}
	}
	for _, issue := range card.Unclear {
		unclear := &SidecarRunUnclear{Text: sidecarAskedText(issue.Text), Takes: sidecarAskedText(issue.Default), Question: sidecarAskedText(issue.Question)}
		if unclear.Text == "" || (unclear.Takes == "") == (unclear.Question == "") {
			return nil
		}
		intent.Unclear.Add(unclear)
	}
	return intent
}

func sidecarRunText(text string) string {
	return strings.TrimSpace(sidecarShownText(text))
}
