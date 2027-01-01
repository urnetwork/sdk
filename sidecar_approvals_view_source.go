//go:build !ios_extension && !js

package sdk

// sidecar_approvals_view_source.go -- Pending approvals over one Sidecar, on its
// core or its daemon (SidecarApprovals).

import (
	"context"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarApprovalsCoreSource struct {
	owner *Sidecar

	stateLock sync.Mutex
	// what the approvals' own reader last told, until it is taken: the change it
	// tells of is not read twice
	told *sidecarApprovalsPending
}

// Opens Pending approvals for the member signed in to api. It shows nothing once
// they are not.
func (self *Sidecar) OpenApprovalsViewController(api *Api) *SidecarApprovalsViewController {
	return newSidecarApprovalsViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarApprovalsCoreSource{owner: self},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

type sidecarApprovalsHears struct {
	source  *sidecarApprovalsCoreSource
	changed func()
}

func (self *sidecarApprovalsHears) ApprovalsChanged(pending *SidecarApprovalList) {
	self.source.tell(&sidecarApprovalsPending{items: slices.Clone(pending.getAll()), requestsErr: pending.requestsErr})
	self.changed()
}

func (self *sidecarApprovalsCoreSource) tell(pending *sidecarApprovalsPending) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.told = pending
}

func (self *sidecarApprovalsCoreSource) takeTold() *sidecarApprovalsPending {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	told := self.told
	self.told = nil
	return told
}

// See sidecarApprovalsViewSource.
func (self *sidecarApprovalsCoreSource) follow(ctx context.Context, changed func()) {
	self.takeTold()
	if approvals := self.owner.GetApprovals(); approvals != nil {
		context.AfterFunc(ctx, approvals.AddPendingListener(&sidecarApprovalsHears{source: self, changed: changed}).Close)
	}
	// no event tells of an answer that waits for the person's word
	ticks := (&sidecarTeamAgentsCoreSource{owner: self.owner}).every(defaultSidecarTeamAgentsSourceSettings().RefreshInterval, changed)
	context.AfterFunc(ctx, ticks.Close)
}

// See sidecarApprovalsViewSource. What was decided here is left out while the
// core still lists it, but for an answer that the core says has not gone out. A device's name is of this member's own devices; when
// they cannot be read there are no names. With nothing to show while the
// agents' requests couldn't be read, that is the answer, not an empty list.
func (self *sidecarApprovalsCoreSource) pending(ctx context.Context) ([]*sidecarApprovalCard, error) {
	cards, requestsErr, err := self.read(ctx)
	if err == nil && len(cards) == 0 {
		err = requestsErr
	}
	if err != nil {
		return nil, err
	}
	return cards, nil
}

// pending's read, and beside it what kept the agents' requests from it.
func (self *sidecarApprovalsCoreSource) read(ctx context.Context) (cards []*sidecarApprovalCard, requestsErr error, err error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return nil, nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.ReadTimeout)
	defer cancel()
	pending := self.takeTold()
	if pending == nil {
		if pending, _, err = approvals.readItems(ctx); err != nil {
			return nil, nil, err
		}
		approvals.bindDeliveries(pending.items)
	}
	items := slices.DeleteFunc(pending.items, func(item *SidecarApprovalItem) bool {
		return item.ApprovalId != nil && !item.AnswerUnsent && approvals.isDecided(sidecar.Id(item.ApprovalId.id))
	})
	devices, _ := approvals.backend.devices(ctx)
	cards = sidecarApprovalCardsOf(items, sidecarDeviceNamesOf(devices))
	for _, card := range cards {
		if item := card.proof.(*SidecarApprovalItem); item.Kind == SidecarApprovalKindRequest && item.Agent == nil {
			card.answerDevices = sidecarAnswerDevicesOf(devices, item.SidecarId)
		}
	}
	if slices.ContainsFunc(cards, (*sidecarApprovalCard).asksOwnKey) {
		switch statusId := self.owner.ownPresenceId(); statusId {
		case SidecarPresenceKeyNone, SidecarPresenceKeyLost, SidecarPresenceKeyUnsupported:
			for _, card := range cards {
				card.elsewhere(statusId)
			}
		}
	}
	return cards, pending.requestsErr, nil
}

// The channel of what this device's own agent asks: its answer needs the device's presence key beside its signature.
const sidecarApprovalPresenceChannel = "presence"

func (self *sidecarApprovalCard) asksOwnKey() bool {
	item, ok := self.proof.(*SidecarApprovalItem)
	return ok && item.Channel == sidecarApprovalPresenceChannel && !item.AsksUnlock && self.row.CanDecide
}

