//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Opens source's calendars where there is a connection of the device's own, or, as in
// a browser, none.
func (self *testCalendars) startWith(ctx context.Context, ownConnection bool) *SidecarCalendarsViewController {
	settings := defaultSidecarCalendarsSettings()
	settings.OwnConnection = ownConnection
	view := newSidecarCalendarsViewController(ctx, nil, self, settings)
	view.Start()
	sidecarViewSettle()
	return view
}

// The network is chosen ahead. The person's choice of the device's own connection is
// what the next check and the save go by, and lets go of what was found the other way.
func TestCalendarsGoOverTheConnectionThePersonChose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.found = func(request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error) {
			checked, err := testCalendarsFound(request)
			checked.overId = SidecarCalendarOverNetwork
			if request.Egress == sidecar.AclComputeEgressDirect {
				checked.overId = SidecarCalendarOverDevice
			}
			return checked, err
		}
		view := source.startWith(ctx, true)
		defer view.Close()
		view.SetOwnConnection(true)
		add := testCalendarsReview(view)
		if !add.CanChooseConnection || add.OwnConnection || add.OverId != SidecarCalendarOverNetwork || source.checks[0].Egress != sidecar.AclComputeEgressAuto {
			t.Fatalf("as it begins it is %+v after %+v", add, source.checks)
		}
		view.SetOwnConnection(true)
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; !add.OwnConnection || add.StepId != SidecarCalendarStepDetails || add.OverId != "" || !add.HasSecret || add.CanSave || len(source.checks) != 1 {
			t.Fatalf("over the device's own connection it is %+v after %d checks", add, len(source.checks))
		}
		view.Check()
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.OverId != SidecarCalendarOverDevice || source.checks[1].Egress != sidecar.AclComputeEgressDirect {
			t.Fatalf("the check answered %+v to %+v", add, source.checks[1])
		}
		view.ChooseFound("u1")
		view.Save()
		sidecarViewSettle()
		if len(source.saves) != 1 || source.saves[0].Egress != sidecar.AclComputeEgressDirect {
			t.Fatalf("it saved %+v", source.saves)
		}

		// another kind begins with the network again
		view.OpenAdd()
		view.ChooseForm(SidecarCalendarFormCaldav)
		view.SetOwnConnection(true)
		view.Back()
		view.ChooseForm(SidecarCalendarFormIcs)
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.OwnConnection || !add.CanChooseConnection {
			t.Errorf("another calendar begins as %+v", add)
		}
	})
}

// A calendar that goes over the device's own connection stays with it when it is set
// again: over the network its server may not answer, or be told of nothing at all.
func TestCalendarsAreSetAgainOverTheirConnection(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.held[0].egress = "direct"
		view := source.startWith(ctx, true)
		defer view.Close()
		if row := view.GetSnapshot().Calendars.Get(0); !row.OwnConnection {
			t.Fatalf("the row is %+v", row)
		}
		view.SetAgain("1")
		view.SetUsername("sam@mail.example")
		view.SetSecret([]byte(testCalendarSecret))
		view.Check()
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; !add.OwnConnection || len(source.checks) != 1 || source.checks[0].Egress != sidecar.AclComputeEgressDirect {
			t.Errorf("set again it is %+v after %+v", add, source.checks)
		}
	})
}

// A browser has no connection of its own. It offers none, and says of a calendar that
// goes over one that an app reaches it.
func TestCalendarsInABrowserHaveNoConnectionOfTheirOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.held[0].egress = "direct"
		source.agenda = &sidecarCalendarAgenda{stateIds: map[string]string{"home": SidecarCalendarNotReached}}
		view := source.startWith(ctx, false)
		defer view.Close()
		if row := view.GetSnapshot().Calendars.Get(0); row.StateId != SidecarCalendarNeedsApp {
			t.Errorf("the row is %+v", row)
		}
		view.SetAgain("1")
		view.SetUsername("sam@mail.example")
		view.SetSecret([]byte(testCalendarSecret))
		view.Check()
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.ErrorId != SidecarCalendarErrorNeedsApp || add.CanCheck || len(source.checks) != 0 {
			t.Errorf("set again it is %+v after %d checks", add, len(source.checks))
		}
		view.CloseAdd()
		view.OpenAdd()
		view.ChooseForm(SidecarCalendarFormCaldav)
		view.SetOwnConnection(true)
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.CanChooseConnection || add.OwnConnection || add.ErrorId != "" {
			t.Errorf("a new one is %+v", add)
		}
	})
}

// The check's own word on how the server was reached, which the network's rules decide
// before the person does.
func TestCalendarCheckSaysHowItsServerWasReached(t *testing.T) {
	for text, overId := range map[string]string{
		`{"form":"caldav","host":"cal.example","egress":"auto"}`:                        SidecarCalendarOverNetwork,
		`{"form":"caldav","host":"cal.example","egress":"exits"}`:                       SidecarCalendarOverNetwork,
		`{"form":"ics","host":"cal.example","egress":"direct"}`:                         SidecarCalendarOverDevice,
		`{"form":"caldav","host":"nas.home.example","private":true}`:                    SidecarCalendarOverPrivate,
		`{"form":"google","host":"www.googleapis.com","connection":"sam@mail.example"}`: SidecarCalendarOverNone,
	} {
		if checked, err := sidecarCalendarCheckedOf(text); err != nil || checked.overId != overId {
			t.Errorf("%s is read as %+v, %v", text, checked, err)
		}
	}
}
