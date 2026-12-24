//go:build !ios_extension && !sidecar_http && !js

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
	Label        string
	Kind         string
	Saved        bool
	CanUseForRun bool
	CanSave      bool
}

// The fields in the exact displayed order.
type SidecarHumanInputFieldList struct {
	exportedList[*SidecarHumanInputField]
}

// Only stand-ins and the exact destination belong in the view. What the agent
// wrote is whole, with every character that a screen would not show written out.
type SidecarHumanInputSnapshot struct {
	// rises at every change, also of what waits behind the request that is shown
	Version int64
	// The request that is shown, "" for none. What the person types belongs to it: the dialog empties its fields when
	// this is another or none, and not when only Version rose.
	RequestId string
	// Rises only when that request itself changes. Submit and Decline take it.
	RequestVersion int64
	// The requests that wait, with the one that is shown. The others come up once it is answered or gone.
	PendingCount int
	// A SidecarHumanInputAnswer* id, "" while there is no request.
	Answer string
	// Answer is here: the dialog has a field for each value and Submit.
	CanSubmit bool
	// The agent's name, "" for one that has none.
	Agent string
	Task  string
	Tool  string
	Call  string
	// How long Call is, for a dialog that has to scroll it: a person who can't see the end learns that there is more.
	CallCharCount int
	// How many characters of Task and Call a screen would not show. They are written out there by their code, such as 202E.
	HiddenCount int
	Tainted     bool
	Destination string
	// A SidecarHumanInputAddress* reason to read Destination twice, "" for none.
	DestinationFlag string
	Provider        string
	Label           string
	Egress          string
	NotAfterMs      int64
	Fields          *SidecarHumanInputFieldList
	// A SidecarHumanInput* reason of the last request that ended without the person's word, "" for none, until the next
	// one comes or DismissEnded.
	EndedReason string
	// why the check did not pass, for SidecarHumanInputNotConfirmed: a SidecarPresenceKey* value, "" where the app's
	// signer does not say
	EndedPresenceId string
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
	// nil where the app's signer does not say how it stands
	signer     sidecarStandingSigner
	brokerLock sync.Mutex
	owner      *sidecar.Sidecar
	identity   *sidecar.SidecarIdentity
	input      *sidecar.HumanInput
	stateLock  sync.Mutex
	queue      []*sidecarInputPrompt
	ended      string
	// the ended check's SidecarPresenceKey* value
	endedPresenceId string
	version         int64
	listeners       *connect.CallbackList[func()]
}

// A platform without a signer has no local answering path.
func newSidecarInputDialogs(ctx context.Context, signer SidecarPresenceSigner) *sidecarInputDialogs {
	if signer == nil {
		return nil
	}
	self := &sidecarInputDialogs{ctx: ctx, listeners: connect.NewCallbackList[func()]()}
	if standing, ok := signer.(sidecarStandingSigner); ok {
		self.signer = standing
	}
	self.check = self.checked(sidecarActCheckOf(signer, SidecarPresenceActPrivateInput, ""))
	return self
}