// Offers nothing of an item that this device can't sign for, for want of a presence key: statusId says why.
func (self *sidecarApprovalCard) elsewhere(statusId string) {
	if !self.asksOwnKey() {
		return
	}
	self.row.ElsewhereId, self.detail.ElsewhereId = statusId, statusId
	self.row.CanDecide = false
	self.detail.CanApprove, self.detail.CanDeny, self.detail.CanRevoke, self.detail.SignOutHintId = false, false, false, SidecarSignOutHintNone
}

// The names of this member's own devices, none where they cannot be read.
func (self *SidecarApprovals) deviceNames(ctx context.Context) map[sidecar.Id]string {
	devices, _ := self.backend.devices(ctx)
	return sidecarDeviceNamesOf(devices)
}

func sidecarDeviceNamesOf(devices []*SidecarDevice) map[sidecar.Id]string {
	names := map[sidecar.Id]string{}
	for _, device := range devices {
		if device != nil && device.SidecarId != nil {
			names[sidecar.Id(device.SidecarId.id)] = sidecarShownText(device.Name)
		}
	}
	return names
}

// See sidecarApprovalsViewSource.
func (self *sidecarApprovalsCoreSource) decide(ctx context.Context, card *sidecarApprovalCard, decision string, eventIndexes []int64) (sidecarApprovalAnswer, error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return sidecarApprovalAnswer{}, &sidecarReadError{state: SidecarReadUnavailable}
	}
	var selected []uint32
	for _, index := range eventIndexes {
		selected = append(selected, uint32(index))
	}
	item := card.proof.(*SidecarApprovalItem)
	if decision == SidecarDecisionMailSession {
		if !card.detail.takes(decision) || !item.MailSession || item.Action != "mail_send" || eventIndexes != nil {
			return sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeChanged}, nil
		}
		selected = []uint32{0}
		decision = SidecarDecisionApprove
	}
	timeout := approvals.decideTimeout(decision)
	if item.AsksUnlock && decision == SidecarDecisionApprove {
		timeout = approvals.approveTimeout()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if card.accessHours != 0 {
		given := *item
		given.accessUntilMillis = sidecarAccessUntil(card.accessHours, time.Now())
		item = &given
	}
	if decision == SidecarDecisionApprove && item.ApprovalId != nil {
		if _, err := approvals.filesShownOf(sidecar.Id(item.ApprovalId.id), item); err != nil {
			return sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeFiles}, nil
		}
	}
	answer := sidecarApprovalAnswerOf(approvals.decideShown(ctx, item, decision, selected))
	if answer.outcomeId == SidecarApprovalsOutcomeLosesFiles && item.ApprovalId != nil && item.SidecarId != nil {
		answer.alarmId, answer.deviceKey = item.ApprovalId.String(), item.SidecarId.String()
	}
	return answer, nil
}

func sidecarApprovalAnswerOf(result *SidecarResult) sidecarApprovalAnswer {
	outcomeId := SidecarApprovalsOutcomeRefused
	switch {
	case result.Ok && strings.HasPrefix(result.Value, sidecarAuthorityPendingPrefix):
		outcomeId = SidecarApprovalsOutcomeCosign
	case result.Ok:
		outcomeId = SidecarApprovalsOutcomeDone
	default:
		switch result.Code {
		case SidecarCodeApprovalUnknown, SidecarCodeApprovalChanged, SidecarCodeApprovalDecided:
			outcomeId = SidecarApprovalsOutcomeChanged
		case SidecarCodeApprovalRetired:
			outcomeId = SidecarApprovalsOutcomeEnded
		case SidecarCodeRevokeCancelled:
			outcomeId = SidecarApprovalsOutcomePresence
		case SidecarCodeRevokeLosesFiles:
			outcomeId = SidecarApprovalsOutcomeLosesFiles
		case SidecarCodeApprovalNotEligible, SidecarCodeApprovalAuthority:
			outcomeId = SidecarApprovalsOutcomeNotHere
		case SidecarCodeUnavailable:
			outcomeId = SidecarApprovalsOutcomeUnknown
		default:
			if SidecarUnlockKindOf(result.Code) != SidecarUnlockKindNone {
				return sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeUnlock, unlockId: result.Code}
			}
		}
	}
	answer := sidecarApprovalAnswer{outcomeId: outcomeId}
	if outcomeId == SidecarApprovalsOutcomePresence {
		answer.presenceId = result.presenceId
	}
	if outcomeId == SidecarApprovalsOutcomeRefused {
		answer.support = sidecarShownText(result.Message)
		switch result.Code {
		case SidecarVaultNotReady, SidecarVaultOtherDevice, SidecarVaultKeyWaiting, SidecarVaultKeyNoDevice,
			SidecarStorageSwitching, SidecarStorageSwitchingWaits:
			answer.reasonId = result.Code
		}
	}
	return answer
}

