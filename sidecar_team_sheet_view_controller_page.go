//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_sheet_view_controller_page.go -- the key origin's own sheet about who is in the Team (DESIGN-UI.md's TM2;
// DESIGN §7.5, §7.10), for the frame alone (js/page_views.json's frame_only): ur.io's page can neither open this, read it
// nor act on it.
//
//	remove   whose access ends: their role, what the removal signs and ends, by the log that this device verified. The
//	         address is the policy's where it has one (EmailKnown); else ur.io said it, and the sheet says so. A shared
//	         inbox or a project that it takes along is named, and that takes a yes of its own (AsksLoseKeys)
//	suspend  whose access ends at once while they stay in the Team, which a removal that waits offers
//	restore  who gets their access back
//	client   another person's device or proxy, or one of the Team's servers, that is ended. No log has it, so its name is
//	         ur.io's word, and the sheet says so; its id is what is signed
//	invite   whom the person invites, as what, for how long
//	link     the link of the invite made last, a secret: shown and copied here, and gone once the person has it
//
// The page names whom it means and what the person wants, which is a proposal: the core reads the log and refuses what
// this person may not do. Confirm names the digest of all that the sheet showed. It asks for the browser's passkey over
// that, plans it again, signs, and only then has the page send the one request with its sign-in, which never comes here
// (sidecar_team_page_requests.go; sidecar's RemoveMember, SuspendMember, SignMemberAct and MakeMemberInvite). What the server or the page answers lets
// nobody in: that takes the link's secret and an approval (DESIGN §7.5). And every device goes by the signature.
//
// The Team's name is the one in this device's own token. What came of the act is kept for the page
// (sidecar_team_page_acts.go), which draws it once the sheet is gone.

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// What a sheet is about (SidecarTeamSheetSnapshot.KindId).
const (
	SidecarTeamSheetRemove  = "remove"
	SidecarTeamSheetSuspend = "suspend"
	SidecarTeamSheetRestore = "restore"
	SidecarTeamSheetClient  = "client"
	SidecarTeamSheetInvite  = "invite"
	SidecarTeamSheetLink    = "link"
)

// The host whose /c takes an invite, as the apps' links have it.
const sidecarTeamSheetLinkHostName = "ur.io"

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamSheetViewListener interface {
	TeamSheetChanged()
}

// The sheet as it is now.
type SidecarTeamSheetSnapshot struct {
	Version int64 `json:"version"`
	// it was read: before, nothing below counts
	Ready bool `json:"ready"`
	// a SidecarTeamSheet* value, "" where there is nothing to ask or to show
	KindId string `json:"kind_id"`
	// why not: a SidecarTeamError* value
	ErrorId string `json:"error_id"`
	// the Team's own name, "" where the token names none
	NetworkName string `json:"network_name"`
	NetworkId   string `json:"network_id"`

	Email string `json:"email"`
	// the network's access policy gives the person this address; else ur.io's page said it
	EmailKnown bool   `json:"email_known"`
	MemberId   string `json:"member_id"`
	// the role in the log, or the one invited to
	RoleId     string `json:"role_id"`
	ExpireDays int64  `json:"expire_days"`

	// of a removal. The person was let in: else no signature is needed, and the log has no role of theirs
	LetIn            bool  `json:"let_in"`
	SignaturesNeeded int64 `json:"signatures_needed"`
	NeedsOwner       bool  `json:"needs_owner"`
	DeviceCount      int64 `json:"device_count"`
	AgentCount       int64 `json:"agent_count"`
	ProjectCount     int64 `json:"project_count"`
	// of a removal: what may be lost for good with the person's devices, each shown before the yes. Where one of them
	// Holds, AsksLoseKeys: the sheet asks for a yes of its own to that, which SetLosesKeys gives, and Confirm does
	// nothing before
	InboxKeys    *SidecarInboxKeysLossList `json:"inbox_keys"`
	AsksLoseKeys bool                      `json:"asks_lose_keys"`
	LosesKeys    bool                      `json:"loses_keys"`

	// of a client: the id that is signed, and what ur.io calls it, "" for nothing
	ClientId   string `json:"client_id"`
	ClientName string `json:"client_name"`

	// what Confirm names, "" where there is nothing to decide
	Digest string `json:"digest"`
	// the invite's link, for link alone
	Link string `json:"link"`
}

