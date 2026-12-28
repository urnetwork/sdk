//go:build !ios_extension

package sdk

// sidecar_view_read.go -- what a screen shows for a read, decided in one place:
// loading, content, empty, failed, or why there is none, and whether what is
// shown is old. A failed first read is never an empty screen, and a failed
// refresh never takes away what is shown.

import (
	"context"
	"errors"
	"time"
)

// What a screen shows for a read (SidecarReadState.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarReadLoading = "loading"
	SidecarReadContent = "content"
	SidecarReadEmpty   = "empty"
	// the read failed or the device is offline, and nothing is held
	SidecarReadFailed = "failed"
	// this build, plan or device has no such surface
	SidecarReadUnavailable = "unavailable"
	// the person may not see it
	SidecarReadNotAllowed = "not_allowed"
	// the vault is locked
	SidecarReadLocked = "locked"
)

// How what is shown is old (SidecarReadState.Stale).
const (
	SidecarStaleNone          = "none"
	SidecarStaleOffline       = "offline"
	SidecarStaleRefreshFailed = "refresh_failed"
)

// The state of a read, as its screen draws it.
type SidecarReadState struct {
	// a SidecarRead* value
	State string `json:"state"`
	// a SidecarStale* value: State is content or empty of an earlier answer.
	// Also offline with State failed, for the reason
	Stale string `json:"stale"`
	// offer Retry
	CanRetry bool `json:"can_retry"`
	// a refresh the person asked for is running over what is shown
	Refreshing bool `json:"refreshing"`
	// when what is shown was last known to be right, in unix milliseconds; 0
	// when never. While Stale is none it is not moved by an answer that changed
	// nothing
	UpdatedAtMillis int64 `json:"updated_at_millis"`
	// the refusal's id, or why the person's vault or storage can't be used now, a
	// SidecarVault* or SidecarStorage* value; "" for none
	ErrorId string `json:"error_id"`
	// the device ErrorId is about, by its name; "" for none, and for one with no
	// name that can be read
	ErrorDeviceName string `json:"error_device_name"`
}

// Why a source could not answer. A source returns it for what the screen tells
// apart; any other error is a failed read with no id, offline when no daemon
// answers (sidecarIsOffline).
type sidecarReadError struct {
	// SidecarReadUnavailable, SidecarReadNotAllowed or SidecarReadLocked, which
	// hide what is held; "" for a read that failed
	state string
	// there is no connection
	offline bool
	// the refusal's id
	id string
	// the error it was made of, for what errors.Is and errors.As find; nil for none.
	// Give the core's own where it can come of a vault or a storage that can't be
	// used now: that is told in place of the rest (sidecarVaultWaiting), but never of
	// SidecarReadNotAllowed or SidecarReadLocked
	cause error
}

func (self *sidecarReadError) Unwrap() error {
	return self.cause
}

func (self *sidecarReadError) Error() string {
	switch {
	case self.id != "":
		return self.id
	case self.offline:
		return SidecarStaleOffline
	case self.state != "":
		return self.state
	}
	return SidecarReadFailed
}

// Whether a read or a write failed for want of a connection.
func sidecarIsOffline(err error) bool {
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		// not what its cause says: the source told it apart
		return readError.offline
	}
	return errors.Is(err, errSidecarRemoteOffline)
}

// The state of a read inside a controller's state. The zero value is a read
// that has not answered.
type sidecarRead struct {
	// what hides the answer, "" for nothing
	hidden string
	// there is an answer, with nothing in it when empty
	answered bool
	empty    bool
	// the last read failed, or there is no connection
	failed     bool
	offline    bool
	refreshing bool
	// when the answer was last known to be right
	updatedAtMillis int64
	errorId         string
	errorDeviceName string
}

// A read begins. One the person asked for shows that it runs: refreshing over
// what is held, loading again over a failure. A quiet one shows nothing.
func (self *sidecarRead) begin(asked bool) {
	if !asked {
		return
	}
	if self.answered {
		self.refreshing = true
		return
	}
	self.failed = false
	self.offline = false
	self.errorId = ""
	self.errorDeviceName = ""
}

// A read answered.
func (self *sidecarRead) answer(empty bool) {
	*self = sidecarRead{
		answered:        true,
		empty:           empty,
		updatedAtMillis: self.updatedAtMillis,
	}
}

// Sets an answer in state, with set, and its read's state with it. The time it
// came is set when it changed something, so a refresh that found nothing new is
// no change, and wakes no app.
func sidecarReadAnswered[S any](state S, readOf func(state S) *sidecarRead, answeredAt time.Time, set func() (empty bool)) {
	before := sidecarCopyOf(state)
	empty := set()
	readOf(state).answer(empty)
	if !sidecarViewEqual(state, before) {
		readOf(state).updatedAtMillis = answeredAt.UnixMilli()
	}
}

