//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_assistants_source.go -- the page's assistants from the member's core or from the daemon that has it (sidecar's
// assistant_computers.go). The core decides who serves and what stands.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// See sidecarAssistantsSource.
type sidecarAssistantsCoreSource struct {
	owner    *Sidecar
	standing *sidecarStandingApprovalsCoreSource
	settings *sidecarStandingSourceSettings
}

// The assistants outside URnetwork of the member signed in to api, and this computer's switch for them. It ends with Close,
// or with the Sidecar.
func (self *Sidecar) OpenAssistantsViewController(api *Api) *SidecarAssistantsViewController {
	settings := defaultSidecarStandingSourceSettings()
	source := &sidecarAssistantsCoreSource{owner: self, standing: newSidecarStandingApprovalsCoreSource(self, settings), settings: settings}
	return newSidecarAssistantsViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

// See sidecarAssistantsSource. What changes the lasting approvals changes these, and a computer's switch is an event too.
func (self *sidecarAssistantsCoreSource) follow(changed func()) Sub {
	return self.standing.follow(changed)
}

// One call to either backend: act in this process, or the daemon's method.
func (self *sidecarAssistantsCoreSource) call(ctx context.Context, method string, confirmed bool, act func(assistants *sidecar.Assistants) (string, error)) (*sidecar.DaemonAssistantsReply, error) {
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		assistants, err := core.Assistants()
		if err != nil {
			return nil, err
		}
		reply := &sidecar.DaemonAssistantsReply{}
		if act != nil {
			reply.Refused, err = act(assistants)
			return reply, err
		}
		reply.View, err = assistants.View(ctx)
		return reply, err
	case remote != nil:
		return sidecarDaemonCall[sidecar.DaemonAssistantsReply](ctx, remote, method, confirmed, func(network string) any {
			return &sidecar.DaemonAssistantsParams{Network: network}
		})
	}
	return nil, errSidecarViewUnavailable
}

// See sidecarAssistantsSource.
func (self *sidecarAssistantsCoreSource) read(ctx context.Context) (*sidecarAssistantsReading, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	reply, err := self.call(ctx, sidecar.DaemonMethodAssistantsStatus, false, nil)
	if err != nil {
		return nil, self.standing.readError(err)
	}
	if reply.View == nil || reply.View.Here == nil {
		return nil, &sidecarReadError{}
	}
	reading := &sidecarAssistantsReading{here: *sidecarAssistantsHereOf(reply.View.Here), computersUnread: reply.View.Unread}
	for _, computer := range reply.View.Computers {
		if computer == nil {
			continue
		}
		if computer.Here {
			reading.deviceId = sidecarStandingIdText(&computer.SidecarId)
			continue
		}
		reading.computers = append(reading.computers, &SidecarAssistantsComputer{DeviceId: sidecarStandingIdText(&computer.SidecarId),
			DeviceName: sidecarViewLine(computer.Name), Address: sidecarViewLine(computer.Address), OnAtMillis: computer.OnMs})
	}
	standing, err := self.standing.read(ctx)
	if err != nil {
		// this computer's own part stands without it
		reading.assistantsUnread = true
		return reading, nil
	}
	for _, kindId := range standing.unreadKindIds {
		reading.assistantsUnread = reading.assistantsUnread || kindId == SidecarStandingKindAssistant
	}
	for _, approval := range standing.approvals {
		if approval.KindId == SidecarStandingKindAssistant {
			reading.assistants = append(reading.assistants, approval)
		}
	}
	return reading, nil
}

func sidecarAssistantsHereOf(status *sidecar.AssistantServerStatus) *SidecarAssistantsHere {
	here := &SidecarAssistantsHere{RefusalId: string(status.Refusal), Address: sidecarViewLine(status.Address), WaitingCount: int64(status.Waiting)}
	switch {
	case status.Refusal != sidecar.AssistantServes:
		here.StateId = SidecarAssistantsCantServe
	case status.Unread:
		here.StateId, here.CanTurnOn = SidecarAssistantsUnread, true
	case !status.On:
		here.StateId, here.CanTurnOn = SidecarAssistantsOff, true
	case !status.Reachable:
		here.StateId, here.CanTurnOff = SidecarAssistantsConnecting, true
	case time.Now().UnixMilli() < status.WindowEndMs:
		here.StateId, here.WindowEndMillis, here.CanTurnOff = SidecarAssistantsTaking, status.WindowEndMs, true
	default:
		here.StateId, here.CanTurnOff, here.CanConnect = SidecarAssistantsOn, true, true
	}
	return here
}

// See sidecarAssistantsSource.
func (self *sidecarAssistantsCoreSource) turn(ctx context.Context, actId string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.TakeBackTimeout)
	defer cancel()
	method, act := sidecar.DaemonMethodAssistantsConnect, (*sidecar.Assistants).Connect
	switch actId {
	case SidecarAssistantsActTurnOn:
		method, act = sidecar.DaemonMethodAssistantsTurnOn, (*sidecar.Assistants).TurnOn
	case SidecarAssistantsActTurnOff:
		method, act = sidecar.DaemonMethodAssistantsTurnOff, (*sidecar.Assistants).TurnOff
	}
	reply, err := self.call(ctx, method, true, func(assistants *sidecar.Assistants) (string, error) { return act(assistants, ctx) })
	switch {
	case err != nil:
		return "", err
	case reply.Refused == "":
		return "", nil
	case reply.Refused == sidecar.AssistantsRefusedNotKept:
		return SidecarAssistantsNoticeNotKept, nil
	}
	return SidecarAssistantsNoticeRefused, nil
}

// See sidecarAssistantsSource.
func (self *sidecarAssistantsCoreSource) remove(ctx context.Context, key string) (string, error) {
	return self.standing.takeBack(ctx, key)
}
