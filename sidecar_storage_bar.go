//go:build !ios_extension && !js

// The storage bar's private projection for one member and device. The storage
// reader must supply a coherent, authorized source and retire the feed on a
// selection change. The core owns source accounting and migration selection.
// A transfer can reach its byte target before verification and source release.
// No write queue, cache, credential or identifier enters the answer.
//
// Incomplete: nothing outside the tests reads the projection yet. The app's
// Storage().Bar() and AddBarListener (AN-24) wait for storage-sdk's Storage
// handle, and with it each backend's reader: in process the core's pending
// migration repos, storage status and the member's Owner role; remotely ur
// daemon's storage.status and storage.migrations (storage-daemon-migrate).
// Book().State's and Inbox().Status's receiver (AN-16's Burner part) waits for
// storage-mail-remote-apps.
package sdk

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// The source counts include a skipped repo until moved or deleted and a
// transferred repo until the verified copy has displaced its source. The
// current holder of the network store need not hold the migration source.
type sidecarStorageBarRead struct {
	source           string
	heldHere         bool
	owner            bool
	appLessHolder    bool
	pending          bool
	running          bool
	repoCount        int64
	byteCount        int64
	movedByteCount   int64
	holderName       string
	destinationName  string
	skippedRepoNames []string
	graceEndMillis   int64

	// The provider's deadline is distinct from a hosted downgrade or lapse.
	holderEnclave   bool
	holderCloud     string
	holderProvider  string
	holderEndMillis int64
}

// The versioned answer to the app. A list with no entries encodes as [].
type sidecarStorageBarAnswer struct {
	Version          int32    `json:"v"`
	Kind             string   `json:"kind"`
	RepoCount        int64    `json:"repos"`
	ByteCount        int64    `json:"bytes"`
	MovedByteCount   int64    `json:"moved_bytes"`
	HolderName       string   `json:"holder_name"`
	DestinationName  string   `json:"destination_name"`
	SkippedRepoNames []string `json:"skipped_repos"`
	EndsAtMillis     int64    `json:"ends_at_millis"`
}

// Only the storage reader selects a source. An empty source means no
// migration. "provider" selects the Owner's separate reserve countdown.
func (self *sidecarStorageBarRead) project(nowMillis int64) (sidecarStorageBarAnswer, bool) {
	none := sidecarStorageBarAnswer{Version: 1, Kind: "none", SkippedRepoNames: []string{}}
	switch self.source {
	case "":
		return none, !self.pending
	case "provider":
		if !self.owner || !self.holderEnclave || self.holderCloud != "" ||
			self.holderEndMillis <= 0 || self.holderEndMillis <= nowMillis {
			return none, true
		}
		if strings.TrimSpace(self.holderProvider) == "" || !utf8.ValidString(self.holderProvider) {
			return none, false
		}
		countdown := none
		countdown.Kind = "countdown"
		countdown.HolderName = self.holderProvider
		countdown.EndsAtMillis = self.holderEndMillis
		return countdown, true
	case "hosted":
		if !self.owner || self.graceEndMillis <= 0 || self.graceEndMillis <= nowMillis {
			return none, true
		}
	case "network", "island", "export":
		if !self.heldHere && !(self.owner && (self.source == "network" || self.appLessHolder)) {
			return none, true
		}
	default:
		return none, false
	}
	if !self.pending || self.byteCount == 0 {
		return none, true
	}

	skipped := int64(len(self.skippedRepoNames))
	if self.repoCount <= 0 || self.byteCount < 0 || self.movedByteCount < 0 || skipped > self.repoCount ||
		!utf8.ValidString(self.holderName) || !utf8.ValidString(self.destinationName) {
		return none, false
	}
	for _, name := range self.skippedRepoNames {
		if strings.TrimSpace(name) == "" || !utf8.ValidString(name) {
			return none, false
		}
	}
	bar := none
	bar.Kind = "waiting"
	bar.RepoCount = self.repoCount
	bar.ByteCount = self.byteCount
	bar.HolderName = self.holderName
	bar.DestinationName = self.destinationName
	if self.source == "hosted" {
		bar.HolderName = ""
		bar.EndsAtMillis = self.graceEndMillis
	}
	if skipped > 0 {
		bar.SkippedRepoNames = slices.Clone(self.skippedRepoNames)
		slices.Sort(bar.SkippedRepoNames)
	}
	if skipped == self.repoCount {
		bar.Kind = "skipped"
	} else if self.running {
		bar.Kind = "moving"
		bar.MovedByteCount = self.movedByteCount
	}
	return bar, true
}