// The items as they are shown. One with no id, or of an id that two items have,
// takes no decision.
func sidecarApprovalCardsOf(items []*SidecarApprovalItem, names map[sidecar.Id]string) []*sidecarApprovalCard {
	counts := map[sidecar.Id]int{}
	for _, item := range items {
		if item != nil && item.ApprovalId != nil {
			counts[sidecar.Id(item.ApprovalId.id)] += 1
		}
	}
	cards := []*sidecarApprovalCard{}
	keyCounts := map[string]int{}
	for _, item := range items {
		if item == nil {
			continue
		}
		card := sidecarApprovalCardOf(item, names)
		keyCounts[card.row.Key] += 1
		if keyCount := keyCounts[card.row.Key]; 1 < keyCount {
			card.row.Key += ":" + strconv.Itoa(keyCount)
		}
		card.detail.Key = card.row.Key
		if item.ApprovalId == nil || counts[sidecar.Id(item.ApprovalId.id)] != 1 {
			card.row.CanDecide = false
			card.detail.CanApprove, card.detail.CanDeny, card.detail.CanRevoke, card.detail.SignOutHintId = false, false, false, SidecarSignOutHintNone
		}
		cards = append(cards, card)
	}
	return cards
}

func sidecarApprovalIdText(id *Id) string {
	if id == nil {
		return ""
	}
	return id.String()
}

func sidecarApprovalCardOf(item *SidecarApprovalItem, names map[sidecar.Id]string) *sidecarApprovalCard {
	name := ""
	if item.SidecarId != nil {
		name = names[sidecar.Id(item.SidecarId.id)]
	}
	offers := func(decision string) bool {
		return item.Decisions != nil && item.Decisions.Contains(decision)
	}
	approvalId := sidecarApprovalIdText(item.ApprovalId)
	key := item.Kind + ":" + approvalId
	if approvalId == "" {
		// one this device shows refused
		key += sidecarApprovalIdText(item.SidecarId) + ":" + strconv.FormatInt(item.RaisedMillis, 10)
	}
	detail := SidecarApprovalDetail{
		Key:         key,
		KindId:      item.Kind,
		ActionId:    item.Action,
		MailSession: item.MailSession && item.Action == "mail_send",
		ApprovalId:  approvalId,
		DeviceName:  name,
		DeviceId:    sidecarApprovalIdText(item.SidecarId),
		MemberId:    sidecarApprovalIdText(item.MemberId),

		ClaimedDeviceName:  sidecarShownText(item.ClaimedDeviceName),
		ClaimedMemberEmail: sidecarShownText(item.ClaimedMemberEmail),
		ClaimedMemberMine:  item.ClaimedMemberMine,

		AtMillis:      item.RaisedMillis,
		SafetyNumber:  sidecarSafetyNumberLines(item.SafetyNumber),
		Text:          sidecarShownText(item.Text),
		UseCount:      item.Uses,
		Template:      item.Template,
		RefusedText:   sidecarShownText(item.Refused),
		Retired:       item.Retired,
		Fields:        NewSidecarApprovalFieldList(),
		SupportFields: NewSidecarApprovalFieldList(),
		Reasons:       NewSidecarApprovalNoteList(),
		Warnings:      NewSidecarApprovalNoteList(),
		Meanings:      NewSidecarApprovalNoteList(),
		Flags:         NewStringList(),
		Events:        NewSidecarApprovalEventList(),
		Workers:       NewSidecarApprovalWorkerList(),
		CanApprove:    offers(SidecarDecisionApprove),
		CanDeny:       offers(SidecarDecisionDeny),
		CanRevoke:     offers(SidecarDecisionRevoke),

		AsksUnlock: item.AsksUnlock,
		UnlockCode: item.Code,
		AsksKey:    item.AsksKey,
	}
	if detail.CanRevoke {
		detail.SignOutHintId = item.SignOutHintId
	}
	if (item.Kind == SidecarApprovalKindAdmission || item.Kind == SidecarApprovalKindAdmissionAlarm) && detail.SafetyNumber == "" {
		// a device is let in only by a number the person compared
		detail.CanApprove = false
	}
	if invite := item.Invite; invite != nil {
		detail.setInvited(invite.Email, invite.AdmitRole, invite.MemberStands)
	}
	meanings := []*sidecar.ApprovalNote{}
	if item.Kind == SidecarApprovalKindAdmission {
		meanings = append(meanings, sidecar.ApprovalAdmissionMeaning())
	}
	if item.Browser {
		meanings = append(meanings, sidecar.ApprovalBrowserMeaning())
	}
	recovery := &sidecar.ApprovalRecovery{Kind: item.Kind, StopBy: item.StopBy, Alone: item.Alone, DenyAsksSignature: item.DenyAsksSignature && offers(SidecarDecisionDeny), ActivatesAfterMs: item.ActivatesAfterMillis, Mine: item.ClaimedMemberMine, Refused: item.RecoveryRefused}
	meanings = append(meanings, recovery.Meanings()...)
	if len(meanings) != 0 {
		detail.Meanings = sidecarApprovalNotesOf(meanings, nil)
	}
	detail.addSignsOut(item.signsOut, names)

	card := &sidecarApprovalCard{proof: item, requestSha256: item.RequestSha256}
	if len(item.ProposalId) != 0 {
		detail.addField(SidecarApprovalFieldProposal, hex.EncodeToString(item.ProposalId))
	}
	if item.AccessRequest != nil {
		detail.addAccess(item.AccessRequest)
	}
	if item.Calendar != nil {
		detail.addCalendar(item.Calendar, names)
		for _, event := range detail.Events.getAll() {
			card.eventIndexes = append(card.eventIndexes, event.Index)
		}
	}
	detail.addPage(item.Page, names, item.Refused != "")
	detail.showAgent(item.Agent.copied())
	detail.showFiles(item.Files.copied())
	detail.addUnlockRefusal(item)
	if item.Cleanup != nil {
		detail.AsksPresence = item.Cleanup.Presence
		for _, worker := range item.Cleanup.Workers.getAll() {
			detail.Workers.Add(&SidecarApprovalWorker{
				DeviceId:         sidecarApprovalIdText(worker.SidecarId),
				MemberId:         sidecarApprovalIdText(worker.MemberId),
				AdmittedAtMillis: worker.AdmittedMillis,
				SignatureCount:   int64(worker.Signatures),
			})
		}
	} else if item.Kind == SidecarApprovalKindAdmissionsNearCap {
		// the list a revocation signs could not be shown
		detail.CanRevoke, detail.SignOutHintId = false, SidecarSignOutHintNone
	}
	if events := detail.Events.getAll(); detail.Subject == "" && len(events) != 0 {
		detail.Subject = events[0].Title
	}
	detail.showUnsent(item.AnswerUnsent)
	card.detail = detail
	card.row = detail.row()
	return card
}