type sidecarTeamSheetState struct {
	shown *SidecarTeamSheetSnapshot
	// the digest of the removal whose lost keys the person said yes to, "" for none
	losesKeysOf string
}

// The controller. Safe for concurrent use.
type SidecarTeamSheetViewController struct {
	*sidecarView[sidecarTeamSheetState]
	source *sidecarTeamAccessPageSource

	kindId     string
	memberId   string
	email      string
	ask        *sidecar.MemberInviteAsk
	clientId   string
	clientName string
	// what the sheet shows stays while it is done: the log changes under it
	confirming atomic.Bool

	// the goroutine's own
	sends sidecarViewSends
	reads sidecarViewAsks
}

// Opens the sheet of kindId: remove, suspend and restore take the person's memberId and the address that the page has of
// them, "" for none; invite takes email, roleId and expireDays; client takes clientId and clientName; link takes nothing.
// Close it with the sheet. nil for ur.io's page, which reads no invite's link and answers no question of the sheet's.
func (self *Sidecar) OpenTeamSheetViewController(
	api *Api, kindId string, memberId string, email string, roleId string, expireDays int64, clientId string, clientName string,
) *SidecarTeamSheetViewController {
	memberId = idTextOf(memberId)
	clientId = idTextOf(clientId)
	if !self.framed {
		return nil
	}
	view := &SidecarTeamSheetViewController{
		source: newSidecarTeamViewSource(self, api), kindId: kindId, memberId: memberId, email: email, clientId: clientId, clientName: sidecarViewLine(clientName),
		ask: &sidecar.MemberInviteAsk{Email: email, Role: sidecar.TeamAccessRoleOf(roleId), ExpireDays: int(min(max(expireDays, 0), 1000))},
	}
	view.sidecarView = newSidecarView(self.ctx, defaultSidecarViewSettings(), sidecarTeamSheetState{}, sidecarViewHooks[sidecarTeamSheetState]{
		member: newSidecarViewPersonMember(self, api),
		left:   func(state *sidecarTeamSheetState) { *state = sidecarTeamSheetState{} },
		start: func() {
			view.keep(view.source.listen(func() { view.do(view.look) }))
			view.keep(sidecarTeamActsOfPage.listen(func() { view.do(view.look) }))
			view.look()
		},
		// the link must not outlive the sheet
		forget: func(state *sidecarTeamSheetState) { state.shown = nil },
	})
	return view
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamSheetViewController) AddListener(listener SidecarTeamSheetViewListener) Sub {
	return self.listen(listener.TeamSheetChanged)
}

func (self *SidecarTeamSheetViewController) look() {
	if self.confirming.Load() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*SidecarTeamSheetSnapshot, error) {
		return self.read(ctx)
	}, func(shown *SidecarTeamSheetSnapshot, err error) {
		if self.confirming.Load() {
			return
		}
		if err != nil {
			refusal := sidecarTeamPagePersonError(err)
			shown = &SidecarTeamSheetSnapshot{Ready: true, ErrorId: refusal.code}
			if self.current().shown == nil {
				// there is nothing to ask, and the page says why
				self.tell(SidecarTeamStepFailed, nil, refusal)
			}
		}
		self.change(func(state *sidecarTeamSheetState) { state.shown = shown })
	})
}

// Has the page say where the act of this sheet stands. A client's end is said by the list that it leaves.
func (self *SidecarTeamSheetViewController) tell(step string, outcome *sidecarTeamRemovalOutcome, refusal *sidecarTeamError) {
	if core, err := self.source.core(); err == nil && self.kindId != SidecarTeamSheetLink && self.kindId != SidecarTeamSheetClient {
		sidecarTeamActsOfPage.say(core, &sidecarTeamPageAct{
			kind: self.kindId, step: step, asked: self.current().shown != nil, memberId: self.memberId, email: self.email, outcome: outcome, err: refusal,
		})
	}
}

