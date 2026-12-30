//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// T42. A secure local dialog and a host-owned queue. No response, proof
// or entered buffer goes through a model, ordinary UI event, or RPC.
package sdk

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Why a request ended with nothing sent (SidecarHumanInputSnapshot.EndedReason). Keep these untyped so gomobile exports
// them on every app platform.
const (
	// the device's own check did not pass
	SidecarHumanInputNotConfirmed = "not_confirmed"
	SidecarHumanInputExpired      = "expired"
	// the run ended, or its call changed
	SidecarHumanInputWithdrawn = "withdrawn"
)

// Why an address needs a second look (SidecarHumanInputSnapshot.DestinationFlag; COMPUTE 37.15). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarHumanInputAddressPlainHttp = "plain_http"
	// no address with a scheme and a host that this device can read
	SidecarHumanInputAddressUnreadable = "unreadable"
	// letters of another alphabet
	SidecarHumanInputAddressPunycode  = "punycode"
	SidecarHumanInputAddressLookalike = "lookalike"
	// also a name that a browser reads as a number
	SidecarHumanInputAddressIp = "ip_address"
)

// Whether a request can be answered where it is shown (SidecarHumanInputSnapshot.Answer). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarHumanInputAnswerHere = "here"
	// This device can't check that the person is there, so the dialog has no field, only Cancel.
	SidecarHumanInputAnswerUnavailable = "unavailable"
)

// One ordered field. Saved references take only a confirmation.
type SidecarHumanInputField struct {
	Label        string `json:"label"`
	Kind         string `json:"kind"`
	Saved        bool   `json:"saved"`
	CanUseForRun bool   `json:"can_use_for_run"`
	CanSave      bool   `json:"can_save"`
	// The person has a value of this name saved for this address, "" for none, and it is not used here: the dialog says
	// so as it asks for a new one. An address equal to Destination is another connection to it.
	SavedFor string `json:"saved_for"`
}

// The fields in the exact displayed order.
type SidecarHumanInputFieldList struct {
	exportedList[*SidecarHumanInputField]
}

// Only stand-ins and the exact destination belong in the view. What the agent
// wrote is whole, with every character that a screen would not show written out.
type SidecarHumanInputSnapshot struct {
	// rises at every change, also of what waits behind the request that is shown
	Version int64 `json:"version"`
	// The request that is shown, "" for none. What the person types belongs to it: the dialog empties its fields when
	// this is another or none, and not when only Version rose.
	RequestId string `json:"request_id"`
	// Rises only when that request itself changes. Submit and Decline take it.
	RequestVersion int64 `json:"request_version"`
	// The requests that wait, with the one that is shown. The others come up once it is answered or gone.
	PendingCount int `json:"pending_count"`
	// A SidecarHumanInputAnswer* id, "" while there is no request.
	Answer string `json:"answer"`
	// Answer is here: the dialog has a field for each value and Submit.
	CanSubmit bool `json:"can_submit"`
	// The agent's name, "" for one that has none.
	Agent string `json:"agent"`
	Task  string `json:"task"`
	Tool  string `json:"tool"`
	Call  string `json:"call"`
	// How long Call is, for a dialog that has to scroll it: a person who can't see the end learns that there is more.
	CallCharCount int `json:"call_char_count"`
	// How many characters of Task and Call a screen would not show. They are written out there by their code, such as 202E.
	HiddenCount int    `json:"hidden_count"`
	Tainted     bool   `json:"tainted"`
	Destination string `json:"destination"`
	// A SidecarHumanInputAddress* reason to read Destination twice, "" for none.
	DestinationFlag string `json:"destination_flag"`
	Provider        string `json:"provider"`
	Label           string `json:"label"`
	Egress          string `json:"egress"`
	// The well-known domain that Destination's host can be taken for, "" for none. DestinationFlag is a lookalike's then.
	Resembles string `json:"resembles"`
	// The command runs in an enclave. The dialog says before Submit that what it stores stays there, where the person's
	// agents can use and read it (DESIGN-COMPUTE §37.16).
	InEnclave  bool                        `json:"in_enclave"`
	NotAfterMs int64                       `json:"not_after_ms"`
	Fields     *SidecarHumanInputFieldList `json:"fields"`
	// The device's own check did not pass on the last Submit: nothing was sent, and this is the same request again
	// (DESIGN-COMPUTE §37.15). The dialog says so.
	Unverified bool `json:"unverified"`
	// A SidecarHumanInput* reason of the last request that ended without the person's word, "" for none, until the next
	// one comes or DismissEnded.
	EndedReason string `json:"ended_reason"`
	// why the check did not pass, for SidecarHumanInputNotConfirmed and with Unverified: a SidecarPresenceKey* value, "" where the app's
	// signer does not say
	EndedPresenceId string `json:"ended_presence_id"`
}

