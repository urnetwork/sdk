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
	clouds   *sidecarAssistantsClouds
}

// The assistants outside URnetwork of the member signed in to api, and this computer's switch for them. It ends with Close,
// or with the Sidecar.
func (self *Sidecar) OpenAssistantsViewController(api *Api) *SidecarAssistantsViewController {
	settings := defaultSidecarStandingSourceSettings()
	member := newSidecarViewMember(self, api)
	source := &sidecarAssistantsCoreSource{owner: self, standing: newSidecarStandingApprovalsCoreSource(self, settings), settings: settings,
		clouds: newSidecarAssistantsClouds(func() (*sidecarHarnessCaller, error) { return self.harnessCaller(member) })}
	return newSidecarAssistantsViewController(self.ctx, source, member, defaultSidecarViewSettings())
}

// See sidecarAssistantsSource. What changes the lasting approvals changes these, and a computer's switch is an event too.
func (self *sidecarAssistantsCoreSource) follow(changed func()) Sub {
	standing, clouds := self.standing.follow(changed), self.clouds.follow()
	return newSub(func() {
		standing.Close()
		clouds.Close()
	})
}

// See sidecarAssistantsSource.
func (self *sidecarAssistantsCoreSource) turnCloud(ctx context.Context, key string, actId string) (string, error) {
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.TakeBackTimeout)
	defer cancel()
	return self.clouds.turn(ctx, key, actId)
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
	clouds := self.clouds.start(ctx)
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
	reading.clouds, reading.cloudsUnread = clouds()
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
		// a cloud computer without internet access may still be on, and can be turned off
		here.StateId, here.CanTurnOff = SidecarAssistantsCantServe, status.On
	case status.Asked:
		here.StateId, here.CanTurnOff = SidecarAssistantsAsked, true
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
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.TakeBackTimeout)
	defer cancel()
	act := (*sidecar.Assistants).Connect
	switch actId {
	case SidecarAssistantsActTurnOn:
		act = (*sidecar.Assistants).TurnOn
	case SidecarAssistantsActTurnOff:
		act = (*sidecar.Assistants).TurnOff
	}
	reply, err := self.call(ctx, sidecarAssistantsMethod(actId), true, func(assistants *sidecar.Assistants) (string, error) { return act(assistants, ctx) })
	if err != nil {
		return "", err
	}
	return sidecarAssistantsNoticeOf(reply), nil
}

// The method for an act of the switch, on this computer and on a cloud one.
func sidecarAssistantsMethod(actId string) string {
	switch actId {
	case SidecarAssistantsActTurnOn:
		return sidecar.DaemonMethodAssistantsTurnOn
	case SidecarAssistantsActTurnOff:
		return sidecar.DaemonMethodAssistantsTurnOff
	}
	return sidecar.DaemonMethodAssistantsConnect
}

// What an answer to an act says, "" for done.
func sidecarAssistantsNoticeOf(reply *sidecar.DaemonAssistantsReply) string {
	switch reply.Refused {
	case "":
		return ""
	case sidecar.AssistantsRefusedNotKept:
		return SidecarAssistantsNoticeNotKept
	}
	return SidecarAssistantsNoticeRefused
}

// See sidecarAssistantsSource.
func (self *sidecarAssistantsCoreSource) remove(ctx context.Context, key string) (string, error) {
	return self.standing.takeBack(ctx, key)
}