// An individual registration, so adding the same callback twice is safe.
type sidecarStorageBarWatch struct {
	notify func()
}

// Owned by one storage session. Safe for concurrent reads, subscriptions
// and refreshes. A zero value has no authenticated answer yet. Notifications
// carry no data and run outside the lock on the publishing caller.
type sidecarStorageBarFeed struct {
	stateLock      sync.Mutex
	closed         bool
	current        *sidecarStorageBarRead
	answer         string
	endsAtMillis   int64
	observedMillis int64
	watches        map[*sidecarStorageBarWatch]bool
}

// Return a unique read for this refresh. A later refresh supersedes it
// immediately, including when the newer read eventually fails.
func (self *sidecarStorageBarFeed) begin() *sidecarStorageBarRead {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil
	}
	self.current = &sidecarStorageBarRead{}
	return self.current
}

// An empty answer means unavailable. A missed expiry event must never
// prolong the display of an expired grace or provider countdown.
func (self *sidecarStorageBarFeed) bar(nowMillis int64) (string, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.observedMillis = max(self.observedMillis, nowMillis)
	if self.answer == "" || (self.endsAtMillis > 0 && self.endsAtMillis <= self.observedMillis) {
		return "", false
	}
	return self.answer, true
}

// Bind an invalidation callback. Subscribe before reading the current bar.
func (self *sidecarStorageBarFeed) listen(notify func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || notify == nil {
		return newSub(func() {})
	}
	if self.watches == nil {
		self.watches = map[*sidecarStorageBarWatch]bool{}
	}
	watch := &sidecarStorageBarWatch{notify: notify}
	self.watches[watch] = true
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.watches, watch)
	})
}

// Complete once on the storage reader's worker. On a failed read discard
// the old answer. Neither stale reads nor changes to unrelated status fields
// may wake a listener.
func (self *sidecarStorageBarFeed) finish(read *sidecarStorageBarRead, ok bool, nowMillis int64) {
	if read == nil {
		return
	}
	var answer string
	var endsAtMillis int64
	if ok {
		if bar, valid := read.project(nowMillis); valid {
			if encoded, err := json.Marshal(bar); err == nil {
				answer = string(encoded)
				endsAtMillis = bar.EndsAtMillis
			}
		}
	}
	watches := func() []*sidecarStorageBarWatch {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.current != read {
			return nil
		}
		self.current = nil
		// A refresh can race an expiry read or follow a clock correction.
		// Changing the progress or label cannot extend the deadline.
		self.observedMillis = max(self.observedMillis, nowMillis)
		if endsAtMillis > 0 && endsAtMillis <= self.observedMillis {
			answer = ""
			endsAtMillis = 0
		}
		if self.answer == answer {
			return nil
		}
		self.answer = answer
		self.endsAtMillis = endsAtMillis
		return slices.Collect(maps.Keys(self.watches))
	}()
	for _, watch := range watches {
		self.stateLock.Lock()
		active := self.watches[watch]
		self.stateLock.Unlock()
		if active {
			watch.notify()
		}
	}
}

// Retire this selection permanently. Announce loss of the last answer
// after discarding all data, even if a previous read is still in flight.
func (self *sidecarStorageBarFeed) close() {
	watches := func() map[*sidecarStorageBarWatch]bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		var watches map[*sidecarStorageBarWatch]bool
		if self.answer != "" {
			watches = self.watches
		}
		self.closed = true
		self.current = nil
		self.answer = ""
		self.endsAtMillis = 0
		self.watches = nil
		return watches
	}()
	for watch := range watches {
		watch.notify()
	}
}