// The device's check, which comes after the dialog has closed: one that does not pass is said, for nothing was sent.
func (self *sidecarInputDialogs) checked(check sidecar.SidecarPresenceCheck) sidecar.SidecarPresenceCheck {
	return func(countersignedBytes []byte) (*bridge.WebAuthnEvidence, error) {
		evidence, err := check(countersignedBytes)
		if err != nil {
			self.end(SidecarHumanInputNotConfirmed, sidecarPresenceIdOf(err))
		}
		return evidence, err
	}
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

// An optional native capability. A failed enrollment is retryable.
func (self *sdkSidecarHost) HumanInputFor(owner *sidecar.Sidecar) *sidecar.HumanInput {
	dialogs := self.human
	if dialogs == nil || dialogs.ctx.Err() != nil || owner == nil {
		return nil
	}
	identity := owner.Identity()
	if identity == nil {
		return nil
	}
	dialogs.brokerLock.Lock()
	broker := dialogs.input
	if broker != nil && (dialogs.owner != owner || !sameInputDevice(dialogs.identity, identity)) {
		broker = nil
	}
	dialogs.brokerLock.Unlock()
	if broker != nil {
		return broker
	}
	// Opening the private store may perform I/O. Do it outside both locks.
	input, err := owner.NewHumanInputDevice(dialogs.prompt, dialogs.check)
	if err != nil || dialogs.ctx.Err() != nil || !sameInputDevice(identity, owner.Identity()) {
		return nil
	}
	dialogs.brokerLock.Lock()
	defer dialogs.brokerLock.Unlock()
	if dialogs.owner != nil && dialogs.owner != owner {
		return nil
	}
	if dialogs.input == nil || !sameInputDevice(dialogs.identity, identity) {
		dialogs.owner = owner
		dialogs.identity = identity
		dialogs.input = input
	}
	return dialogs.input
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
	if ctx.Err() != nil || self.ctx.Err() != nil {
		return nil, sidecar.ErrHumanInputDeclined
	}
	if self.signer != nil {
		// nobody types a password that this device could not send
		if statusId, _ := self.signer.standing(); statusId == SidecarPresenceKeyLost {
			self.end(SidecarHumanInputNotConfirmed, statusId)
			return nil, sidecar.ErrHumanInputDeclined
		}
	}
	pending := &sidecarInputPrompt{ctx: ctx, request: *request, ready: make(chan struct{})}
	pending.request.Fields = slices.Clone(request.Fields)
	self.stateLock.Lock()
	self.queue = append(self.queue, pending)
	self.ended = ""
	self.endedPresenceId = ""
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
	if !pending.sent && index == 0 && self.ctx.Err() == nil {
		// the person had it before them and said nothing to it
		self.ended = SidecarHumanInputWithdrawn
		if time.UnixMilli(request.NotAfterMs).Before(time.Now()) {
			self.ended = SidecarHumanInputExpired
		}
	}
	self.stateLock.Unlock()
	self.notify()
	if answer == nil || self.ctx.Err() != nil || ctx.Err() != nil {
		clearSidecarPrivateInputs(answer)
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

// Open the device's view of private prompts.
func (self *viewControllerManager) OpenSidecarHumanInputViewController(owner *Sidecar) *SidecarHumanInputViewController {
	if owner == nil {
		return nil
	}
	view := owner.OpenHumanInputViewController()
	if view != nil {
		self.openViewController(view)
	}
	return view
}

// Unsupported or paired-only apps never receive a remote input field.
func (self *Sidecar) OpenHumanInputViewController() *SidecarHumanInputViewController {
	view, _ := traceWithReturn(func() *SidecarHumanInputViewController {
		if self.host == nil || self.host.human == nil || self.host.human.ctx.Err() != nil {
			return nil
		}
		return &SidecarHumanInputViewController{source: self.host.human, listeners: connect.NewCallbackList[SidecarHumanInputListener]()}
	})
	return view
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
		view.EndedPresenceId = self.source.endedPresenceId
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
	view.Destination = sidecar.ApprovalUntrustedText(request.Destination.Origin)
	view.Provider = sidecar.ApprovalUntrustedText(request.Destination.Provider)
	view.Label = sidecar.ApprovalUntrustedText(request.Destination.Label)
	view.Egress = sidecar.ApprovalUntrustedText(request.Destination.Egress)
	view.DestinationFlag = request.Destination.Flag()
	for _, field := range request.Fields {
		keep := !field.Saved && field.Kind != "code"
		view.Fields.Add(&SidecarHumanInputField{Kind: field.Kind, Label: sidecar.ApprovalUntrustedText(field.Label), Saved: field.Saved, CanSave: keep, CanUseForRun: keep})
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
				((field.Saved || field.Kind == "code") && answer.Uses[i] != "") {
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