// The app re-reads the snapshot on a change.
type SidecarHumanInputListener interface{ HumanInputChanged() }

// A short-lived, write-only transfer from secure platform fields.
// Close or Submit consumes all buffers. It exposes no getter.
type SidecarPrivateInputs struct {
	stateLock sync.Mutex
	answer    *sidecar.HumanInputAnswer
}

// Create one transfer on Submit and close it in the same platform action.
func NewSidecarPrivateInputs() *SidecarPrivateInputs {
	return &SidecarPrivateInputs{answer: &sidecar.HumanInputAnswer{}}
}

// The caller clears its own bytes. A saved reference supplies no value.
func (self *SidecarPrivateInputs) Add(value []byte, useForRun bool, save bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.answer == nil || (useForRun && save) || len(value) > sidecar.DefaultHumanInputSettings().ValueByteCount {
		return sidecar.ErrHumanInputField
	}
	use := ""
	if useForRun {
		use = sidecar.HumanInputUseRun
	}
	if save {
		use = sidecar.HumanInputSave
	}
	self.answer.Values = append(self.answer.Values, bytes.Clone(value))
	self.answer.Uses = append(self.answer.Uses, use)
	return nil
}

// Transfer ownership exactly once.
func (self *SidecarPrivateInputs) take() *sidecar.HumanInputAnswer {
	if self == nil {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	answer := self.answer
	self.answer = nil
	return answer
}

// Retire a partial or rejected transfer.
func (self *SidecarPrivateInputs) Close() { clearSidecarPrivateInputs(self.take()) }

// A failed handoff must discard its private copies.
func clearSidecarPrivateInputs(answer *sidecar.HumanInputAnswer) {
	if answer != nil {
		for _, value := range answer.Values {
			clear(value)
		}
	}
}

// Only the waiting broker owns the response.
type sidecarInputPrompt struct {
	ctx     context.Context
	request sidecar.HumanInputRequest
	ready   chan struct{}
	answer  *sidecar.HumanInputAnswer
	sent    bool
}

// The broker is initialized on first use after enrollment. Reopening a
// screen leaves parked requests intact.
type sidecarInputDialogs struct {
	ctx   context.Context
	check sidecar.SidecarPresenceCheck
	// why the app's own key can't sign now, "" where it can; nil where the app does not say
	lost func() string
	// the app is a computer's, whose own unlock may confirm
	desktop    bool
	brokerLock sync.Mutex
	owner      *sidecar.Sidecar
	identity   *sidecar.SidecarIdentity
	input      *sidecar.HumanInput
	// keeps input's runs from ending with ctx
	keepRuns  func() bool
	stateLock sync.Mutex
	queue     []*sidecarInputPrompt
	// the one the person answered last, whose check comes after its dialog has closed
	answered *sidecarInputPrompt
	ended    string
	// the last failed check's SidecarPresenceKey* value
	endedPresenceId string
	version         int64
	listeners       *connect.CallbackList[func()]
}

// The dialogs of one device, whose check is its own.
func newSidecarInputDialogsOf(ctx context.Context, check sidecar.SidecarPresenceCheck) *sidecarInputDialogs {
	self := &sidecarInputDialogs{ctx: ctx, listeners: connect.NewCallbackList[func()]()}
	self.check = self.checked(check)
	return self
}

// The device's check, which comes after the dialog has closed. One that does not pass is said, for nothing was sent:
// with the request itself, which the core asks again at once, and as its end where it is not asked again.
func (self *sidecarInputDialogs) checked(check sidecar.SidecarPresenceCheck) sidecar.SidecarPresenceCheck {
	return func(countersignedBytes []byte) (*bridge.WebAuthnEvidence, error) {
		evidence, err := check(countersignedBytes)
		if err != nil && !self.comesAgain(sidecarPresenceIdOf(err)) {
			self.end(SidecarHumanInputNotConfirmed, sidecarPresenceIdOf(err))
		}
		return evidence, err
	}
}

// Whether the core asks again for what the person just answered, whose check did not pass for presenceId.
func (self *sidecarInputDialogs) comesAgain(presenceId string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	answered := self.answered
	if answered == nil || answered.ctx.Err() != nil || answered.request.NotAfterMs <= time.Now().UnixMilli() {
		return false
	}
	self.answered = nil
	self.endedPresenceId = presenceId
	return true
}

// Says why the last request ended.
func (self *sidecarInputDialogs) end(reason string, presenceId string) {
	self.stateLock.Lock()
	self.ended = reason
	self.endedPresenceId = presenceId
	self.version++
	self.stateLock.Unlock()
	self.notify()
}

// The broker of owner's requests, nil where it can't be made now. A failed enrollment is retryable. One broker lasts as
// long as the device's enrollment and ctx do: their end erases what its runs kept and withdraws what they still ask.
func (self *sidecarInputDialogs) inputFor(owner *sidecar.Sidecar) *sidecar.HumanInput {
	if self == nil || self.ctx.Err() != nil || owner == nil {
		return nil
	}
	var identity *sidecar.SidecarIdentity
	broker, retired := func() (*sidecar.HumanInput, *sidecar.HumanInput) {
		self.brokerLock.Lock()
		defer self.brokerLock.Unlock()
		// read under the lock, so that no reader of an earlier one retires a later one's broker
		identity = owner.Identity()
		if self.input == nil || self.owner != owner {
			return nil, nil
		}
		if sameInputDevice(self.identity, identity) {
			return self.input, nil
		}
		retired := self.input
		self.keepRuns()
		self.identity, self.input, self.keepRuns = nil, nil, nil
		return nil, retired
	}()
	retired.EndRuns()
	if broker != nil || identity == nil {
		return broker
	}
	// Opening the private store may perform I/O. Do it outside both locks.
	input, err := self.newBroker(owner)
	if err != nil || self.ctx.Err() != nil || !sameInputDevice(identity, owner.Identity()) {
		return nil
	}
	self.brokerLock.Lock()
	defer self.brokerLock.Unlock()
	if self.owner != nil && self.owner != owner {
		return nil
	}
	if self.input == nil {
		self.keepWithLock(owner, identity, input)
	}
	if !sameInputDevice(self.identity, identity) {
		return nil
	}
	return self.input
}

// Makes input the broker of owner's enrollment, until that or ctx ends.
func (self *sidecarInputDialogs) keepWithLock(owner *sidecar.Sidecar, identity *sidecar.SidecarIdentity, input *sidecar.HumanInput) {
	self.owner, self.identity, self.input = owner, identity, input
	self.keepRuns = context.AfterFunc(self.ctx, input.EndRuns)
}

// An unlock, network switch or key replacement cannot confer a previous
// session's run grants on a different owner.
func sameInputDevice(a, b *sidecar.SidecarIdentity) bool {
	return a != nil && b != nil && a.SidecarId == b.SidecarId && a.NetworkId == b.NetworkId &&
		a.Generation == b.Generation && bytes.Equal(a.IdentityPublicKey, b.IdentityPublicKey)
}

// Wake listeners after releasing the queue lock.
func (self *sidecarInputDialogs) notify() {
	for _, callback := range self.listeners.Get() {
		connect.HandleError(callback)
	}
}

// Await the device's own screen without exposing a general reply method.
func (self *sidecarInputDialogs) prompt(ctx context.Context, request *sidecar.HumanInputRequest) (*sidecar.HumanInputAnswer, error) {
	if ctx.Err() != nil {
		return nil, sidecar.ErrHumanInputDeclined
	}
	if self.ctx.Err() != nil {
		return nil, sidecar.ErrHumanInputUnavailable
	}
	if self.lost != nil {
		// nobody types a password that this device could not send
		if presenceId := self.lost(); presenceId != "" {
			self.end(SidecarHumanInputNotConfirmed, presenceId)
			return nil, sidecar.ErrHumanInputNotHere
		}
	}
	pending := &sidecarInputPrompt{ctx: ctx, request: *request, ready: make(chan struct{})}
	pending.request.Fields = slices.Clone(request.Fields)
	self.stateLock.Lock()
	if request.Unverified {
		// the one the person was just answering
		self.queue = slices.Insert(self.queue, 0, pending)
	} else {
		self.queue = append(self.queue, pending)
		self.endedPresenceId = ""
	}
	self.ended = ""
	self.version++
	self.stateLock.Unlock()
	self.notify()
	select {
	case <-pending.ready:
	case <-self.ctx.Done():
	case <-ctx.Done():
	}
	self.stateLock.Lock()
	index := slices.Index(self.queue, pending)
	if index >= 0 {
		self.queue = slices.Delete(self.queue, index, index+1)
	}
	self.version++
	answer := pending.answer
	pending.answer = nil
	if answer != nil {
		self.answered = pending
	}
	if !pending.sent && index == 0 && self.ctx.Err() == nil {
		// the person had it before them and said nothing to it
		self.ended = SidecarHumanInputWithdrawn
		if time.UnixMilli(request.NotAfterMs).Before(time.Now()) {
			self.ended = SidecarHumanInputExpired
		}
	}
	cancelled := pending.sent && answer == nil
	self.stateLock.Unlock()
	self.notify()
	if answer == nil || self.ctx.Err() != nil || ctx.Err() != nil {
		clearSidecarPrivateInputs(answer)
		if self.ctx.Err() != nil && ctx.Err() == nil && !cancelled {
			// the app or the page went, and the person declined nothing
			return nil, sidecar.ErrHumanInputUnavailable
		}
		return nil, sidecar.ErrHumanInputDeclined
	}
	return answer, nil
}

// The request whose turn it is, nil for none.
func (self *sidecarInputDialogs) frontWithLock() *sidecarInputPrompt {
	if len(self.queue) == 0 {
		return nil
	}
	return self.queue[0]
}

// A separate controller owns this screen even when Settings is closed.
type SidecarHumanInputViewController struct {
	source        *sidecarInputDialogs
	stateLock     sync.Mutex
	active        bool
	closed        bool
	version       int64
	sourceVersion int64
	// the request in the dialog, and the version since when it is there as it is, 0 before the first look at the queue
	shown        *sidecarInputPrompt
	shownVersion int64
	disconnect   func()
	listeners    *connect.CallbackList[SidecarHumanInputListener]
}

func newSidecarHumanInputViewController(source *sidecarInputDialogs) *SidecarHumanInputViewController {
	return &SidecarHumanInputViewController{source: source, listeners: connect.NewCallbackList[SidecarHumanInputListener]()}
}

// One callback carries no entered value or request detail.
func (self *SidecarHumanInputViewController) AddListener(listener SidecarHumanInputListener) Sub {
	id := self.listeners.Add(listener)
	return newSub(func() { self.listeners.Remove(id) })
}

// Advance the displayed version at each queue transition.
func (self *SidecarHumanInputViewController) changed() {
	self.stateLock.Lock()
	if !self.active {
		self.stateLock.Unlock()
		return
	}
	self.source.stateLock.Lock()
	self.syncWithLocks()
	self.source.stateLock.Unlock()
	self.stateLock.Unlock()
	for _, listener := range self.listeners.Get() {
		connect.HandleError(listener.HumanInputChanged)
	}
}

// Subscribe before reading so an incoming call cannot disappear.
func (self *SidecarHumanInputViewController) Start() {
	self.stateLock.Lock()
	if self.closed || self.active || self.source.ctx.Err() != nil {
		self.stateLock.Unlock()
		return
	}
	id := self.source.listeners.Add(self.changed)
	self.active = true
	self.disconnect = func() { self.source.listeners.Remove(id) }
	self.stateLock.Unlock()
	self.changed()
}

// Closing the screen without a decision leaves the prompt parked.
func (self *SidecarHumanInputViewController) Stop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.active {
		self.active = false
		self.version++
		self.shown, self.shownVersion = nil, 0
		self.disconnect()
		self.disconnect = nil
	}
}

