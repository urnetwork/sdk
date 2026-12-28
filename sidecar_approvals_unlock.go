//go:build !ios_extension && !js

package sdk

// sidecar_approvals_unlock.go -- approving what this computer's own agent asks
// with the computer's own unlock (owner decisions 1151 and 1269), in ur daemon or in
// the app's own process. The person presses Approve, the system asks them, and one
// answer approves that one request. What lasts and can be taken back goes the same way
// where an approval key is held here (1272, 1277), which the system then asks for as
// well: the core decides which prompts it takes.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

const sidecarControlMethodApprovalsUnlock = "approvals.unlock"

// approvals.unlock's params (the root's approvals_unlock_wire.go).
type sidecarControlApprovalsUnlockParams struct {
	Network    string    `json:"network,omitempty"`
	ApprovalId *Id       `json:"approval_id"`
	Review     string    `json:"review"`
	Selected   *[]uint32 `json:"selected,omitempty"`
	// Each file of a message that the person was shown whole (DaemonApprovalsUnlockParams.FilesShown).
	FilesShown []string `json:"files_shown,omitempty"`
}

// approvals.unlock's reply.
type sidecarControlApprovalsUnlockReply struct {
	Approved bool `json:"approved,omitempty"`
	sidecarControlUnlockRefusal
}

// Why this computer's unlock can't approve what its own agent asks
// (SidecarApprovalItem.UnlockRefusedId).
const (
	// its act lasts, lets somebody in, or covers more than one act, and the person didn't start it here themselves
	SidecarApprovalUnlockRefusedLasting = "not_single"
	// the network's rule takes no approval by an unlock for it
	SidecarApprovalUnlockRefusedPolicy = "policy"
	// this computer can't show it whole
	SidecarApprovalUnlockRefusedUnshown = "unshown"
	// this computer could not read the network's rule for it
	SidecarApprovalUnlockRefusedPolicyUnread = "policy_unread"
)

// The sentence for each. A reason with none here, as that the request asks another person, says nothing: the page says
// whom it asks.
var sidecarApprovalUnlockNotes = map[string]*SidecarApprovalNote{
	SidecarApprovalUnlockRefusedLasting: {Id: SidecarApprovalNoteUnlockLasting,
		Text: "This request lasts or allows more than one act. An unlock on this computer approves that only if you started it here yourself."},
	SidecarApprovalUnlockRefusedPolicy: {Id: SidecarApprovalNoteUnlockPolicy,
		Text: "Your network’s rules don’t accept an unlock on this computer for this request."},
	SidecarApprovalUnlockRefusedPolicyUnread: {Id: SidecarApprovalNoteUnlockPolicyUnread,
		Text: "This computer couldn’t read your network’s rules for this request."},
	SidecarApprovalUnlockRefusedUnshown: {Id: SidecarApprovalNoteUnlockUnshown,
		Text: "This computer can’t show all of this request, so it can’t approve it."},
}

// The sentence for a request that the approval key held here approves in the unlock's place: why, and that the key does.
// It is not to look as if the key went around an unlock that an admin turned off (owner decision 1288).
var sidecarApprovalKeyNotes = map[string]*SidecarApprovalNote{
	SidecarApprovalUnlockRefusedLasting: {Id: SidecarApprovalNoteKeyLasting,
		Text: "This request lasts or allows more than one act. An unlock on this computer approves that only if you started it here yourself. Your approval key on this computer approves this request."},
	SidecarApprovalUnlockRefusedPolicy: {Id: SidecarApprovalNoteKeyPolicy,
		Text: "Your network’s rules don’t accept an unlock on this computer for this request. Your approval key on this computer approves this request."},
}

var sidecarApprovalKeyNote = &SidecarApprovalNote{Id: SidecarApprovalNoteKeyApproves, Text: "Your approval key on this computer approves this request."}

// Says why this computer's unlock can't approve item, before the person tries: where the key held here approves it, among
// what approving does, else where Approve would be, with what they can use. What the page already says stays: a reason of
// its own that the request is not shown whole, and what to do instead.
func (self *SidecarApprovalDetail) addUnlockRefusal(item *SidecarApprovalItem) {
	if item.AsksUnlock {
		if item.AsksKey {
			note := sidecarApprovalKeyNotes[item.UnlockRefusedId]
			if note == nil {
				note = sidecarApprovalKeyNote
			}
			self.Meanings.Add(note.copied())
		}
		return
	}
	note := sidecarApprovalUnlockNotes[item.UnlockRefusedId]
	if note != nil && (item.UnlockRefusedId != SidecarApprovalUnlockRefusedUnshown || self.Reasons.Len() == 0) {
		self.Reasons.Add(note.copied())
	}
	if self.Instead != nil {
		return
	}
	switch {
	case item.InsteadDevice && item.InsteadKey:
		self.Instead = &SidecarApprovalNote{Id: SidecarApprovalNoteInsteadDeviceKey,
			Text: "Approve it on another of your devices, or add an approval key to this computer and approve it here."}
	case item.InsteadDevice:
		self.Instead = &SidecarApprovalNote{Id: SidecarApprovalNoteInsteadDevice, Text: "Approve it on another of your devices."}
	case item.InsteadKey:
		self.Instead = &SidecarApprovalNote{Id: SidecarApprovalNoteInsteadKey,
			Text: "Add an approval key to this computer, then approve it here."}
	default:
		return
	}
	self.Instead.Values = NewSidecarApprovalNoteValueList()
}

