//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_instructions_view_controller.go -- Settings > Agents > Instructions (DESIGN-UI.md's T34): the person's
// own text, which every run of theirs starts with.
//
//   - What the person writes stays a draft until it was saved. A newer text that came meanwhile is shown beside it, and
//     nothing is saved over a text that was not shown.
//   - A save names the revision that was shown and is sent once. What is in force is read again after it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"unicode/utf8"
)

// Why the text was not saved (SidecarAgentInstructionsSnapshot.FailedReason). Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarAgentInstructionsOffline = "offline"
	// it is not what was shown any more. What is now is shown, and nothing was changed
	SidecarAgentInstructionsChanged = "changed"
	// no answer came. What is in force was read again
	SidecarAgentInstructionsUnsure = "unsure"
	SidecarAgentInstructionsOther  = "failed"
)

// The person's own instructions. Immutable.
type SidecarAgentInstructions struct {
	// what is in force, and its revision
	Text          string `json:"text"`
	Revision      string `json:"revision"`
	ChangedMillis int64  `json:"changed_millis"`
	// what the person writes, Text until they do, with its size
	Draft        string `json:"draft"`
	HasDraft     bool   `json:"has_draft"`
	ByteCount    int    `json:"byte_count"`
	MaxByteCount int    `json:"max_byte_count"`
	// Text is newer than what the draft began from
	HasNewer bool `json:"has_newer"`
	// false while it is saved, and for a person with nowhere to keep it
	CanEdit bool `json:"can_edit"`
	CanSave bool `json:"can_save"`
	// this build only reads them (ur.io's page), so CanEdit is never true: say where they are changed
	ChangeElsewhere bool `json:"change_elsewhere"`
}

// The page. Immutable. Version rises with every change.
type SidecarAgentInstructionsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// nil until it is read
	Instructions *SidecarAgentInstructions `json:"instructions"`
	IsSaving     bool                      `json:"is_saving"`
	// a SidecarAgentInstructions* reason of the last save that was not taken, "" for none
	FailedReason string `json:"failed_reason"`
}

type SidecarAgentInstructionsListener interface {
	AgentInstructionsChanged()
}

// The text as a source reads it. Immutable.
type sidecarAgentInstructionsRead struct {
	// the vault it is kept in, which a write names, "" when the member has none
	vaultId       string
	text          string
	changedMillis int64
	maxByteCount  int
}

// What was shown is another now: nothing was written.
var errSidecarAgentInstructionsChanged = errors.New("the instructions changed since they were shown")

// No answer came to a write.
var errSidecarAgentInstructionsUnsure = errors.New("no answer came to the write of the instructions")

// Where the text is. Its calls are made off the controller's goroutine.
type sidecarAgentInstructionsSource interface {
	read(ctx context.Context) (*sidecarAgentInstructionsRead, error)
	// writes nothing when before is not what is in force
	write(ctx context.Context, vaultId string, before string, text string) error
}

type sidecarAgentInstructionsState struct {
	read sidecarRead
	text *sidecarAgentInstructionsRead

	hasDraft bool
	draft    string
	// the revision of the text that the draft began from
	draftOf string

	isSaving     bool
	failedReason string

	// nothing is written (sidecarMemberFilesReadOnly)
	readOnly bool
}

// The controller. Its methods are safe for concurrent use; its fields are its goroutine's.
type SidecarAgentInstructionsViewController struct {
	*sidecarView[sidecarAgentInstructionsState]

	source sidecarAgentInstructionsSource
	texts  sidecarReader[sidecarAgentInstructionsState, *sidecarAgentInstructionsRead]
	sends  sidecarViewSends
}

// The instructions of the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentInstructionsViewController(api *Api) *SidecarAgentInstructionsViewController {
	return newSidecarAgentInstructionsViewController(self.ctx, newSidecarAgentInstructionsSource(self), newSidecarViewMember(self, api), sidecarMemberFilesReadOnly, defaultSidecarViewSettings())
}

func newSidecarAgentInstructionsViewController(
	ownerCtx context.Context,
	source sidecarAgentInstructionsSource,
	member sidecarViewMember,
	readOnly bool,
	settings *sidecarViewSettings,
) *SidecarAgentInstructionsViewController {
	self := &SidecarAgentInstructionsViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarAgentInstructionsState{readOnly: readOnly}, sidecarViewHooks[sidecarAgentInstructionsState]{
		member: member,
		left: func(state *sidecarAgentInstructionsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() { self.texts.ask(false) },
	})
	self.texts = sidecarReader[sidecarAgentInstructionsState, *sidecarAgentInstructionsRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentInstructionsState) *sidecarRead { return &state.read },
		read:   source.read,
		set: func(state *sidecarAgentInstructionsState, text *sidecarAgentInstructionsRead) bool {
			state.text = text
			if state.hasDraft && state.draft == text.text {
				// it is in force
				state.dropDraft()
			}
			return false
		},
	}
	return self
}

func (self *SidecarAgentInstructionsViewController) AddListener(listener SidecarAgentInstructionsListener) Sub {
	return self.listen(listener.AgentInstructionsChanged)
}

