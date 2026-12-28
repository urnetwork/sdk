//go:build !sidecar_page

package sdk

// The log lines of the new flows and DNS questions the device drops while the
// process is over its memory backstop's line (device_local_flow_opener.go,
// memory_backstop.go): one line when it begins to drop them and one when it
// has stopped, so that a log says when an app's names and connections were
// held up for memory, for how long, and how many.
//
//	[memory]new flows dropped heap_and_stack_bytes=... line_bytes=... unlogged_episodes=... unlogged_drops=...
//	[memory]new flows admitted again drops=... duration_ms=... highest_heap_and_stack_bytes=... line_bytes=...
//
// The server's page tests look for "[memory]new flows " in a device's log.
//
// The two lines are an episode's. It begins at the first drop and ends once
// nothing was dropped for QuietDuration, so a process that goes over and under
// its line from one moment to the next has one episode, not hundreds. Its
// duration runs from its first drop to its last. The lines are bounded: past
// EpisodeMaxCount episodes in an EpisodeInterval an episode writes neither,
// and the next one that writes says how many were left out, with their drops.
//
// It runs exactly when memory is short. A drop on the packet path sets a few
// numbers and allocates nothing; the device's one timer, made at its first
// drop, writes the lines on a goroutine of its own. Every platform runs the
// same rule wherever the device has a backstop.

import (
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/glog"
)

// Tunes the lines. The sdk's own, unexported, like the backstop's.
type flowDropLogSettings struct {
	// How long nothing is dropped before an episode has ended. 10 s: an app
	// asks a dropped name again after 1 to 8 s, so a shorter wait would end
	// an episode between two tries of one name.
	QuietDuration time.Duration
	// The episodes that write their lines in an EpisodeInterval. 6: twelve
	// lines an hour at most. Non-positive writes none.
	EpisodeMaxCount int
	// 1 hour, from the first episode that wrote its lines.
	EpisodeInterval time.Duration
}

func defaultFlowDropLogSettings() flowDropLogSettings {
	return flowDropLogSettings{
		QuietDuration:   10 * time.Second,
		EpisodeMaxCount: 6,
		EpisodeInterval: time.Hour,
	}
}

// The episode that runs, all zero between two episodes.
type flowDropEpisode struct {
	dropCount        int64
	firstTime        time.Time
	lastTime         time.Time
	firstByteCount   ByteCount
	highestByteCount ByteCount
	// the timer has seen it, and it writes its lines
	seen   bool
	logged bool
}

// Writes the lines of one device. A nil one writes none. Safe for concurrent
// use.
type flowDropLog struct {
	settings flowDropLogSettings
	backstop *connect.MemoryBackstop
	log      connect.Logger

	// held while the lines are written, so they come in order; taken before
	// stateLock and never on the packet path
	writeLock sync.Mutex

	stateLock sync.Mutex
	closed    bool
	episode   flowDropEpisode
	// runs step; nil until the first drop
	timer *time.Timer
	// the interval's start and the episodes that wrote their lines in it
	intervalTime time.Time
	loggedCount  int
	// the episodes since the last begin line that wrote none, and their drops
	unloggedEpisodeCount int64
	unloggedDropCount    int64
}

// The lines for a device with backstop, or nil without one.
func newFlowDropLog(settings flowDropLogSettings, backstop *connect.MemoryBackstop, log connect.Logger) *flowDropLog {
	if backstop == nil {
		return nil
	}
	return &flowDropLog{
		settings: settings,
		backstop: backstop,
		log:      log,
	}
}

// Notes one new flow or DNS question dropped at now for the backstop. On the
// packet path: it neither writes nor, past the device's first drop, allocates.
func (self *flowDropLog) dropped(now time.Time) {
	if self == nil {
		return
	}
	byteCount := self.backstop.Stats().MeasuredByteCount
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return
	}
	episode := &self.episode
	episode.dropCount += 1
	episode.lastTime = now
	episode.highestByteCount = max(episode.highestByteCount, byteCount)
	if 1 < episode.dropCount {
		return
	}
	episode.firstTime = now
	episode.firstByteCount = byteCount
	if self.timer == nil {
		self.timer = time.AfterFunc(0, self.step)
	} else {
		self.timer.Reset(0)
	}
}

// Begins, waits for or ends the episode, and writes its lines. Runs on the
// timer's goroutine.
func (self *flowDropLog) step() {
	self.writeLock.Lock()
	defer self.writeLock.Unlock()
	now := time.Now()
	var begun, ended bool
	var episode flowDropEpisode
	var unloggedEpisodeCount, unloggedDropCount int64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.episode.dropCount == 0 {
			return
		}
		if !self.episode.seen {
			self.episode.seen = true
			self.episode.logged = self.takeEpisodeWithLock(now)
			if begun = self.episode.logged; begun {
				unloggedEpisodeCount, unloggedDropCount = self.unloggedEpisodeCount, self.unloggedDropCount
				self.unloggedEpisodeCount, self.unloggedDropCount = 0, 0
			}
		}
		episode = self.episode
		if wait := self.settings.QuietDuration - now.Sub(episode.lastTime); 0 < wait {
			self.timer.Reset(wait)
			return
		}
		ended = self.endWithLock()
	}()
	if begun {
		self.log.Infof(
			"[memory]new flows dropped heap_and_stack_bytes=%d line_bytes=%d unlogged_episodes=%d unlogged_drops=%d\n",
			episode.firstByteCount,
			self.backstop.LineByteCount(),
			unloggedEpisodeCount,
			unloggedDropCount,
		)
		// a process killed for its memory would lose the line in glog's buffer
		glog.Flush()
	}
	if ended {
		self.logEnd(episode)
	}
}

// Whether one more episode writes its lines in the interval of now.
//
// called with stateLock
func (self *flowDropLog) takeEpisodeWithLock(now time.Time) bool {
	if self.intervalTime.IsZero() || self.settings.EpisodeInterval <= now.Sub(self.intervalTime) {
		self.intervalTime = now
		self.loggedCount = 0
	}
	if self.settings.EpisodeMaxCount <= self.loggedCount {
		return false
	}
	self.loggedCount += 1
	return true
}

// Ends the episode, and returns whether its end is to be written.
//
// called with stateLock
func (self *flowDropLog) endWithLock() bool {
	logged := self.episode.logged
	if !logged {
		self.unloggedEpisodeCount += 1
		self.unloggedDropCount += self.episode.dropCount
	}
	self.episode = flowDropEpisode{}
	return logged
}

func (self *flowDropLog) logEnd(episode flowDropEpisode) {
	self.log.Infof(
		"[memory]new flows admitted again drops=%d duration_ms=%d highest_heap_and_stack_bytes=%d line_bytes=%d\n",
		episode.dropCount,
		episode.lastTime.Sub(episode.firstTime).Milliseconds(),
		episode.highestByteCount,
		self.backstop.LineByteCount(),
	)
}

// Ends the episode with the device, and stops the timer.
func (self *flowDropLog) close() {
	if self == nil {
		return
	}
	self.writeLock.Lock()
	defer self.writeLock.Unlock()
	var ended bool
	var episode flowDropEpisode
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		self.closed = true
		if self.timer != nil {
			self.timer.Stop()
		}
		episode = self.episode
		ended = self.endWithLock()
	}()
	if ended {
		self.logEnd(episode)
	}
}
