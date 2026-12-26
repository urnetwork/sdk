//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The server, the user name and the password come from the key origin's sheet as one, and
// the password is in nothing that the page reads.
func TestCalendarsTakeWhatTheSheetSends(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		view := source.start(ctx)
		defer view.Close()
		if view.Enter("caldav.fastmail.com", "sam@mail.example", testCalendarSecret) {
			t.Error("a password was taken with no calendar being added")
		}
		view.OpenAdd()
		view.ChooseForm(SidecarCalendarFormCaldav)
		sidecarViewSettle()
		for _, refused := range [][3]string{{"", "sam", testCalendarSecret}, {"caldav.fastmail.com", " ", testCalendarSecret}, {"caldav.fastmail.com", "sam", " \n"}} {
			if view.Enter(refused[0], refused[1], refused[2]) {
				t.Errorf("took %q", refused[:2])
			}
		}
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.HasSecret || add.Address != "" || len(source.checks) != 0 {
			t.Fatalf("what was refused left %+v after %d checks", add, len(source.checks))
		}
		if !view.Enter(" caldav.fastmail.com ", "sam@mail.example", testCalendarSecret+"\n") {
			t.Fatal("what was typed was not taken")
		}
		sidecarViewSettle()
		if len(source.checks) != 1 || source.checks[0].Address != "caldav.fastmail.com" || source.checks[0].Username != "sam@mail.example" || source.checks[0].Secret != testCalendarSecret {
			t.Fatalf("%d checks were asked for", len(source.checks))
		}
		snapshot := view.GetSnapshot()
		if text, err := json.Marshal(snapshot); err != nil || strings.Contains(string(text), testCalendarSecret) {
			t.Fatalf("the page can read the password (%v)", err)
		}
		if snapshot.Add.StepId != SidecarCalendarStepReview {
			t.Fatalf("after the check it is %+v", snapshot.Add)
		}

		// a calendar by its address has nothing else to say, and the address is a secret
		view.Back()
		view.Back()
		view.ChooseForm(SidecarCalendarFormIcs)
		sidecarViewSettle()
		if view.Enter("caldav.fastmail.com", "", "https://calendar.example/secret.ics") {
			t.Error("a second address was taken")
		}
		if !view.Enter("", "", "https://calendar.example/secret.ics") {
			t.Fatal("the address was not taken")
		}
		sidecarViewSettle()
		if last := source.checks[len(source.checks)-1]; last.Address != "" || last.Secret != "https://calendar.example/secret.ics" {
			t.Fatal("the address went as something else than a secret")
		}
	})
}
