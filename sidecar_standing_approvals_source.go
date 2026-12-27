//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_standing_approvals_source.go -- the approvals that last, from the member's core or from the daemon that has it
// (sidecar's standing_approvals_list.go). The core decides what stands, and reads it again before it takes one back.

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/urnetwork/sidecar"
)

// The tunables of the source.
type sidecarStandingSourceSettings struct {
	// How often the list is read again while it is shown, for what no event tells of: one that ran out, one taken back on
	// another device, and a program's link or schedule that ended on the program's own page.
	RefreshInterval time.Duration
	ReadTimeout     time.Duration
	// How long an answer to a Take back is waited for. One of a device's access lands in the network's log first.
	TakeBackTimeout time.Duration
}

func defaultSidecarStandingSourceSettings() *sidecarStandingSourceSettings {
	return &sidecarStandingSourceSettings{
		RefreshInterval: 60 * time.Second,
		ReadTimeout:     30 * time.Second,
		TakeBackTimeout: 60 * time.Second,
	}
}

// See sidecarStandingApprovalsSource.
type sidecarStandingApprovalsCoreSource struct {
	owner    *Sidecar
	settings *sidecarStandingSourceSettings
	// the names of the agents that are open here, by their ids
	agentNames func(ctx context.Context) map[string]string
}

func newSidecarStandingApprovalsCoreSource(owner *Sidecar, settings *sidecarStandingSourceSettings) *sidecarStandingApprovalsCoreSource {
	return &sidecarStandingApprovalsCoreSource{owner: owner, settings: settings, agentNames: newSidecarLeftOpenThreads(owner).agentNames}
}

// What the member signed in to api approved that lasts, on this device and on their others. It ends with Close, or with
// the Sidecar.
func (self *Sidecar) OpenStandingApprovalsViewController(api *Api) *SidecarStandingApprovalsViewController {
	return newSidecarStandingApprovalsViewController(self.ctx, newSidecarStandingApprovalsCoreSource(self, defaultSidecarStandingSourceSettings()),
		newSidecarViewMember(self, api), defaultSidecarStandingApprovalsSettings())
}

// The Sidecar's events, as the page hears those that can change the list.
type sidecarStandingHears func()

func (self sidecarStandingHears) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventState, sidecar.SidecarEventApprovalPending, sidecar.SidecarEventGitHosts, sidecar.SidecarEventAssistants:
		self()
	}
}

// See sidecarStandingApprovalsSource.
func (self *sidecarStandingApprovalsCoreSource) follow(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	events := self.owner.AddEventListener(sidecarStandingHears(changed))
	go func() {
		ticker := time.NewTicker(self.settings.RefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				changed()
			}
		}
	}()
	return newSub(func() {
		cancel()
		events.Close()
	})
}

// See sidecarStandingApprovalsSource.
func (self *sidecarStandingApprovalsCoreSource) read(ctx context.Context) (*sidecarStandingReading, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	var reading *sidecar.StandingApprovalsReading
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		var approvals *sidecar.StandingApprovals
		if approvals, err = core.StandingApprovals(); err == nil {
			reading, err = approvals.Read(ctx)
		}
	case remote != nil:
		var reply *sidecar.DaemonStandingApprovalsReply
		reply, err = sidecarDaemonCall[sidecar.DaemonStandingApprovalsReply](ctx, remote, sidecar.DaemonMethodApprovalsStanding, false, func(network string) any {
			return &sidecar.DaemonStandingApprovalsParams{Network: network}
		})
		if err == nil {
			reading = reply.Reading
		}
	default:
		return nil, errSidecarViewUnavailable
	}
	if err != nil {
		return nil, self.readError(err)
	}
	if reading == nil {
		return nil, &sidecarReadError{}
	}
	return sidecarStandingReadingOf(reading, self.agentNames(ctx)), nil
}

