//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendars_core.go -- what Calendars (sidecar_calendars_view_controller.go)
// reads and does on this Sidecar: its core here, or its daemon
// (sidecar_calendar.go). The events are sidecar_calendars_events.go's.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

type sidecarCalendarsCoreSource struct {
	owner       *Sidecar
	connections sidecarConnectionsViewSource
	memberId    sidecar.Id
}

// Opens Calendars for the member signed in to api. It shows nothing once they are
// not. Close it with the screen.
func (self *Sidecar) OpenCalendarsViewController(api *Api) *SidecarCalendarsViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarCalendarsViewController(
		self.ctx,
		member,
		&sidecarCalendarsCoreSource{owner: self, connections: self.connectionsSourceOf(member), memberId: sidecarViewMemberId(member)},
		defaultSidecarCalendarsSettings(),
	)
}

// See sidecarCalendarsSource. In ur.io's page nobody else's core answers, so there the
// list is asked for as it is.
func (self *sidecarCalendarsCoreSource) calendars(ctx context.Context) ([]*sidecarDeskCalendar, error) {
	var text string
	var err error
	if self.memberId == (sidecar.Id{}) {
		if _, remote := self.owner.viewBackends(); remote != nil {
			return nil, &sidecarReadError{state: SidecarReadNotAllowed}
		}
		text, err = self.owner.Calendar().Links()
	} else {
		text, err = self.owner.Calendar().LinksForMember(self.memberId.String())
	}
	if errors.Is(err, ErrSidecarComputeNotBuilt) || errors.Is(err, errSidecarRemoteNoMethod) {
		return nil, errSidecarViewUnavailable
	}
	if err != nil {
		return nil, err
	}
	return sidecarDeskCalendarsOf(text)
}

// See sidecarCalendarsSource. A daemon tells of no change: the list is read again when
// the page shows and after each act.
func (self *sidecarCalendarsCoreSource) listenCalendars(changed func()) Sub {
	if self.memberId == (sidecar.Id{}) {
		return nil
	}
	sub, err := self.owner.Calendar().AddListener(self.memberId.String(), sidecarCalendarsChanged(changed))
	if err != nil {
		return nil
	}
	return sub
}

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) accounts(ctx context.Context) (*sidecarCalendarAccounts, error) {
	connections, err := self.connections.connections(ctx)
	if err != nil {
		return nil, err
	}
	// with no list of services what is connected already can be chosen all the same
	services, _ := self.connections.services(ctx)
	return sidecarCalendarAccountsOf(connections, services, self.connections.connects()), nil
}

// The connection feature a calendar link's calls take (§25.13's Scopes row), as the root's calendar_oauth_link.go names
// it: an identifier.
const sidecarCalendarConnectionFeature = "calendar"

// The connections whose service has calendars and that may use them on this device.
func sidecarCalendarAccountsOf(connections []*sidecarConnection, services []*SidecarConnectService, connects bool) *sidecarCalendarAccounts {
	accounts := &sidecarCalendarAccounts{byForm: map[string][]*SidecarCalendarAccount{}, offered: map[string]bool{}}
	carries := func(feature SidecarConnectionFeature) bool {
		return feature.Id == sidecarCalendarConnectionFeature && feature.On
	}
	for _, formId := range []string{SidecarCalendarFormGoogle, SidecarCalendarFormMicrosoft} {
		for _, connection := range connections {
			if connection.row.ServiceId == formId && connection.row.StateId == SidecarConnectionActive && slices.ContainsFunc(connection.features, carries) {
				accounts.byForm[formId] = append(accounts.byForm[formId], &SidecarCalendarAccount{
					Key: connection.row.Key, Label: connection.row.Label, AccountName: connection.row.AccountName,
				})
			}
		}
		service := sidecarConnectServiceOf(services, formId)
		accounts.offered[formId] = connects && service != nil && slices.ContainsFunc(service.Features.getAll(), func(feature *SidecarConnectionFeature) bool {
			return feature.Id == sidecarCalendarConnectionFeature
		})
	}
	return accounts
}

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) check(ctx context.Context, request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error) {
	text, err := self.owner.Calendar().checkLink(ctx, request)
	if err == nil {
		err = sidecarCalendarAnswerError(text)
	}
	if err != nil {
		return nil, self.refusedOf(err)
	}
	return sidecarCalendarCheckedOf(text)
}

// The key that a calendar has here whose server names none: an address that is only
// read is of one calendar.
const sidecarCalendarOnlyKey = "calendar"

