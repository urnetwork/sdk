//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_approvals_view_source_js.go -- Pending approvals on ur.io, from the core of the page's Worker. This source
// only reads: the page decides through the Worker's own call (approval_decide), by the same approval id, since a
// browser's decision takes a confirmation that the Worker gave and, for this page's own requests, the person's passkey.
// What an item offers here is what that call takes (the core's page_approval_channel.go). The rest is shown, and is
// decided on another device.

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// How often the items are read again for what nothing tells of, such as one that expired. As in the apps.
const sidecarPendingPageRefreshInterval = 60 * time.Second

// See sidecarApprovalsViewSource.
type sidecarApprovalsPageSource struct {
	owner *Sidecar
}

// Opens Pending approvals for the member signed in to api. It shows nothing once they are not.
func (self *Sidecar) OpenApprovalsViewController(api *Api) *SidecarApprovalsViewController {
	return newSidecarApprovalsViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarApprovalsPageSource{owner: self},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// See sidecarApprovalsViewSource. The Worker's own call keeps the logs followed while the page waits on it.
func (self *sidecarApprovalsPageSource) follow(ctx context.Context, changed func()) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return
	}
	context.AfterFunc(ctx, core.AddEventCallback(func(event sidecar.SidecarEvent) {
		if ctx.Err() == nil && slices.Contains(sidecarPendingPageEvents, event.Kind) {
			changed()
		}
	}))
	ticker := time.NewTicker(sidecarPendingPageRefreshInterval)
	defer ticker.Stop()
	for {
		// an invited person's device that asks shows as an event of its own
		self.owner.readTeamJoins(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			changed()
		}
	}
}

var sidecarPendingPageEvents = []sidecar.SidecarEventKind{
	sidecar.SidecarEventState,
	sidecar.SidecarEventApprovalPending,
	sidecar.SidecarEventAdmissionAlarm,
	sidecar.SidecarEventRecoveryRebind,
	sidecar.SidecarEventRecoveryWindow,
	sidecar.SidecarEventRecoveryUnseen,
	sidecar.SidecarEventAdmissionsNearCap,
	sidecar.SidecarEventAccessRequest,
	sidecar.SidecarEventAccessDecided,
	// the line that opens a request can be here now
	sidecar.SidecarEventComputePolicyChanged,
}

// See sidecarApprovalsViewSource. A browser that was let in to read alone is asked nothing by an agent.
func (self *sidecarApprovalsPageSource) pending(ctx context.Context) ([]*sidecarApprovalCard, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	items, err := core.PendingApprovals()
	if err != nil {
		return nil, err
	}
	approver, err := core.ApprovalApprover()
	if err != nil {
		return nil, err
	}
	requests, err := approver.ForHost(sidecar.ApprovalHostAppLocal).Pending(ctx)
	if err != nil && !errors.Is(err, sidecar.ErrRecordNotReader) {
		return nil, err
	}
	names := map[sidecar.Id]string{}
	// without the devices there are no names
	devices, _ := core.Devices()
	for _, device := range devices {
		names[device.SidecarId] = sidecarShownText(device.Name)
	}
	cards := []*sidecarApprovalCard{}
	keyCounts := map[string]int{}
	add := func(card *sidecarApprovalCard) {
		keyCounts[card.detail.Key] += 1
		if keyCount := keyCounts[card.detail.Key]; 1 < keyCount {
			card.detail.Key += ":" + strconv.Itoa(keyCount)
		}
		card.row = card.detail.row()
		cards = append(cards, card)
	}
	claims, signsOut := core.AdmissionClaims(ctx, items), core.AdmissionSignsOut(ctx, items)
	signOuts := core.ApprovalSignOuts(ctx, items)
	for _, item := range items {
		if item != nil {
			card := sidecarPendingPageAuthorityCard(item, names, claims[item.ApprovalId], signOuts[item.ApprovalId])
			card.detail.addSignsOut(signsOut[item.ApprovalId], names)
			add(card)
		}
	}
	for _, request := range requests {
		if request != nil {
			add(sidecarPendingPageRequestCard(request, names))
		}
	}
	for _, request := range core.PendingAccessRequests(ctx) {
		add(sidecarPendingPageAccessCard(request))
	}
	return cards, nil
}

func newSidecarPendingPageDetail(kind string) SidecarApprovalDetail {
	return SidecarApprovalDetail{
		KindId:        kind,
		Fields:        NewSidecarApprovalFieldList(),
		SupportFields: NewSidecarApprovalFieldList(),
		Reasons:       NewSidecarApprovalNoteList(),
		Warnings:      NewSidecarApprovalNoteList(),
		Meanings:      NewSidecarApprovalNoteList(),
		Flags:         NewStringList(),
		Events:        NewSidecarApprovalEventList(),
		Workers:       NewSidecarApprovalWorkerList(),
	}
}