// How an app whose own process holds a computer's Sidecar approves what its agent asks.
type sidecarApprovalUnlocker interface {
	// the core's side that lists and denies for it
	host(approver *sidecar.ApprovalApprover) *sidecar.ApprovalApprover
	// approves one request once the person unlocked the computer, or confirmed with its key
	approve(ctx context.Context, approvalId sidecar.Id, review string, selected []uint32, filesShown []string) error
	// ctx for a yes that lets in a device: the person unlocks this computer before anything is signed, unless the log asks
	// for their key, whose answer is the yes then (owner decision 1489)
	lettingIn(ctx context.Context) context.Context
}

// A backend of a computer, which may ask the person there to unlock it before a yes is signed.
type sidecarUnlockAsker interface {
	asksUnlock() bool
}

// See sidecarUnlockAsker: never on a phone, whose key asks.
func (self *sidecarApprovalsCoreBackend) asksUnlock() bool {
	return self.unlocker != nil && self.unlocker() != nil
}

// See sidecarUnlockAsker: ur daemon asks.
func (self *sidecarApprovalsRemoteBackend) asksUnlock() bool {
	return true
}

// err, and for a yes that let in no device, since the person didn't unlock this computer for it, the reason as an app's.
func sidecarLettingInErrOf(err error) error {
	var refusal *sidecar.PersonUnlockRefusal
	if errors.As(err, &refusal) {
		return sidecarApprovalUnlockErrOf(false, string(refusal.Reason), true)
	}
	return err
}

// The same of a daemon's refusal of an act's first call or its second.
func sidecarLettingInRefusalOf(refusal *sidecarControlDeviceRefusal) error {
	if refusal != nil {
		if reason, ok := strings.CutPrefix(refusal.Code, sidecar.HarnessLinkUnlockPrefix); ok {
			return sidecarApprovalUnlockErrOf(false, reason, true)
		}
	}
	return sidecarDeviceRefusalErrOf(refusal)
}

// Takes what the core says of approving item with an unlock, or with the approval key held here.
func (self *SidecarApprovalItem) setUnlock(review string, code string, refusedId string, instead []string) {
	self.review = review
	self.AsksUnlock = review != "" && self.Decisions.Contains(SidecarDecisionApprove)
	if self.AsksUnlock {
		self.Code = sidecarShownText(code)
		self.AsksKey = self.Channel == sidecarApprovalPresenceChannel
	}
	if refusedId != "" {
		self.UnlockRefusedId = refusedId
		self.InsteadDevice = slices.Contains(instead, "device")
		self.InsteadKey = slices.Contains(instead, "presence")
	}
}

// The bound of an approval in which the system may ask the person twice: for the
// computer's unlock, and for a key.
func (self *SidecarApprovals) approveTimeout() time.Duration {
	return self.settings.CallTimeout + 2*self.settings.UnlockTimeout
}

// The bound of decision on an item: an approval's on a computer, where the person may be asked first, else a call's.
func (self *SidecarApprovals) decideTimeout(decision string) time.Duration {
	if asker, ok := self.backend.(sidecarUnlockAsker); ok && decision == SidecarDecisionApprove && asker.asksUnlock() {
		return self.approveTimeout()
	}
	return self.settings.CallTimeout
}

// What an approval that ended comes to, nil for one that was signed. sameNetwork is
// whether the network whose keys are lost, for that reason, is the app's own.
func sidecarApprovalUnlockErrOf(approved bool, refused string, sameNetwork bool) error {
	switch refused {
	case "":
		if approved {
			return nil
		}
	case "gone":
		return errSidecarApprovalUnknown
	case "changed":
		return sidecar.ErrApprovalNotShown
	case "not_own", SidecarApprovalUnlockRefusedLasting, SidecarApprovalUnlockRefusedPolicy, SidecarApprovalUnlockRefusedUnshown,
		SidecarApprovalUnlockRefusedPolicyUnread:
		return errSidecarApprovalDecision
	}
	id, ok := sidecarUnlockIds[refused]
	if !ok {
		id = SidecarUnlockFailed
	}
	if id == SidecarUnlockKeysLost && !sameNetwork {
		id = SidecarUnlockKeysLostOther
	}
	return &sidecarApprovalUnlockError{id: id}
}

// Has ur daemon ask the person and approve item. The prompt stands for minutes, so the
// call has a session of its own: the app's other calls go on meanwhile, and one that is
// given up closes the session, which takes the prompt off the screen.
func (self *sidecarApprovalsRemoteBackend) approveUnlocking(ctx context.Context, item *SidecarApprovalItem, selected []uint32) error {
	params := &sidecarControlApprovalsUnlockParams{Network: self.network(), ApprovalId: item.ApprovalId, Review: item.review, FilesShown: item.filesShown}
	if selected != nil {
		params.Selected = &selected
	}
	reply := &sidecarControlApprovalsUnlockReply{}
	remote, ok := self.remote.(*sidecarRemoteBackend)
	if !ok {
		return errSidecarApprovalsUnavailable
	}
	if err := remote.callOnOwnSession(ctx, sidecarControlMethodApprovalsUnlock, params, reply); err != nil {
		return err
	}
	lost := reply.LostNetworkId
	return sidecarApprovalUnlockErrOf(reply.Approved, reply.Refused, lost != nil && strings.EqualFold(lost.String(), params.Network))
}

// Calls a method that has ur ask the person, on a session of its own until ctx ends.
func (self *sidecarRemoteBackend) callOnOwnSession(ctx context.Context, method string, params any, reply any) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// a close of the app's Sidecar ends the prompt too
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	channel, err := self.dialOwn(ctx)
	if err != nil {
		return errors.Join(errSidecarRemoteOffline, err)
	}
	defer channel.close()
	return channel.call(ctx, method, params, true, reply)
}
