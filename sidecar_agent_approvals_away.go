//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_approvals_away.go -- "Stop asking in this session" on the card of an agent's request, for a page that has
// the request and not its run: ur.io (owner decision 1310). The run is on another device, or in an enclave. A run's own
// thread offers the same in the apps (sidecar_session_thread_away.go).

import (
	"cmp"
	"context"
	"errors"
	"slices"
)

// A source that can tell the run that asks to ask no more about the device that its request card names.
type sidecarAgentApprovalsStopsAsking interface {
	stopAskingAway(ctx context.Context, card *sidecarAgentApprovalCard) error
}

// The offline device that the card names, as it is shown; "" for none.
func (self *sidecarAgentApprovalCard) awayDevice() string {
	for _, note := range self.detail.Warnings.copied().getAll() {
		if note.Id != SidecarApprovalNoteActOffline {
			continue
		}
		for _, value := range note.Values.getAll() {
			if value.KindId == SidecarApprovalValueDevice {
				return value.Text
			}
		}
	}
	return ""
}

// See SidecarAgentApproval.StopAskingId.
func (self *SidecarAgentApprovalsViewController) stopAsking(entry *sidecarAgentApprovalEntry) string {
	card := entry.card
	if _, ok := self.source.(sidecarAgentApprovalsStopsAsking); !ok || !card.row.CanDecide || card.reviewRunId != "" || card.awayDevice() == "" {
		return ""
	}
	return cmp.Or(entry.stopAskingId, SidecarThreadStopAskingOffered)
}

// "Stop asking in this session", the person's own act, on the request of key as it was shown at version: its run asks no
// more about the offline device that the request names, and a standing approval counts again. It answers no request. How it
// goes is the request's StopAskingId, and nothing happens where that is "", asking or stopped.
func (self *SidecarAgentApprovalsViewController) StopAskingAway(key string, version int64) {
	self.do(func() {
		source, ok := self.source.(sidecarAgentApprovalsStopsAsking)
		i := self.askedIndexOf(key)
		if !ok || i < 0 {
			return
		}
		entry := self.current().entries[i]
		if entry.version != version || !slices.Contains([]string{SidecarThreadStopAskingOffered, SidecarThreadStopAskingFailed}, self.stopAsking(entry)) {
			return
		}
		card := entry.card
		// all that the run asks because of that device
		setAll := func(id string, errorId string) {
			keys := []string{}
			for _, entry := range self.current().entries {
				if entry.card.runId == card.runId && entry.card.awayDevice() == card.awayDevice() {
					keys = append(keys, entry.card.key())
				}
			}
			for _, key := range keys {
				self.set(key, func(entry *sidecarAgentApprovalEntry) { entry.stopAskingId, entry.stopAskingErrorId = id, errorId })
			}
		}
		setAll(SidecarThreadStopAskingAsking, "")
		sidecarViewSend(self.sidecarView, &self.stops, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, source.stopAskingAway(ctx, card)
		}, func(_ struct{}, err error) {
			if err != nil {
				errorId := ""
				var readError *sidecarReadError
				if errors.As(err, &readError) {
					errorId = readError.id
				}
				setAll(SidecarThreadStopAskingFailed, errorId)
				return
			}
			setAll(SidecarThreadStopAskingStopped, "")
			// what a standing approval lets go now waits no more
			if self.isStarted {
				self.reads.drop()
				self.reads.ask(false)
			}
		})
	})
}
