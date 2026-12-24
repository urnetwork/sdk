//go:build !ios_extension && !js && !sidecar_http

// A D1 opening follows the same validated review as T35. It retains only
// the counts, warning state and a private cursor, never the person's text.
package sdk

import (
	"context"
	"encoding/json"
	"sync"
	"time"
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
	readout := &networkMenuThreadReadout{publish: publish, now: networkMenuThreads{state: NetworkMenuThreadsLoading}}
	news := make(chan struct{}, 1)
	sub := threads.AddListener(networkMenuThreadListener(func(raw string) {
		if ctx.Err() == nil {
			readout.counts(networkMenuThreadCounts(raw))
			select {
			case news <- struct{}{}:
			default:
			}
		}
	}))
	defer sub.Close()
	defer self.watchNoDeliveryHeld(func(none bool) {
		if ctx.Err() == nil {
			readout.noneHeld(none)
		}
	}).Close()
	followNetworkMenuKept(ctx, (&sidecarKeptHarnessSource{owner: self}).count, news, readout.kept)
}

// The review's counts, the kept folders and the messages that wait of one opening, which come apart and are published
// together, in order.
type networkMenuThreadReadout struct {
	publish func(networkMenuThreads)

	stateLock sync.Mutex
	now       networkMenuThreads
}

func (self *networkMenuThreadReadout) counts(read networkMenuThreads) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	read.keptId, read.keptCount, read.noneHeld = self.now.keptId, self.now.keptCount, self.now.noneHeld
	self.now = read
	self.publish(read)
}

func (self *networkMenuThreadReadout) kept(kept sidecarLeftOpenKept) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.now.keptId, self.now.keptCount = kept.id, kept.count
	self.publish(self.now)
}

func (self *networkMenuThreadReadout) noneHeld(none bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.now.noneHeld = none
	self.publish(self.now)
}

// Reads how many folders are kept until ctx ends: at once, at news of the review, and in a while, as nothing tells of a
// folder that came or went. As in Left open's own page.
func followNetworkMenuKept(ctx context.Context, count func(ctx context.Context) (int, error), news <-chan struct{}, came func(kept sidecarLeftOpenKept)) {
	kept := sidecarLeftOpenKept{}
	for {
		keptCount, err := sidecarViewCall(ctx, count)
		if ctx.Err() != nil {
			return
		}
		kept = kept.after(keptCount, err)
		came(kept)
		wait, wakes := sidecarLeftOpenKeptPollInterval, news
		if kept.failed {
			// whatever news came: a second failure is told
			wait, wakes = sidecarLeftOpenKeptRetryInterval, nil
		}
		select {
		case <-ctx.Done():
			return
		case <-wakes:
		case <-time.After(wait):
		}
	}
}

// A private read callback with no approval, write or acknowledgement method.
type networkMenuThreadListener func(string)

// Deliver the verified review or clear stale counts after a failed read.
func (self networkMenuThreadListener) OnChange(raw string) { self(raw) }