// Retire this view only.
func (self *SidecarHumanInputViewController) Close() {
	self.stateLock.Lock()
	self.closed = true
	self.stateLock.Unlock()
	self.Stop()
}

// Takes what the queue holds now. The controller and queue locks are held in that order. A request that is still in
// front keeps its version, so what is typed for it stays good when another one comes or goes behind it.
func (self *SidecarHumanInputViewController) syncWithLocks() {
	if self.sourceVersion == self.source.version && self.shownVersion != 0 {
		return
	}
	self.sourceVersion = self.source.version
	self.version++
	if front := self.source.frontWithLock(); front != self.shown || self.shownVersion == 0 {
		self.shown, self.shownVersion = front, self.version
	}
}

// The request that is shown, nil for none and for one that was answered or ended since. The controller and queue locks
// are held in that order.
func (self *SidecarHumanInputViewController) currentWithLock() *sidecarInputPrompt {
	if !self.active || self.closed || self.source.ctx.Err() != nil {
		return nil
	}
	self.syncWithLocks()
	if self.shown == nil || self.shown.sent || self.shown.ctx.Err() != nil {
		return nil
	}
	return self.shown
}

// Every read constructs new display fields. Mutating a native row cannot
// modify the original request.
func (self *SidecarHumanInputViewController) GetSnapshot() *SidecarHumanInputSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.source.stateLock.Lock()
	defer self.source.stateLock.Unlock()
	prompt := self.currentWithLock()
	view := &SidecarHumanInputSnapshot{Version: self.version, Fields: &SidecarHumanInputFieldList{}}
	if self.active && self.source.ctx.Err() == nil {
		view.EndedReason = self.source.ended
		if view.EndedReason != "" {
			view.EndedPresenceId = self.source.endedPresenceId
		}
	}
	if prompt == nil {
		return view
	}
	request := prompt.request
	view.RequestId, view.RequestVersion = request.RequestId.String(), self.shownVersion
	view.PendingCount = len(self.source.queue)
	view.Agent = sidecar.ApprovalUntrustedText(request.AgentName)
	view.Task = sidecarAskedText(request.Task)
	view.Tool = request.Tool
	view.Call = sidecarExactText(request.Call)
	view.CallCharCount = utf8.RuneCountInString(view.Call)
	// what the task's own spelling needs is still in it, and not written out
	view.HiddenCount = sidecarHumanInputHiddenCount(strings.TrimSpace(request.Task)) - sidecarHumanInputHiddenCount(view.Task) +
		sidecarHumanInputHiddenCount(request.Call) - strings.Count(request.Call, "\n")
	view.Tainted = request.Tainted
	view.NotAfterMs = request.NotAfterMs
	view.Unverified = request.Unverified
	if request.Unverified {
		view.EndedPresenceId = self.source.endedPresenceId
	}
	view.Destination = sidecar.ApprovalUntrustedText(request.Destination.Origin)
	view.Provider = sidecar.ApprovalUntrustedText(request.Destination.Provider)
	view.Label = sidecar.ApprovalUntrustedText(request.Destination.Label)
	view.Egress = sidecar.ApprovalUntrustedText(request.Destination.Egress)
	view.DestinationFlag = request.Destination.Flag()
	view.Resembles = request.Resembles
	if view.DestinationFlag == "" && request.Resembles != "" {
		view.DestinationFlag = SidecarHumanInputAddressLookalike
	}
	view.InEnclave = request.Destination.EnclaveId != (sidecar.Id{})
	for _, field := range request.Fields {
		shown := &SidecarHumanInputField{Kind: field.Kind, Label: sidecar.ApprovalUntrustedText(field.Label), Saved: field.Saved, CanSave: request.CanSave(field), CanUseForRun: request.CanUseForRun(field)}
		if !field.Saved {
			shown.SavedFor = sidecar.ApprovalUntrustedText(request.SavedFor[field.Label])
		}
		view.Fields.Add(shown)
	}
	view.Answer = SidecarHumanInputAnswerHere
	if request.NoPresence {
		view.Answer = SidecarHumanInputAnswerUnavailable
	}
	view.CanSubmit = !request.NoPresence && 0 < len(request.Fields)
	return view
}