func (self *sidecarAgentInstructionsState) dropDraft() {
	self.hasDraft = false
	self.draft = ""
	self.draftOf = ""
}

// Names what was shown, so that a save is over nothing else.
func (self *sidecarAgentInstructionsRead) revision() string {
	digest := sha256.Sum256([]byte(self.vaultId + "\n" + self.text))
	return hex.EncodeToString(digest[:16])
}

// All that is shown. It is one text, so it crosses whole.
func (self *SidecarAgentInstructionsViewController) GetSnapshot() *SidecarAgentInstructionsSnapshot {
	return self.GetSnapshotSince(0)
}

// As GetSnapshot: the page has no list to leave out.
func (self *SidecarAgentInstructionsViewController) GetSnapshotSince(heldVersion int64) *SidecarAgentInstructionsSnapshot {
	state, version, _ := self.since(heldVersion)
	snapshot := &SidecarAgentInstructionsSnapshot{
		Version:      version,
		Read:         state.read.snapshot(),
		IsSaving:     state.isSaving,
		FailedReason: state.failedReason,
	}
	if state.text != nil && state.read.hidden == "" {
		snapshot.Instructions = state.shown()
	}
	return snapshot
}

func (self *sidecarAgentInstructionsState) shown() *SidecarAgentInstructions {
	text := self.text
	shown := &SidecarAgentInstructions{
		Text:          text.text,
		Revision:      text.revision(),
		ChangedMillis: text.changedMillis,
		Draft:         text.text,
		HasDraft:      self.hasDraft,
		MaxByteCount:  text.maxByteCount,
		CanEdit:       text.vaultId != "" && !self.isSaving && !self.readOnly,

		ChangeElsewhere: self.readOnly,
	}
	if self.hasDraft {
		shown.Draft = self.draft
		shown.HasNewer = self.draftOf != shown.Revision
	}
	shown.ByteCount = len(shown.Draft)
	shown.CanSave = shown.CanEdit && shown.Draft != shown.Text && shown.ByteCount <= shown.MaxByteCount && utf8.ValidString(shown.Draft)
	return shown
}

// Reads it again.
func (self *SidecarAgentInstructionsViewController) Retry() {
	self.do(func() { self.texts.ask(true) })
}

// What the person writes, as it is typed. Nothing is saved.
func (self *SidecarAgentInstructionsViewController) SetDraft(text string) {
	self.do(func() {
		self.change(func(state *sidecarAgentInstructionsState) {
			if state.text == nil || state.isSaving || state.readOnly {
				return
			}
			if text == state.text.text {
				state.dropDraft()
				return
			}
			if !state.hasDraft {
				state.draftOf = state.text.revision()
			}
			state.hasDraft = true
			state.draft = text
			state.failedReason = ""
		})
	})
}

// Gives back a draft that the app kept while it was closed, with the revision of the text that was shown with it.
func (self *SidecarAgentInstructionsViewController) RestoreDraft(text string, revision string) {
	self.do(func() {
		self.change(func(state *sidecarAgentInstructionsState) {
			if state.hasDraft || revision == "" || state.text != nil && state.text.text == text {
				return
			}
			state.hasDraft = true
			state.draft = text
			state.draftOf = revision
		})
	})
}

// Leaves the draft for the text that is in force.
func (self *SidecarAgentInstructionsViewController) DiscardDraft() {
	self.do(func() {
		self.change(func(state *sidecarAgentInstructionsState) {
			if !state.isSaving {
				state.dropDraft()
				state.failedReason = ""
			}
		})
	})
}

// Saves the draft over the text that was shown, by its revision.
func (self *SidecarAgentInstructionsViewController) Save(revision string) {
	self.do(func() {
		state := self.current()
		if state.text == nil || state.read.hidden != "" {
			return
		}
		if shown := state.shown(); !shown.CanSave || shown.Revision != revision {
			return
		}
		text := *state.text
		draft := state.draft
		self.change(func(state *sidecarAgentInstructionsState) {
			state.isSaving = true
			state.failedReason = ""
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.write(ctx, text.vaultId, text.text, draft)
		}, func(_ struct{}, err error) {
			self.change(func(state *sidecarAgentInstructionsState) {
				state.isSaving = false
				if err != nil {
					state.failedReason = sidecarAgentInstructionsReason(err)
				} else if state.text != nil {
					// it is in force, whatever a read says when
					next := *state.text
					next.text = draft
					state.text = &next
					state.dropDraft()
				}
			})
			// a read that began before the write says what was before it
			self.texts.drop()
			self.texts.ask(false)
		})
	})
}

func sidecarAgentInstructionsReason(err error) string {
	switch {
	case errors.Is(err, errSidecarAgentInstructionsChanged):
		return SidecarAgentInstructionsChanged
	case errors.Is(err, errSidecarAgentInstructionsUnsure):
		return SidecarAgentInstructionsUnsure
	case sidecarIsOffline(err):
		return SidecarAgentInstructionsOffline
	}
	return SidecarAgentInstructionsOther
}
