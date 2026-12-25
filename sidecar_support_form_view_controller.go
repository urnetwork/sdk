//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_support_form_view_controller.go -- Support while this device's Sidecar can't start, which is when somebody
// needs help most: the same field and Send, over the app's old feedback call, which needs a sign-in and no Sidecar.
//
//   - When to show it, and why, is the host's word (SidecarAppHostSnapshot.HelpReasonId), and in a browser the page's: it
//     runs in sdk.wasm there, beside a page Worker that didn't start.
//   - With the text goes Attached and nothing else: the reason's id, which app this is and its version, which the
//     feedback itself has no field for. The page shows that line, as it goes out, above Send.
//   - Nothing goes out without a press: a message sent later by itself might fail with nobody there to see it. Without a
//     network the text stays, and Send waits.
//   - The text moves on to the conversation once there is one, and back, by Save and Restore, for the same person alone.
//     A message whose answer was lost says so wherever it is taken up.

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Where the form is (SidecarSupportFormSnapshot.StateId).
const (
	SidecarSupportFormWriting = "writing"
	SidecarSupportFormSending = "sending"
	// the last message arrived, and nothing was typed since
	SidecarSupportFormSent = "sent"
)

// What became of the last press (SidecarSupportFormSnapshot.ErrorId). The text stays.
const (
	SidecarSupportFormErrorNone = ""
	// it wasn't sent
	SidecarSupportFormErrorFailed = "failed"
	// no answer came: it may have arrived
	SidecarSupportFormErrorUnknown = "unknown"
)

// What a reason or a version that this build can't read goes out as.
const sidecarSupportFormUnknown = "unknown"

const sidecarSupportFormReasonMaxLength = 40

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarSupportFormViewListener interface {
	SupportFormChanged()
}

// The form as it is now. Immutable.
type SidecarSupportFormSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarSupportForm* state and error
	StateId string `json:"state_id"`
	ErrorId string `json:"error_id"`
	// the phone has no network: the text stays, and Send waits
	Offline bool `json:"offline"`
	CanSend bool `json:"can_send"`
	// the line that goes with the text, as it goes out: show it above Send
	Attached string `json:"attached"`
	// put Draft in the field each time DraftVersion rises: it was sent, or restored
	Draft        string `json:"draft"`
	DraftVersion int64  `json:"draft_version"`
}

type sidecarSupportFormState struct {
	step    string
	errorId string
	offline bool
	// a SidecarAppHostSnapshot.HelpReasonId
	reasonId string
	hasText  bool

	draft        string
	draftVersion int64
	sentAtMillis int64
}

func (self *sidecarSupportFormState) canSend() bool {
	return self.hasText && !self.offline && self.step != SidecarSupportFormSending
}

func (self *sidecarSupportFormState) setDraft(text string) {
	self.draft = text
	self.draftVersion += 1
	self.hasText = strings.TrimSpace(text) != ""
}

// Where the form's message goes, and whose it is. Safe for concurrent use.
type sidecarSupportFormSource interface {
	// who is signed in, "" while nothing says it
	personId() string
	send(ctx context.Context, text string) error
}

// The controller. Safe for concurrent use.
type SidecarSupportFormViewController struct {
	*sidecarView[sidecarSupportFormState]
	source     sidecarSupportFormSource
	appVersion string

	typedLock sync.Mutex
	typed     string
	// what the conversation's Save held besides the text, which goes back with it
	kept sidecarSupportSaved

	sends sidecarViewSends
}

// Support's form for whoever is signed in to this Api, whatever their Sidecar's state. appVersion is the app's own, as
// its About page shows it. Close it with the page.
func (self *Api) OpenSidecarSupportFormViewController(appVersion string) *SidecarSupportFormViewController {
	return newSidecarSupportFormViewController(self.ctx, newSidecarSupportFormMember(self), &sidecarSupportFormApi{api: self}, appVersion)
}