// Why the list wasn't read. It is in the logs that the person's devices share, so without a connection it can't be known.
func (self *sidecarStandingApprovalsCoreSource) readError(err error) error {
	switch {
	case sidecarGitMissing(err):
		// a daemon of an earlier version
		return errSidecarViewNotBuilt()
	case errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return errSidecarViewUnavailable
	case errors.Is(err, sidecar.ErrRecordNotReader):
		return &sidecarReadError{state: SidecarReadNotAllowed}
	case self.owner.GetState() == sidecarRemoteStateOffline:
		return &sidecarReadError{offline: true, cause: err}
	}
	return err
}

// See sidecarStandingApprovalsSource.
func (self *sidecarStandingApprovalsCoreSource) takeBack(ctx context.Context, key string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.TakeBackTimeout)
	defer cancel()
	refused, untold, asks := "", false, false
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		var approvals *sidecar.StandingApprovals
		var taken *sidecar.StandingApprovalTakenBack
		if approvals, err = core.StandingApprovals(); err == nil {
			taken, err = approvals.TakeBack(sidecar.WithPersonStart(ctx, sidecar.SidecarActionEgressChange), key, sidecar.SidecarActConfirmed, sidecarStandingCheckOf(ctx, self.owner))
		}
		untold, asks = taken != nil && taken.Untold, taken != nil && taken.AsksId != nil
		if refused = sidecar.StandingApprovalRefusalOf(err); refused != "" {
			err = nil
		}
	case remote != nil:
		var reply *sidecar.DaemonStandingApprovalsReply
		reply, err = sidecarDaemonCall[sidecar.DaemonStandingApprovalsReply](ctx, remote, sidecar.DaemonMethodApprovalsTakeBack, true, func(network string) any {
			return &sidecar.DaemonStandingApprovalsParams{Network: network, Id: key}
		})
		if err == nil {
			if refused = reply.Refused; refused == "" && reply.TakenBack == nil {
				err = errors.New("the daemon didn't say what was taken back")
			}
			untold, asks = reply.TakenBack != nil && reply.TakenBack.Untold, reply.TakenBack != nil && reply.TakenBack.AsksId != nil
		}
	default:
		return SidecarStandingOutcomeDevice, nil
	}
	switch {
	case err != nil:
		return sidecarStandingOutcomeOf(err)
	case refused != "":
		return sidecarStandingRefusedOf(refused), nil
	case asks:
		return SidecarStandingOutcomeAsks, nil
	case untold:
		return SidecarStandingOutcomeDoneUntold, nil
	}
	return SidecarStandingOutcomeDone, nil
}

// What an error of a Take back says for certain. Any other leaves open whether it ended, which the next read settles.
func sidecarStandingOutcomeOf(err error) (string, error) {
	switch sidecarSaveKeyReason(err) {
	case SidecarSaveNoKey:
		return SidecarStandingOutcomeNoKey, nil
	case SidecarSaveNotConfirmed:
		return SidecarStandingOutcomeNotConfirmed, nil
	}
	if errors.Is(err, errSidecarRemoteNotSent) {
		return SidecarStandingOutcomeOffline, nil
	}
	return "", err
}

func sidecarStandingRefusedOf(refused string) string {
	switch refused {
	case sidecar.StandingApprovalRefusedGone:
		return SidecarStandingOutcomeGone
	case sidecar.StandingApprovalRefusedElsewhere:
		return SidecarStandingOutcomeElsewhere
	case sidecar.StandingApprovalRefusedUnread:
		return SidecarStandingOutcomeUnread
	}
	// this device's refusal, and one of a later daemon: nothing changed
	return SidecarStandingOutcomeDevice
}