// What the sheet says now, from what this device verified and what the person asked for.
func (self *SidecarTeamSheetViewController) read(ctx context.Context) (*SidecarTeamSheetSnapshot, error) {
	core, err := self.source.core()
	if err != nil {
		return nil, err
	}
	identity := core.Identity()
	if identity == nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorSignedOut}
	}
	sheet := &SidecarTeamSheetSnapshot{
		Ready: true, NetworkName: core.TokenNetworkName(), NetworkId: connect.Id(identity.NetworkId).String(), InboxKeys: NewSidecarInboxKeysLossList(),
	}
	invited := func(ask *sidecar.MemberInviteAsk) {
		sheet.KindId, sheet.Email, sheet.RoleId, sheet.ExpireDays = self.kindId, ask.Email, sidecarMailRoleWord(ask.Role), int64(ask.ExpireDays)
	}
	switch self.kindId {
	case SidecarTeamSheetRemove:
		removal, err := sidecarTeamPageRemovalOf(ctx, core, self.memberId, self.email)
		if err != nil {
			return nil, err
		}
		sheet.KindId, sheet.MemberId, sheet.Digest = self.kindId, self.memberId, removal.Digest()
		sheet.Email, sheet.EmailKnown = removal.Address, removal.AddressHeld
		if plan := removal.Plan; plan != nil {
			sheet.LetIn, sheet.RoleId = true, sidecarMailRoleWord(plan.Role)
			sheet.SignaturesNeeded, sheet.NeedsOwner = int64(plan.Signatures), plan.NeedsOwner
			sheet.DeviceCount, sheet.AgentCount, sheet.ProjectCount = int64(len(plan.DeviceIds)), int64(len(plan.AgentIds)), int64(len(plan.ReposRotating))
			losses := sidecarTeamInboxLossesOf(sidecar.InboxKeysAnswersOf(plan.Inboxes))
			sheet.InboxKeys, sheet.AsksLoseKeys = losses.list(), losses.holds()
		}
	case SidecarTeamSheetSuspend, SidecarTeamSheetRestore:
		suspension, err := sidecarTeamPageSuspensionOf(core, self.memberId, self.email, self.kindId == SidecarTeamSheetSuspend)
		if err != nil {
			return nil, err
		}
		sheet.KindId, sheet.MemberId, sheet.Digest = self.kindId, self.memberId, suspension.Digest()
		sheet.Email, sheet.EmailKnown = suspension.Address, suspension.AddressHeld
		sheet.LetIn, sheet.RoleId = true, sidecarMailRoleWord(suspension.Role)
	case SidecarTeamSheetClient:
		subject, digest, err := sidecarTeamPageClientOf(self.clientId, self.clientName)
		if err != nil {
			return nil, err
		}
		if err := core.CheckMemberAct(subject); err != nil {
			return nil, err
		}
		sheet.KindId, sheet.ClientId, sheet.ClientName, sheet.Digest = self.kindId, self.clientId, self.clientName, digest
	case SidecarTeamSheetInvite:
		if err := core.CheckMemberInvite(self.ask); err != nil {
			return nil, err
		}
		invited(self.ask)
		sheet.Digest = self.ask.Digest()
	case SidecarTeamSheetLink:
		unfinished, err := core.MemberInviteUnfinished()
		if err != nil {
			return nil, err
		}
		link, ask := sidecarTeamActsOfPage.heldLink(core)
		if link == "" || ask == nil || unfinished == nil || *unfinished != *ask {
			// none, or one of whoever was signed in before
			return sheet, nil
		}
		invited(ask)
		// the invitation is behind the "#", which no browser sends, and its own "#" is %23 there (Api.teamInviteLink)
		sheet.Link = "https://" + sidecarTeamSheetLinkHostName + "/c#" + strings.Replace(link, "#", "%23", 1)
	}
	return sheet, nil
}

