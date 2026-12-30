//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_redacted.go -- what a thread shows of a run once its person redacted a value, on this device or
// another (DESIGN-COMPUTE.md 37.11, DESIGN-UI.md T39). All that was shown before may hold the value, so the thread lets go of
// it and reads it again: the run's record and the events that the agent's Sidecar keeps have the value's marker from then on,
// and an app draws the rows and texts that come in place of the others. It hears of a redaction in two ways:
//
//	events   an agent's Sidecar tells its views, after what it keeps was masked. One on another device tells nothing of
//	         it: this device's list masks what comes from there, and the log of the link to it
//	         (sidecar_harness_thread_link.go)
//	source   the source counts the redactions that this device's list took, which is what a run without an agent here has,
//	         one whose agent ended, and a thread that was hidden meanwhile

import (
	"context"
	"slices"
	"time"
)

// How long a thread waits to ask again whether a value was redacted, where that failed or nothing tells it.
const sidecarThreadRedactedInterval = 5 * time.Second

// Before the source has said how many redactions there were.
const sidecarThreadRedactedUnknown = -1

// What a thread's source has too where it knows of the person's redactions.
type sidecarThreadRedactions interface {
	// Waits until the list has taken another number of redactions than count, and answers how many. runId is of the run shown.
	awaitRedacted(ctx context.Context, runId string, count int) (now int, err error)
}

// A source that keeps what it was told, which it lets go of the redacted values in.
type sidecarThreadRedactedSource interface {
	redact()
}

// The number of the last event that says that a value was redacted, 0 for none.
func (self *sidecarThreadEvents) redactedSeq() uint64 {
	for _, event := range slices.Backward(self.events) {
		if event.Type == sidecarThreadEventRedaction {
			return event.Seq
		}
	}
	return 0
}

// Whether events tell of a redaction after which the thread was not read yet. It is told of once.
func (self *SidecarSessionThreadViewController) isRedactedBy(events *sidecarThreadEvents) bool {
	seq := events.redactedSeq()
	if seq == 0 || seq == self.redactedSeq {
		return false
	}
	self.redactedSeq = seq
	return true
}

// Follows the redactions of the source while the thread is shown. On the view's goroutine.
func (self *SidecarSessionThreadViewController) followRedactions() {
	source, ok := self.source.(sidecarThreadRedactions)
	if !ok {
		return
	}
	runId, count, wait := self.current().runId, self.redactedCount, time.Duration(0)
	if self.redactedFailed {
		wait = sidecarThreadRedactedInterval
	}
	sidecarViewAsk(self.sidecarView, &self.redacts, func(ctx context.Context) (int, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return 0, err
		}
		return source.awaitRedacted(ctx, runId, count)
	}, func(now int, err error) {
		if self.redactedFailed = err != nil; err == nil {
			// what was read before the first count is known may be from before a redaction too
			isNew := count != sidecarThreadRedactedUnknown || self.began
			self.redactedCount = now
			if isNew {
				self.redacted()
			}
		}
		self.followRedactions()
	})
}

// Lets go of all that was shown and reads it again.
func (self *SidecarSessionThreadViewController) redacted() {
	if source, ok := self.source.(sidecarThreadRedactedSource); ok {
		source.redact()
	}
	self.live.forgetCalls()
	output := self.current().output
	self.missed = true
	self.open()
	if output != nil {
		self.readOutput(output.Key, output.Offset)
	}
}
