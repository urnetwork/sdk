//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_session_thread_redacted_core.go -- how many values the person's list redacts, from this process's core or the
// daemon that owns it, and the list's own marker in what a link brought before (sidecar_session_thread_redacted.go).

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// See sidecarThreadRedactions. A daemon tells nobody of it, so its count is asked for with a page of the run.
func (self *sidecarHarnessThreadSource) awaitRedacted(ctx context.Context, runId string, count int) (int, error) {
	core, remote := self.backends()
	if core != nil {
		return core.AwaitRedacted(ctx, count)
	}
	if remote == nil {
		return 0, errSidecarThreadUnavailable
	}
	args, err := sidecarThreadPageArgsOf(&sidecarThreadRecordRequest{runId: runId, nodeCount: 1, localOnly: true})
	if err != nil {
		return 0, err
	}
	for {
		page, err := self.daemon.page(ctx, remote, args)
		if err != nil {
			return 0, err
		}
		if page.RedactedCount != count {
			return page.RedactedCount, nil
		}
		if err := sidecarViewWait(ctx, sidecarThreadRedactedInterval); err != nil {
			return 0, err
		}
	}
}

// See sidecarThreadRedactions.
func (self *sidecarLinkThreadSource) awaitRedacted(ctx context.Context, runId string, count int) (int, error) {
	if source, ok := self.record.(sidecarThreadRedactions); ok {
		return source.awaitRedacted(ctx, runId, count)
	}
	<-ctx.Done()
	return 0, ctx.Err()
}

// See sidecarThreadRedactedSource: the log of the link that the thread has, or had last.
func (self *sidecarLinkThreadSource) redact() {
	log := func() *sidecar.HarnessLinkLog {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.log
	}()
	if log != nil {
		log.Redact(self.shown)
	}
}

// An event of a link as the person's screens show it, nil for one that can't be checked.
func (self *Sidecar) shownHarnessEvent(event *sidecar.HarnessEvent) *sidecar.HarnessEvent {
	encoded, err := event.Json()
	if err != nil {
		return nil
	}
	text, err := self.Redactions().Display(string(encoded))
	if err != nil {
		return nil
	}
	if text == string(encoded) {
		return event
	}
	shown := &sidecar.HarnessEvent{}
	if json.Unmarshal([]byte(text), shown) != nil {
		return nil
	}
	return shown
}
