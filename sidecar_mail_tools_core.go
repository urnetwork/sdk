//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_tools_core.go -- what Mail tools
// (sidecar_mail_tools_view_controller.go) reads of this Sidecar: the Block
// Wizard's count, and the member's calendars (sidecar_calendar.go).

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Mail tools (sidecar_mail_tools_view_controller.go) for the member signed in to
// api. Close it with the screen.
func (self *Sidecar) OpenMailToolsViewController(api *Api) *SidecarMailToolsViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailToolsViewController(self.ctx, source, desk, defaultSidecarMailToolsSettings())
}

// See sidecarMailToolsSource.
func (self *sidecarMailOwnerSource) countBlockBatch(ctx context.Context) (int, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (int, error) {
		reply, err := mail.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "count"})
		if err != nil {
			return 0, err
		}
		if reply.Count == nil {
			return 0, errSidecarMailReadEmpty
		}
		return int(*reply.Count), nil
	})
}

// See sidecarMailToolsSource. A daemon does not say whose links it lists, so
// there they are not shown.
func (self *sidecarMailOwnerSource) readCalendars(ctx context.Context, memberId string) ([]*sidecarDeskCalendar, error) {
	text, err := self.owner.Calendar().LinksForMember(memberId)
	if errors.Is(err, ErrSidecarComputeNotBuilt) {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	return sidecarDeskCalendarsOf(text)
}

// See sidecarMailToolsSource.
func (self *sidecarMailOwnerSource) readApprovals(ctx context.Context) (sidecarAutoApprovalSettings, error) {
	_, approvals := self.owner.autoApprovalsSourceOf(self.api)
	return approvals.settings(ctx)
}

// A calendar as the core lists it. A field that is not there is not one that is
// false.
type sidecarCalendarLinkAnswer struct {
	RepoId   sidecar.Id `json:"repo_id"`
	Label    *string    `json:"label"`
	Form     string     `json:"form"`
	Calendar *string    `json:"calendar"`
	Egress   string     `json:"egress"`
	Host     string     `json:"host"`
	Writable *bool      `json:"writable"`
	Default  *bool      `json:"default"`
}

func sidecarDeskCalendarsOf(text string) ([]*sidecarDeskCalendar, error) {
	refused := &struct {
		Refusal *struct {
			Code string `json:"code"`
		} `json:"refusal"`
	}{}
	if json.Unmarshal([]byte(text), refused) == nil && refused.Refusal != nil && refused.Refusal.Code == "refused" {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	answers := []*sidecarCalendarLinkAnswer{}
	if err := json.Unmarshal([]byte(text), &answers); err != nil || answers == nil {
		return nil, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
	}
	calendars := []*sidecarDeskCalendar{}
	for _, answer := range answers {
		if answer == nil || answer.RepoId == (sidecar.Id{}) || answer.Label == nil || answer.Calendar == nil || answer.Writable == nil || answer.Default == nil {
			return nil, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
		}
		calendars = append(calendars, &sidecarDeskCalendar{
			repoId: answer.RepoId.String(), label: *answer.Label, form: answer.Form, calendar: *answer.Calendar, egress: answer.Egress,
			host: answer.Host, writable: *answer.Writable, chosen: *answer.Default,
		})
	}
	return calendars, nil
}

// See sidecarMailToolsSource. Where this device is not told of a change, they
// are read when the screen shows.
func (self *sidecarMailOwnerSource) listenCalendars(memberId string, changed func()) Sub {
	sub, err := self.owner.Calendar().AddListener(memberId, sidecarCalendarsChanged(changed))
	if err != nil {
		return nil
	}
	return sub
}

type sidecarCalendarsChanged func()

func (self sidecarCalendarsChanged) OnLinksChanged() {
	self()
}