func newSidecarSupportFormViewController(
	ctx context.Context,
	member sidecarViewMember,
	source sidecarSupportFormSource,
	appVersion string,
) *SidecarSupportFormViewController {
	if appVersion = clientEventAppVersion(appVersion); appVersion == "" {
		appVersion = sidecarSupportFormUnknown
	}
	self := &SidecarSupportFormViewController{source: source, appVersion: appVersion}
	opening := sidecarSupportFormState{step: SidecarSupportFormWriting, reasonId: sidecarSupportFormUnknown}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opening, sidecarViewHooks[sidecarSupportFormState]{
		member: member,
		left:   func(state *sidecarSupportFormState) { self.keep(sidecarSupportSaved{}, "") },
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarSupportFormViewController) AddListener(listener SidecarSupportFormViewListener) Sub {
	return self.listen(listener.SupportFormChanged)
}

// Why there is no Sidecar: SidecarAppHostSnapshot.HelpReasonId, at each change of it. Anything that isn't an id goes
// out as "unknown", so no text of an error can.
func (self *SidecarSupportFormViewController) SetReason(helpReasonId string) {
	if !isSidecarReasonId(helpReasonId) {
		helpReasonId = sidecarSupportFormUnknown
	}
	self.do(func() {
		self.change(func(state *sidecarSupportFormState) { state.reasonId = helpReasonId })
	})
}

func isSidecarReasonId(id string) bool {
	return id != "" && len(id) <= sidecarSupportFormReasonMaxLength && !strings.ContainsFunc(id, func(c rune) bool {
		return !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_')
	})
}

// Whether the phone has no network at all, as the OS says it.
func (self *SidecarSupportFormViewController) SetOffline(offline bool) {
	self.do(func() {
		self.change(func(state *sidecarSupportFormState) { state.offline = offline })
	})
}

// What is in the app's field, at each change of it. While a message is on its way the field holds still, and this does
// nothing.
func (self *SidecarSupportFormViewController) SetDraft(text string) {
	if !self.checkMember() || self.current().step == SidecarSupportFormSending {
		return
	}
	self.setTyped(text)
	self.do(func() {
		self.change(func(state *sidecarSupportFormState) {
			state.hasText = strings.TrimSpace(text) != ""
			if state.hasText {
				state.step = SidecarSupportFormWriting
			}
			state.errorId = SidecarSupportFormErrorNone
		})
	})
}

// Sends what is in the field, with Attached under it.
func (self *SidecarSupportFormViewController) Send() {
	self.do(func() {
		state := self.current()
		text := self.typedNow()
		if !state.canSend() || strings.TrimSpace(text) == "" {
			return
		}
		message := text + "\n\n" + self.attached(state)
		self.change(func(state *sidecarSupportFormState) {
			state.step, state.errorId, state.sentAtMillis = SidecarSupportFormSending, SidecarSupportFormErrorNone, time.Now().UnixMilli()
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.send(ctx, message)
		}, func(sent bool, err error) {
			self.sent(err)
		})
	})
}

func (self *SidecarSupportFormViewController) sent(err error) {
	if err == nil {
		self.keep(sidecarSupportSaved{}, "")
	}
	self.change(func(state *sidecarSupportFormState) {
		state.step = SidecarSupportFormWriting
		switch {
		case err == nil:
			state.step = SidecarSupportFormSent
			state.setDraft("")
		case errors.Is(err, errSidecarSupportFormUnanswered):
			state.errorId = SidecarSupportFormErrorUnknown
		default:
			state.errorId = SidecarSupportFormErrorFailed
		}
	})
}

func (self *SidecarSupportFormViewController) attached(state *sidecarSupportFormState) string {
	return "start: " + state.reasonId + ", app: " + sidecarSupportFormPlatform(runtime.GOOS) + " " + self.appVersion
}

// The app of ours that runs on goos, by the name its events have.
func sidecarSupportFormPlatform(goos string) string {
	switch goos {
	case "ios":
		return EventPlatformIos
	case "darwin":
		return EventPlatformMacos
	case "android":
		return EventPlatformAndroid
	case "windows":
		return EventPlatformWindows
	case "linux":
		return EventPlatformLinux
	case "js":
		return EventPlatformWeb
	}
	return sidecarSupportFormUnknown
}

func (self *SidecarSupportFormViewController) typedNow() string {
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	return self.typed
}

func (self *SidecarSupportFormViewController) setTyped(text string) {
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	self.typed = text
}

func (self *SidecarSupportFormViewController) keep(kept sidecarSupportSaved, text string) {
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	self.kept, self.typed = kept, text
}

// The text, with what the conversation had beside it, for Restore of the next controller, this one's or the
// conversation's: "" for none, and where the sign-in doesn't say whose it is. It is the person's own words: keep it only
// with the app's saved state.
func (self *SidecarSupportFormViewController) Save() string {
	if !self.checkMember() {
		return ""
	}
	personId := self.source.personId()
	if personId == "" {
		return ""
	}
	state := self.current()
	saved := func() sidecarSupportSaved {
		self.typedLock.Lock()
		defer self.typedLock.Unlock()
		saved := self.kept
		saved.Text = self.typed
		return saved
	}()
	saved.PersonId, saved.SentAtMillis = personId, 0
	if state.step == SidecarSupportFormSending || state.errorId == SidecarSupportFormErrorUnknown {
		saved.SentAtMillis = state.sentAtMillis
	}
	return saved.encode()
}

// Takes what the last controller's Save answered, or the conversation's, for the same person alone. A message that was
// on its way then may have arrived, and the form says so.
func (self *SidecarSupportFormViewController) Restore(savedJson string) {
	saved := parseSidecarSupportSaved(savedJson)
	if saved == nil || saved.PersonId == "" || saved.PersonId != self.source.personId() {
		return
	}
	self.do(func() {
		if self.typedNow() != "" || self.current().step == SidecarSupportFormSending {
			// the person has begun another
			return
		}
		self.keep(*saved, saved.Text)
		self.change(func(state *sidecarSupportFormState) {
			state.step = SidecarSupportFormWriting
			state.setDraft(saved.Text)
			if 0 < saved.SentAtMillis && state.hasText {
				state.errorId, state.sentAtMillis = SidecarSupportFormErrorUnknown, saved.SentAtMillis
			}
		})
	})
}

// The form now.
func (self *SidecarSupportFormViewController) GetSnapshot() *SidecarSupportFormSnapshot {
	return self.GetSnapshotSince(0)
}

// The whole snapshot, whatever version the app has.
func (self *SidecarSupportFormViewController) GetSnapshotSince(version int64) *SidecarSupportFormSnapshot {
	state, now, _ := self.since(version)
	return &SidecarSupportFormSnapshot{
		Version:      now,
		StateId:      state.step,
		ErrorId:      state.errorId,
		Offline:      state.offline,
		CanSend:      state.canSend(),
		Attached:     self.attached(state),
		Draft:        state.draft,
		DraftVersion: state.draftVersion,
	}
}

// --- the app's Api ---

var errSidecarSupportFormUnanswered = errors.New("no answer came to the message")

type sidecarSupportFormApi struct {
	api *Api
}

// See sidecarSupportFormSource.
func (self *sidecarSupportFormApi) personId() string {
	return sidecarSupportPersonOf(self.api).id()
}

// See sidecarSupportFormSource. The call repeats a request that got no answer under one key, until its deadline.
func (self *sidecarSupportFormApi) send(ctx context.Context, text string) error {
	answered := make(chan error, 1)
	self.api.SendFeedback(FeedbackSendArgsForForm(text, 0, ""), connect.NewApiCallback(func(result *FeedbackSendResult, err error) {
		if err == nil && result == nil {
			err = errSidecarSupportFormUnanswered
		}
		answered <- err
	}))
	select {
	case err := <-answered:
		switch ApiErrorKindFor(err) {
		case ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress:
			return errSidecarSupportFormUnanswered
		}
		return err
	case <-ctx.Done():
		return errSidecarSupportFormUnanswered
	}
}

// The sign-in the form opened for. A renewed credential doesn't end it; another person, another network and a sign-out
// do.
type sidecarSupportFormMember struct {
	api    *Api
	person sidecarSupportPerson

	stateLock sync.Mutex
	left      bool
}

func newSidecarSupportFormMember(api *Api) *sidecarSupportFormMember {
	person := sidecarSupportPersonOf(api)
	return &sidecarSupportFormMember{api: api, person: person, left: person.networkId == ""}
}

// See sidecarViewMember.
func (self *sidecarSupportFormMember) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.left {
		self.left = self.api.ctx.Err() != nil || sidecarSupportPersonOf(self.api) != self.person
	}
	return !self.left
}