func sidecarCalendarCheckedOf(text string) (*sidecarCalendarChecked, error) {
	check := &sidecar.CalendarLinkCheck{}
	if err := json.Unmarshal([]byte(text), check); err != nil {
		return nil, err
	}
	checked := &sidecarCalendarChecked{
		host: sidecarCalendarHost(check.Host), hosts: []string{}, reachId: sidecarCalendarReachOf(check), pin: check.Pin, needsPin: check.NeedsPin,
	}
	for _, host := range check.Hosts {
		if shown := sidecarCalendarHost(host); shown != "" && !slices.Contains(checked.hosts, shown) {
			checked.hosts = append(checked.hosts, shown)
		}
	}
	keyOf := func(calendar *sidecar.CalendarLinkCheckCalendar) string {
		return cmp.Or(calendar.Id, calendar.Url, sidecarCalendarOnlyKey)
	}
	for _, calendar := range check.Calendars {
		if calendar == nil {
			continue
		}
		found := &SidecarCalendarFound{Key: keyOf(calendar), Name: sidecarShownName(calendar.Name), Writable: calendar.Writable, IsShared: calendar.Audience != ""}
		if checked.of(found.Key) == nil {
			checked.found = append(checked.found, found)
		}
	}
	if check.Chosen != nil {
		checked.foundKey = keyOf(check.Chosen)
	}
	return checked, nil
}

// What else the password opens. A calendar by its address or by a connection has none.
func sidecarCalendarReachOf(check *sidecar.CalendarLinkCheck) string {
	if check.Form != sidecar.CalendarLinkFormCaldav || check.Reach == "" {
		return SidecarCalendarReachNone
	}
	return sidecarCalendarReachIdOf(check.Provider)
}

// Where the app password of a provider is ended.
func sidecarCalendarReachIdOf(provider string) string {
	switch reachId := strings.ToLower(provider); reachId {
	case SidecarCalendarReachIcloud, SidecarCalendarReachFastmail, SidecarCalendarReachNextcloud:
		return reachId
	}
	return SidecarCalendarReachOther
}

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) save(ctx context.Context, request *sidecarCalendarLinkRequest) error {
	return self.refusedOf(self.owner.Calendar().setLink(ctx, request))
}

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) remove(ctx context.Context, label string) error {
	return sidecarCalendarRefusedOf(self.owner.Calendar().RemoveLink(label))
}

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) setDefault(ctx context.Context, label string) error {
	return sidecarCalendarRefusedOf(self.owner.Calendar().SetDefault(label))
}

// What a check's or a save's refusal comes to here. ur's daemon has a way to the network's private names whenever its
// bridge stands, so with a daemon such a name only didn't answer.
func (self *sidecarCalendarsCoreSource) refusedOf(err error) error {
	err = sidecarCalendarRefusedOf(err)
	if refused, ok := err.(*sidecarCalendarRefusedError); ok && refused.id == SidecarCalendarErrorPrivateName {
		if _, remote := self.owner.viewBackends(); remote != nil {
			return &sidecarCalendarRefusedError{id: SidecarCalendarErrorUnanswered}
		}
	}
	return err
}

// err as the refusal it is, or as it is where nobody knows what became of the call.
func sidecarCalendarRefusedOf(err error) error {
	var refusal *sidecarCalendarRefusalError
	if !errors.As(err, &refusal) {
		return err
	}
	return &sidecarCalendarRefusedError{id: sidecarCalendarErrorIdOf(refusal.code)}
}

// What a refusal's code comes to for the person.
func sidecarCalendarErrorIdOf(code string) string {
	switch code {
	case string(sidecar.CalendarCodeLinkRejected):
		return SidecarCalendarErrorRejected
	case string(sidecar.CalendarCodeAddressRefused), sidecar.DaemonCalendarCodeInvalid:
		return SidecarCalendarErrorAddress
	case string(sidecar.CalendarCodePrivateName):
		return SidecarCalendarErrorPrivateName
	case string(sidecar.CalendarCodeUnreachable), string(sidecar.CalendarCodeTimeout), string(sidecar.CalendarCodeRateLimited):
		return SidecarCalendarErrorUnanswered
	case string(sidecar.CalendarCodeTooLarge):
		return SidecarCalendarErrorTooLarge
	case sidecar.DaemonCalendarCodeMaxCount:
		return SidecarCalendarErrorMaxCount
	case sidecar.DaemonCalendarCodeRefused:
		return SidecarCalendarErrorNotAllowed
	case sidecar.DaemonCalendarCodeNoConnection, string(sidecar.CalendarCodeConnectOnDevice), string(sidecar.CalendarCodeAccountMismatch):
		return SidecarCalendarErrorConnection
	case sidecar.DaemonCalendarCodeNotFound, string(sidecar.CalendarCodeNoLink):
		return SidecarCalendarErrorGone
	}
	// the call was refused, so nothing was written: never SidecarCalendarErrorFailed
	return SidecarCalendarErrorUnanswered
}
