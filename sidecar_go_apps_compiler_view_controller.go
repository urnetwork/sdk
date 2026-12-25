//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_apps_compiler_view_controller.go -- what the app's own Go compiler
// takes on this device's disk, in the settings of the storage (DESIGN-COMPUTE.md
// §58.3).
//
// An app that brings the compiler makes it ready once after an update, and keeps
// that. It is one for all networks of the app, and the person can free the place:
// the next build, or the next page of a Go app, makes it ready again.

import (
	"context"
)

type SidecarGoCompilerChangeListener interface {
	GoCompilerChanged()
}

// The row as it is now. Immutable.
type SidecarGoCompilerSnapshot struct {
	Version int64 `json:"version"`
	// Empty and Unavailable leave the row out: nothing is kept, or nothing can be
	Read *SidecarReadState `json:"read"`
	// what it takes, 0 for nothing
	KeptByteCount int64 `json:"kept_byte_count"`
	// offer Remove, and one is out
	CanRemove bool `json:"can_remove"`
	Removing  bool `json:"removing"`
	// Why it was not removed: SidecarGoAppErrorNotAllowed while a Go app is being
	// built, another SidecarGoAppError* value or SidecarStaleOffline, "" for none,
	// and the core's words, untrusted, for SidecarGoAppErrorFailed
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
}

type sidecarGoCompilerState struct {
	read          sidecarRead
	keptByteCount int64
	removing      bool
	errorId       string
	errorText     string
}

type SidecarGoCompilerViewController struct {
	*sidecarView[sidecarGoCompilerState]
	source sidecarGoAppsSource

	// the goroutine's own
	reader  *sidecarReader[sidecarGoCompilerState, int64]
	pace    sidecarViewPace
	removes sidecarViewSends
}

// Opens what the compiler takes on this device, for the member signed in to api.
func (self *Sidecar) OpenGoCompilerViewController(api *Api) *SidecarGoCompilerViewController {
	return newSidecarGoCompilerViewController(self.ctx, newSidecarGoAppsSource(self, api), defaultSidecarViewSettings())
}

func newSidecarGoCompilerViewController(ownerCtx context.Context, source sidecarGoAppsSource, settings *sidecarViewSettings) *SidecarGoCompilerViewController {
	self := &SidecarGoCompilerViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarGoCompilerState{}, sidecarViewHooks[sidecarGoCompilerState]{
		member: source,
		left: func(state *sidecarGoCompilerState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			// one that got ready was a Go app's page's or its build's
			sidecarViewFollow(self.sidecarView, &self.pace, func(changed func()) Sub {
				return source.follow(func(key string, logOnly bool) {
					if !logOnly {
						changed()
					}
				})
			}, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		forget: func(state *sidecarGoCompilerState) {
			if state.read.hidden != "" {
				*state = sidecarGoCompilerState{read: state.read}
			}
		},
	})
	self.reader = &sidecarReader[sidecarGoCompilerState, int64]{
		view:   self.sidecarView,
		readOf: func(state *sidecarGoCompilerState) *sidecarRead { return &state.read },
		read:   source.compilerKept,
		set: func(state *sidecarGoCompilerState, byteCount int64) bool {
			state.keptByteCount = byteCount
			return byteCount == 0
		},
	}
	return self
}

func (self *SidecarGoCompilerViewController) AddListener(listener SidecarGoCompilerChangeListener) Sub {
	return self.listen(listener.GoCompilerChanged)
}

func (self *SidecarGoCompilerViewController) GetSnapshot() *SidecarGoCompilerSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarGoCompilerViewController) GetSnapshotSince(version int64) *SidecarGoCompilerSnapshot {
	state, nowVersion, _ := self.since(version)
	return &SidecarGoCompilerSnapshot{
		Version: nowVersion, Read: state.read.snapshot(), KeptByteCount: state.keptByteCount,
		CanRemove: state.canRemove(), Removing: state.removing, ErrorId: state.errorId, ErrorText: state.errorText,
	}
}

func (self *sidecarGoCompilerState) canRemove() bool {
	return self.read.hidden == "" && 0 < self.keptByteCount && !self.removing
}

// Reads it again: the person's pull or Retry.
func (self *SidecarGoCompilerViewController) Refresh() {
	self.do(func() {
		if !self.stopped {
			self.reader.ask(true)
		}
	})
}

// Frees the place. The next build takes it again.
func (self *SidecarGoCompilerViewController) Remove() {
	self.do(func() {
		if !self.current().canRemove() {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarGoCompilerState) {
			state.removing, state.errorId, state.errorText = true, "", ""
		})
		sidecarViewSend(self.sidecarView, &self.removes, func(ctx context.Context) (bool, error) {
			return true, self.source.removeCompilerKept(ctx)
		}, func(_ bool, err error) {
			sidecarViewSet(self.sidecarView, func(state *sidecarGoCompilerState) {
				state.removing = false
				if err != nil {
					state.errorId, state.errorText = sidecarGoAppErrorOf(err)
				} else {
					state.keptByteCount = 0
				}
			})
			if !self.stopped {
				self.reader.ask(false)
			}
		})
	})
}