// A read failed, the last answer having come at answeredAt, zero for never.
// Whether what is held is hidden now.
func (self *sidecarRead) fail(err error, answeredAt time.Time) bool {
	self.failed = true
	self.offline = false
	self.refreshing = false
	self.errorId = sidecarVaultWaiting(err)
	self.errorDeviceName = sidecarStorageDeviceName(err)
	self.hidden = ""
	if !answeredAt.IsZero() {
		self.updatedAtMillis = answeredAt.UnixMilli()
	}
	if self.errorId != "" {
		// it passes, so it is no state of the read, and no lost connection
		return false
	}
	self.offline = sidecarIsOffline(err)
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		self.hidden = readError.state
		self.errorId = readError.id
	}
	if self.hidden != "" {
		self.answered = false
		return true
	}
	return false
}

// The state as the app draws it.
func (self *sidecarRead) snapshot() *SidecarReadState {
	state := &SidecarReadState{
		Stale:           SidecarStaleNone,
		Refreshing:      self.refreshing,
		UpdatedAtMillis: self.updatedAtMillis,
		ErrorId:         self.errorId,
		ErrorDeviceName: self.errorDeviceName,
	}
	switch {
	case self.hidden != "":
		state.State = self.hidden
		return state
	case self.answered && self.empty:
		state.State = SidecarReadEmpty
	case self.answered:
		state.State = SidecarReadContent
	case self.failed || self.offline:
		state.State = SidecarReadFailed
		state.CanRetry = true
	default:
		state.State = SidecarReadLoading
	}
	switch {
	case self.offline:
		// what is held refreshes by itself when the connection is back
		state.Stale = SidecarStaleOffline
	case self.failed && self.answered:
		state.Stale = SidecarStaleRefreshFailed
		state.CanRetry = true
	}
	return state
}

// One read a screen shows whole, such as a settings page: asked again with ask,
// its answer set in the state beside its sidecarRead. For a list that can grow,
// sidecarList. For the view's goroutine alone. S is the state's type, and T the
// answer's, a pointer unless there is a reason.
type sidecarReader[S any, T any] = sidecarSharedReader[*S, T]

type sidecarSharedReader[S any, T any] struct {
	view *sidecarSharedView[S]
	// where the read's state is in the controller's
	readOf func(state S) *sidecarRead
	read   func(ctx context.Context) (T, error)
	// sets the answer in the state, and says whether it is empty
	set func(state S, answer T) (empty bool)
	// runs once an answer, or a failure, is in the state, before a read that was
	// asked for meanwhile; nil for nothing. Not for an answer that was dropped
	done func(err error)

	asks sidecarViewAsks
	// asked again quietly while a read was out
	askNext    bool
	answeredAt time.Time
}

// Reads again. asked is whether the person asked, and sees that it runs; it
// replaces a read that is out, so another question is asked this way too. A
// change the source told of is read quietly, once the read that is out has
// answered: else a source that changes faster than it answers would show
// nothing. A refusal that hides what is held clears it with the view's forget.
func (self *sidecarSharedReader[S, T]) ask(asked bool) {
	if !asked && self.asks.asking() {
		self.askNext = true
		return
	}
	self.askNext = false
	self.view.change(func(state S) {
		self.readOf(state).begin(asked)
	})
	self.view.asking(!asked, func() {
		sidecarViewAskShown(self.view, &self.asks, self.read, func(answer T, err error) {
			self.answered(answer, err)
			if self.done != nil {
				self.done(err)
			}
			if self.askNext {
				self.ask(false)
			}
		})
	})
}

// Drops the read that is out, and one asked for after it, as when what they are
// about is no longer shown.
func (self *sidecarSharedReader[S, T]) drop() {
	self.asks.drop()
	self.askNext = false
	self.view.change(func(state S) {
		self.readOf(state).refreshing = false
	})
}

func (self *sidecarSharedReader[S, T]) answered(answer T, err error) {
	if err != nil {
		hidden := false
		self.view.change(func(state S) {
			if hidden = self.readOf(state).fail(err, self.answeredAt); hidden {
				self.view.forgetIn(state)
			}
		})
		if hidden {
			self.view.forgetState()
		}
		return
	}
	self.answeredAt = time.Now()
	self.view.change(func(state S) {
		sidecarReadAnswered(state, self.readOf, self.answeredAt, func() bool {
			return self.set(state, answer)
		})
	})
}
