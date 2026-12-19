//go:build !ios_extension && !js && !sidecar_http

// A D1 opening follows the same validated review as T35. It retains only
// the counts, warning state and a private cursor, never the person's text.
package sdk

import (
	"context"
	"encoding/json"
)

// A missing or incomplete review must not present an empty indicator.
func networkMenuThreadCounts(raw string) networkMenuThreads {
	cursor := sidecarThreadCursor(raw)
	var totals struct {
		Questions int
		Work      int
		Problems  int
		Amber     bool
	}
	if cursor == "" || json.Unmarshal([]byte(raw), &totals) != nil {
		return networkMenuThreads{state: NetworkMenuThreadsUnavailable}
	}
	return networkMenuThreads{state: NetworkMenuThreadsReady, questions: totals.Questions, work: totals.Work,
		problems: totals.Problems, amber: totals.Amber, cursor: cursor}
}

// Listen only during this opening. The SDK sends the first read as well
// as later revisions, avoiding an older initial read racing a change.
func (self *Sidecar) followNetworkMenuThreads(ctx context.Context, publish func(networkMenuThreads)) {
	threads := self.Threads()
	if threads == nil {
		publish(networkMenuThreads{state: NetworkMenuThreadsUnavailable})
		return
	}
	sub := threads.AddListener(networkMenuThreadListener(func(raw string) {
		if ctx.Err() == nil {
			publish(networkMenuThreadCounts(raw))
		}
	}))
	defer sub.Close()
	<-ctx.Done()
}

// A private read callback with no approval, write or acknowledgement method.
type networkMenuThreadListener func(string)

// Deliver the verified review or clear stale counts after a failed read.
func (self networkMenuThreadListener) OnChange(raw string) { self(raw) }
