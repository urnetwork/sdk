//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendar_offer_source.go -- the person's answers to proposed events, from the
// core in this process or from the daemon that owns it (the core's calendar_offer_answers.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as its calendar_offer_daemon.go names them: that file builds on
// desktops alone.
const (
	sidecarControlMethodCalendarProposedAnswers = "calendar.proposed.answers"
	sidecarControlMethodCalendarProposedAnswer  = "calendar.proposed.answer"
)

type sidecarCalendarProposedParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarCalendarProposedAnswerParams struct {
	Network string `json:"network,omitempty"`
	Uid     string `json:"uid"`
	State   string `json:"state,omitempty"`
}

type sidecarCalendarProposedAnswers struct {
	Answers map[string]*sidecar.CalendarOfferAnswer `json:"answers"`
}

type sidecarCalendarOfferCoreSource struct {
	sidecarViewMember
	owner *Sidecar
}

func newSidecarCalendarOfferSource(owner *Sidecar, api *Api) sidecarCalendarOfferSource {
	return &sidecarCalendarOfferCoreSource{sidecarViewMember: newSidecarViewMember(owner, api), owner: owner}
}

func (self *sidecarCalendarOfferCoreSource) answers(ctx context.Context) (map[string]string, error) {
	core, remote := self.owner.viewBackends()
	var uidAnswers map[string]*sidecar.CalendarOfferAnswer
	switch {
	case remote != nil:
		reply, err := sidecarDaemonCall[sidecarCalendarProposedAnswers](ctx, remote, sidecarControlMethodCalendarProposedAnswers, false, func(network string) any {
			return &sidecarCalendarProposedParams{Network: network}
		})
		if err != nil {
			return nil, sidecarRemoteError(err)
		}
		uidAnswers = reply.Answers
	case core != nil:
		var err error
		if uidAnswers, err = core.CalendarOfferAnswers().All(ctx); err != nil {
			return nil, sidecarCalendarOfferErrorOf(err)
		}
	default:
		return nil, errSidecarViewUnavailable
	}
	idAnswers := map[string]string{}
	for uid, answer := range uidAnswers {
		if answer != nil {
			idAnswers[uid] = answer.State
		}
	}
	return idAnswers, nil
}

func (self *sidecarCalendarOfferCoreSource) answer(ctx context.Context, id string, answer string) error {
	core, remote := self.owner.viewBackends()
	switch {
	case remote != nil:
		_, err := sidecarDaemonCall[struct{}](ctx, remote, sidecarControlMethodCalendarProposedAnswer, true, func(network string) any {
			return &sidecarCalendarProposedAnswerParams{Network: network, Uid: id, State: answer}
		})
		return sidecarRemoteError(err)
	case core != nil:
		return sidecarCalendarOfferErrorOf(core.CalendarOfferAnswers().Answer(ctx, id, answer))
	}
	return errSidecarViewUnavailable
}

// A daemon tells of no change: the answers are read as the card shows and after each act.
func (self *sidecarCalendarOfferCoreSource) follow(changed func()) Sub {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return newSub(func() {})
	}
	return newSub(core.CalendarOfferAnswers().Watch(self.owner.ctx, changed))
}

func sidecarCalendarOfferErrorOf(err error) error {
	if errors.Is(err, sidecar.ErrCalendarOfferUnavailable) {
		// the person's vault is not open on this device
		return &sidecarReadError{state: SidecarReadLocked, cause: err}
	}
	return err
}