// How many of text's characters a screen would not show, its line feeds among them.
func sidecarHumanInputHiddenCount(text string) int {
	count := 0
	for 0 < len(text) {
		_, size := utf8.DecodeRuneInString(text)
		if sidecar.ApprovalUntrustedHidden(text[:size]) {
			count += 1
		}
		text = text[size:]
	}
	return count
}

// Submit only the displayed fields. The broker still requires independent
// device presence after this handoff. requestVersion is the snapshot's
// RequestVersion.
func (self *SidecarHumanInputViewController) Submit(requestVersion int64, input *SidecarPrivateInputs) error {
	answer := input.take()
	if answer == nil {
		return sidecar.ErrHumanInputField
	}
	if err := self.respond(requestVersion, answer); err != nil {
		clearSidecarPrivateInputs(answer)
		return err
	}
	return nil
}

// Cancel this one call. Dismissing the screen uses Stop instead.
func (self *SidecarHumanInputViewController) Decline(requestVersion int64) error {
	return self.respond(requestVersion, nil)
}

// The person read why the last request ended.
func (self *SidecarHumanInputViewController) DismissEnded() {
	self.source.end("", "")
}

// Resolve once under both locks, then the waiting broker retires this
// row and signals the next one.
func (self *SidecarHumanInputViewController) respond(version int64, answer *sidecar.HumanInputAnswer) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.source.stateLock.Lock()
	defer self.source.stateLock.Unlock()
	prompt := self.currentWithLock()
	if prompt == nil || version < self.shownVersion || self.version < version {
		return sidecar.ErrHumanInputUnavailable
	}
	if answer != nil {
		if prompt.request.NoPresence {
			return sidecar.ErrHumanInputUnavailable
		}
		if len(answer.Values) != len(prompt.request.Fields) {
			return sidecar.ErrHumanInputField
		}
		for i, field := range prompt.request.Fields {
			if (field.Saved && len(answer.Values[i]) != 0) || (!field.Saved && len(answer.Values[i]) == 0) ||
				((field.Saved || field.Kind == "code") && answer.Uses[i] != "") ||
				(answer.Uses[i] == sidecar.HumanInputUseRun && !prompt.request.CanUseForRun(field)) ||
				(answer.Uses[i] == sidecar.HumanInputSave && !prompt.request.CanSave(field)) {
				return sidecar.ErrHumanInputField
			}
		}
	}
	prompt.answer = answer
	prompt.sent = true
	self.version++
	close(prompt.ready)
	return nil
}