func sidecarPendingPageIdText(id *sidecar.Id) string {
	if id == nil || *id == (sidecar.Id{}) {
		return ""
	}
	return id.String()
}

// What the network asks of an admin. The page decides an admission, the alarm of one and a recovery's, by its channel's
// own card (sidecar's PageApprovalChannel), and lets a device in only by a number the person compared. An older browser devices' cleanup names no device here: its list is a preview of its own.
func sidecarPendingPageAuthorityCard(item *sidecar.SidecarApprovalItem, names map[sidecar.Id]string, claims sidecar.SidecarAdmissionClaims, signOut string) *sidecarApprovalCard {
	detail := newSidecarPendingPageDetail(item.Kind)
	detail.ApprovalId = sidecarPendingPageIdText(&item.ApprovalId)
	detail.Key = item.Kind + ":" + detail.ApprovalId
	detail.DeviceId = sidecarPendingPageIdText(item.SidecarId)
	detail.MemberId = sidecarPendingPageIdText(item.MemberId)
	if item.SidecarId != nil {
		detail.DeviceName = names[*item.SidecarId]
	}
	detail.ClaimedDeviceName = claims.DeviceName
	detail.ClaimedMemberEmail = claims.MemberEmail
	detail.ClaimedMemberMine = claims.MemberMine
	if invite := item.Invite; invite != nil && detail.ClaimedMemberEmail == "" {
		// the person this browser invited, by its own record: the device proved that it has their invite
		detail.ClaimedMemberEmail = invite.Email
	}
	if invite := item.Invite; invite != nil {
		detail.setInvited(invite.Email, sidecarMailRoleWord(invite.AdmitRole), invite.MemberStands)
	}
	detail.AtMillis = item.RaisedAt.UnixMilli()
	detail.SafetyNumber = sidecarSafetyNumberLines(item.SafetyNumber)
	if len(item.ProposalId) != 0 {
		detail.addField(SidecarApprovalFieldProposal, hex.EncodeToString(item.ProposalId))
	}
	meanings := []*sidecar.ApprovalNote{}
	if item.Kind == SidecarApprovalKindAdmission {
		meanings = append(meanings, sidecar.ApprovalAdmissionMeaning())
	}
	if item.Browser {
		meanings = append(meanings, sidecar.ApprovalBrowserMeaning())
	}
	offers := func(decision string) bool { return slices.Contains(item.Decisions, decision) }
	recovery := &sidecar.ApprovalRecovery{Kind: item.Kind, StopBy: item.StopBy, Alone: item.Alone, DenyAsksSignature: item.DenyAsksSignature && offers(sidecarApprovalDeny), ActivatesAfterMs: sidecarMillisOf(item.ActivatesAfter), Mine: claims.MemberMine, Refused: item.Refused}
	meanings = append(meanings, recovery.Meanings()...)
	if len(meanings) != 0 {
		detail.Meanings = sidecarApprovalNotesOf(meanings, nil)
	}

	switch item.Kind {
	case SidecarApprovalKindAdmission, SidecarApprovalKindAdmissionAlarm:
		detail.CanApprove = detail.SafetyNumber != "" && offers(sidecarApprovalApprove)
		detail.CanDeny = offers(sidecarApprovalDeny)
		detail.CanRevoke = offers(sidecarApprovalRevoke)
	case SidecarApprovalKindRecoveryWindow:
		// a person who may not stop it decides nothing of it
		detail.CanDeny = offers(sidecarApprovalDeny)
		detail.CanApprove = detail.CanDeny && offers(sidecarApprovalApprove)
	case SidecarApprovalKindRecoveryRebind, SidecarApprovalKindRecoveryUnseen:
		detail.CanDeny = offers(sidecarApprovalDeny)
		detail.CanRevoke = offers(sidecarApprovalRevoke)
	}
	if detail.CanRevoke {
		detail.SignOutHintId = signOut
	}
	return &sidecarApprovalCard{detail: detail}
}