// The person's yes, or its end, to the keys that the removal of digest loses for good.
func (self *SidecarTeamSheetViewController) SetLosesKeys(digest string, loses bool) {
	self.do(func() {
		state := self.current()
		losesKeysOf := ""
		if loses {
			losesKeysOf = digest
		}
		if state.shown == nil || !state.shown.AsksLoseKeys || state.shown.Digest != digest || state.losesKeysOf == losesKeysOf || self.confirming.Load() {
			return
		}
		self.change(func(state *sidecarTeamSheetState) { state.losesKeysOf = losesKeysOf })
	})
}

// Does what the sheet shows, which digest names, once the browser's passkey says yes. It answers when that is over: an
// error where nothing was done, or a part of it is missing.
func (self *SidecarTeamSheetViewController) Confirm(digest string) error {
	shown := self.GetSnapshot()
	switch {
	case digest == "" || shown.Digest != digest:
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case shown.AsksLoseKeys && !shown.LosesKeys:
		return &sidecarTeamError{code: SidecarTeamErrorInboxKeys}
	}
	if !self.confirming.CompareAndSwap(false, true) {
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	self.tell(SidecarTeamStepSending, nil, nil)
	done := make(chan error, 1)
	// once it began it ends with the Worker, and not with the sheet
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
		outcome, err := self.confirm(withSidecarFramePresence(ctx, self.source.owner.pagePresence()), digest, shown.LosesKeys)
		if err == nil {
			self.tell(SidecarTeamStepDone, outcome, nil)
			done <- nil
			return struct{}{}, nil
		}
		refusal := sidecarTeamPagePersonError(err)
		self.confirming.Store(false)
		// it is read again as this is heard
		self.tell(SidecarTeamStepFailed, outcome, refusal)
		done <- refusal
		return struct{}{}, refusal
	}, func(_ struct{}, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			// the person signed out before it began
			select {
			case done <- err:
			default:
			}
		}
	})
	select {
	case err := <-done:
		return err
	case <-self.ownerCtx.Done():
		return errSidecarViewLeft
	}
}

func (self *SidecarTeamSheetViewController) confirm(ctx context.Context, digest string, losesKeys bool) (*sidecarTeamRemovalOutcome, error) {
	core, err := self.source.core()
	if err != nil {
		return nil, err
	}
	switch self.kindId {
	case SidecarTeamSheetRemove:
		return self.source.removeDecided(ctx, core, self.memberId, self.email, digest, losesKeys)
	case SidecarTeamSheetSuspend, SidecarTeamSheetRestore:
		return nil, self.source.suspendDecided(ctx, core, self.memberId, self.email, self.kindId == SidecarTeamSheetSuspend, digest)
	case SidecarTeamSheetClient:
		return nil, self.source.endClientDecided(ctx, core, self.clientId, self.clientName, digest)
	}
	link, err := core.MakeMemberInvite(ctx, self.ask, func(ctx context.Context) (string, time.Time, error) {
		return self.source.requestInvite(ctx, self.ask)
	})
	if err != nil {
		return nil, err
	}
	sidecarTeamActsOfPage.holdLink(core, link, self.ask)
	return nil, nil
}

// The person has the link: it is shown no more, and the invite is finished.
func (self *SidecarTeamSheetViewController) HandedOver() error {
	core, err := self.source.core()
	if err != nil {
		return err
	}
	if self.GetSnapshot().Link == "" {
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	if err := core.MemberInviteHandedOver(); err != nil {
		return sidecarTeamPagePersonError(err)
	}
	sidecarTeamActsOfPage.holdLink(core, "", nil)
	return nil
}

// The snapshot now.
func (self *SidecarTeamSheetViewController) GetSnapshot() *SidecarTeamSheetSnapshot {
	state, version, _ := self.since(0)
	snapshot := SidecarTeamSheetSnapshot{}
	if state.shown != nil {
		snapshot = *state.shown
		snapshot.LosesKeys = snapshot.AsksLoseKeys && state.losesKeysOf == snapshot.Digest
	}
	if snapshot.InboxKeys == nil {
		snapshot.InboxKeys = NewSidecarInboxKeysLossList()
	}
	snapshot.Version = version
	return &snapshot
}