func sidecarStandingReadingOf(reading *sidecar.StandingApprovalsReading, agentNames map[string]string) *sidecarStandingReading {
	read := &sidecarStandingReading{isCut: reading.More}
	for _, approval := range reading.Approvals {
		if approval == nil || approval.Id == "" {
			// it names nothing that could be taken back, and it isn't left out unsaid
			read.isCut = true
			continue
		}
		row := sidecarStandingRowOf(approval, agentNames)
		switch {
		case !reading.CanTakeBack:
			row.BlockedId = SidecarStandingBlockedDevice
		case approval.AdminEnds:
			row.BlockedId = SidecarStandingBlockedAdmin
		case approval.ApproverEnds:
			row.BlockedId = SidecarStandingBlockedApprover
		case approval.EndsOn != nil:
			row.BlockedId = SidecarStandingBlockedElsewhere
			row.EndsOnDeviceName = sidecarViewLine(approval.EndsOnName)
		}
		read.approvals = append(read.approvals, row)
	}
	for _, ended := range reading.Ended {
		if ended == nil || ended.Approval == nil {
			continue
		}
		row := sidecarStandingRowOf(ended.Approval, agentNames)
		read.ended = append(read.ended, &SidecarStandingApprovalEnded{
			Key:           row.Key + "@" + sidecarStandingIdText(&ended.EndedOn) + "@" + strconv.FormatInt(ended.EndedMs, 10),
			Approval:      row,
			EndedOnId:     sidecarStandingIdText(&ended.EndedOn),
			EndedOnName:   sidecarViewLine(ended.EndedOnName),
			EndedAtMillis: ended.EndedMs,
		})
	}
	for _, kind := range reading.Unread {
		read.unreadKindIds = append(read.unreadKindIds, string(kind))
	}
	return read
}

func sidecarStandingRowOf(approval *sidecar.StandingApproval, agentNames map[string]string) *SidecarStandingApproval {
	agentId, forAgentId := sidecarStandingIdText(approval.AgentId), sidecarStandingIdText(approval.ForAgentId)
	row := &SidecarStandingApproval{
		Key:                  approval.Id,
		KindId:               string(approval.Kind),
		GroupId:              sidecarStandingGroupOf(string(approval.Kind)),
		Name:                 sidecarViewLine(approval.Name),
		HostName:             sidecarViewLine(approval.Host),
		ActionId:             approval.Action,
		ProgramId:            sidecarStandingIdText(approval.ProgramId),
		DeviceId:             sidecarStandingIdText(&approval.SidecarId),
		DeviceName:           sidecarViewLine(approval.SidecarName),
		TargetDeviceId:       sidecarStandingIdText(approval.TargetId),
		TargetDeviceName:     sidecarViewLine(approval.TargetName),
		NetworkId:            sidecarStandingIdText(approval.NetworkId),
		AgentId:              agentId,
		AgentName:            sidecarViewLine(agentNames[agentId]),
		RunId:                sidecarStandingIdText(approval.RunId),
		ForAgentId:           forAgentId,
		ForAgentName:         sidecarViewLine(agentNames[forAgentId]),
		PeriodId:             approval.Period,
		EgressModeId:         approval.EgressMode,
		Tainted:              approval.Tainted,
		ApprovedOnDeviceId:   sidecarStandingIdText(approval.ApprovedOn),
		ApprovedOnDeviceName: sidecarViewLine(approval.ApprovedOnName),
		ApprovedAtMillis:     approval.ApprovedMs,
		// a key on the computer that asked is what the presence channel is
		ApprovedWithOwnKey: approval.Channel == sidecarStandingPresenceChannel && approval.ApprovedOn != nil && *approval.ApprovedOn == approval.SidecarId,
		ExpiresAtMillis:    approval.ExpiresMs,
		UseCount:           int64(approval.Uses),
		UseLeftCount:       int64(approval.UsesLeft),
		CloudComputers:     approval.CloudComputers,
	}
	if use := approval.Assistant; use != nil {
		row.ReadsFiles, row.ReadsMail = use.Lets(sidecar.AssistantAreaFiles, false), use.Lets(sidecar.AssistantAreaMail, false)
		row.ReadsSessions, row.ReadsNetwork = use.Lets(sidecar.AssistantAreaSessions, false), use.Lets(sidecar.AssistantAreaNetwork, false)
		row.MayChange, row.AssistantSite = use.Change, sidecarViewLine(use.Site)
	}
	return row
}

// The channel of a yes given with the key that a computer holds for its own requests.
const sidecarStandingPresenceChannel = "presence"

// "" for none.
func sidecarStandingIdText(id *sidecar.Id) string {
	if id == nil || *id == (sidecar.Id{}) {
		return ""
	}
	return id.String()
}