func (self *SidecarApprovalDetail) addAccess(request *SidecarAccessRequest) {
	target := request.TargetKind
	switch {
	case request.RepoId != nil:
		target += " " + request.RepoId.String()
	case request.WorkerSidecarId != nil:
		target += " " + request.WorkerSidecarId.String()
	case len(request.SocketToken) != 0:
		target += " " + hex.EncodeToString(request.SocketToken)
	}
	facts := &sidecarApprovalAccessFacts{
		targetText: target, subjectText: sidecarApprovalIdText(request.SubjectId), filedById: request.FiledBy, tainted: request.Tainted,
	}
	if request.TcpPorts != nil {
		for _, port := range request.TcpPorts.getAll() {
			facts.ports = append(facts.ports, strconv.Itoa(port))
		}
	}
	if request.UntrustedText != nil {
		for _, field := range request.UntrustedText.getAll() {
			facts.reasons = append(facts.reasons, field.Value)
		}
	}
	self.showAccess(&SidecarApprovalAccess{
		PersonName:          sidecarViewLine(request.RequesterName),
		DeviceName:          sidecarViewLine(request.RequesterDeviceName),
		TargetKindId:        request.TargetKind,
		ProjectName:         sidecarViewLine(request.RepoName),
		AccessId:            request.Access,
		OneDevice:           !request.SubjectIsMember,
		AskedUntilMillis:    request.GrantExpiresMillis,
		Replaces:            request.StandingAccess != "",
		ReplacesAccessId:    request.StandingAccess,
		ReplacesUntilMillis: request.StandingUntilMillis,
	}, facts)
}

// See sidecarApprovalAnswersSource.
func (self *sidecarApprovalsCoreSource) waitingAnswers(ctx context.Context) ([]*SidecarTeamAgentWaitingAnswer, error) {
	return self.owner.waitingTeamAgentAnswers(ctx)
}