// What an agent asks. One of this browser's own runs takes its passkey, which the page's own card of it says.
func sidecarPendingPageRequestCard(request *sidecar.SidecarRequestItem, names map[sidecar.Id]string) *sidecarApprovalCard {
	detail := newSidecarPendingPageDetail(SidecarApprovalKindRequest)
	detail.ApprovalId = sidecarPendingPageIdText(&request.ApprovalId)
	// one that this device shows refused has no approval's id
	detail.Key = cmp.Or(detail.ApprovalId, sidecarPendingPageIdText(&request.EntryId))
	detail.Key = detail.KindId + ":" + detail.Key
	detail.RefusedText = sidecarShownText(request.Refused)
	detail.Retired = request.Retired
	card := &sidecarApprovalCard{requestSha256: request.RequestSha256}
	if render := request.Render; render != nil {
		detail.ActionId = render.KindName
		detail.MailSession = render.MailSession && render.KindName == "mail_send"
		detail.DeviceId = sidecarPendingPageIdText(&render.RequesterSidecarId)
		detail.DeviceName = names[render.RequesterSidecarId]
		detail.Text = sidecarShownText(render.Text())
		detail.UseCount = int64(render.Uses)
		detail.Template = render.Template
		if render.Tainted {
			detail.addField(SidecarApprovalFieldTainted, "true")
		}
		signs := request.Channel == protocol.ApprovalChannel_APPROVAL_CHANNEL_DEVICE || request.Channel == protocol.ApprovalChannel_APPROVAL_CHANNEL_PRESENCE
		if signs && detail.ApprovalId != "" {
			detail.CanApprove = slices.Contains(request.Decisions, sidecarApprovalApprove)
			detail.CanDeny = slices.Contains(request.Decisions, sidecarApprovalDeny)
		}
	}
	if request.Calendar != nil {
		detail.addCalendar(sidecarCalendarCardsOf(request.Calendar), names)
		for _, event := range detail.Events.getAll() {
			card.eventIndexes = append(card.eventIndexes, event.Index)
		}
	}
	detail.addPage(sidecarPageApprovalPageOf(request), names, request.Refused != "")
	detail.showAgent(sidecarApprovalAgentOf(request.TeamAgent))
	detail.showFiles(sidecarApprovalFilesOf(request.Files))
	if events := detail.Events.getAll(); detail.Subject == "" && len(events) != 0 {
		detail.Subject = events[0].Title
	}
	detail.showUnsent(request.AnswerUnsent)
	card.detail = detail
	return card
}

// A teammate's request for a repository, which approval_decide takes with the hours that the person chose (Access.Hours).
func sidecarPendingPageAccessCard(request *sidecar.PendingAccessRequest) *sidecarApprovalCard {
	asked := request.Access
	detail := newSidecarPendingPageDetail(SidecarApprovalKindAccessRequest)
	detail.ApprovalId = request.RequestId.String()
	detail.Key = detail.KindId + ":" + detail.ApprovalId
	detail.DeviceId = request.RequesterSidecarId.String()
	detail.MemberId = asked.MemberId
	detail.CanApprove, detail.CanDeny = true, true
	detail.showAccess(&SidecarApprovalAccess{
		PersonName: sidecarViewLine(asked.PersonName), DeviceName: sidecarViewLine(asked.DeviceName),
		TargetKindId: sidecarAccessTargetRepo, ProjectName: sidecarViewLine(asked.ProjectName),
		AccessId: asked.Access, OneDevice: asked.OneDevice, AskedUntilMillis: asked.AskedUntilMillis,
		Replaces: asked.StandsAccess != "", ReplacesAccessId: asked.StandsAccess, ReplacesUntilMillis: asked.StandsUntilMillis,
	}, &sidecarApprovalAccessFacts{
		targetText: sidecarAccessTargetRepo + " " + asked.RepoId, subjectText: asked.Subject, filedById: asked.FiledBy, tainted: asked.Tainted,
		reasons: []string{asked.Reason},
	})
	return &sidecarApprovalCard{detail: detail}
}

// What the core says of a request in words that the app has too; nil for one that this device shows refused.
func sidecarPageApprovalPageOf(request *sidecar.SidecarRequestItem) *SidecarApprovalPage {
	if request.Render == nil {
		return nil
	}
	return sidecarApprovalPageOf(request.Render.Page(), request.Calendar)
}

// See sidecarApprovalsViewSource.
func (self *sidecarApprovalsPageSource) decide(ctx context.Context, card *sidecarApprovalCard, decision string, eventIndexes []int64) (sidecarApprovalAnswer, error) {
	return sidecarApprovalAnswer{}, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarApprovalAnswersSource.
func (self *sidecarApprovalsPageSource) waitingAnswers(ctx context.Context) ([]*SidecarTeamAgentWaitingAnswer, error) {
	return self.owner.waitingTeamAgentAnswers(ctx)
}
