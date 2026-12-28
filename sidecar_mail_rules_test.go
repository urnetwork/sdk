//go:build !ios_extension && !js

package sdk

// sidecar_mail_rules_test.go -- Burner's home in a network whose own policy
// leaves mail out for the person: it says so in the place of the first address,
// and nothing is asked for that would be refused.

import (
	"context"
	"testing"
)

func TestBurnerHomeWhereThePolicyLeavesMailOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding, policyLeavesMailOut: true}
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()

		// the person is asked for no address that would be refused
		now := home.act(home.Start)
		if now.Body != SidecarBurnerHomeMail || !now.PolicyLeavesMailOut || now.Create != nil || now.CanAddInbox {
			t.Fatalf("the home is %+v", now)
		}
		if home.act(home.CreateAddress); box.takeAsked() != "" {
			t.Error("a press asked for something")
		}
		// a rule was added
		box.do(func() {
			box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding}
		})
		if now = home.act(home.Refresh); now.PolicyLeavesMailOut || now.Create == nil {
			t.Errorf("with a rule the home is %+v", now)
		}

		// an Owner or Admin turned mail off for everybody, which the home says; and while this device's receiver starts,
		// from when mail comes in
		box.do(func() {
			box.book = testMailOffBook()
			box.status = &sidecarDeskStatus{off: true, turnedOff: true, startsAtMillis: 9000, indexer: SidecarMailIndexerUnknown}
		})
		if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeOff || !now.TurnedOff || now.StartsAtMillis != 0 {
			t.Errorf("turned off for the network the home is %+v", now)
		}
		box.do(func() {
			box.book = testMailFirstBook()
			box.status = &sidecarDeskStatus{enabled: true, receiving: true, startsAtMillis: 9000, indexer: SidecarMailIndexerStanding}
		})
		if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeMail || now.TurnedOff || now.StartsAtMillis != 9000 {
			t.Errorf("while the receiver starts the home is %+v", now)
		}

		// who has addresses keeps them and their mail, and is told all the same: nothing is written meanwhile, and nobody
		// is asked for an address
		for name, book := range map[string]*sidecarDeskBook{"with addresses": testMailBook(), "with none of their own": testMailFirstBook()} {
			box.do(func() {
				box.book = book
				box.status = &sidecarDeskStatus{off: true, turnedOff: true, startsAtMillis: 9000, indexer: SidecarMailIndexerUnknown}
			})
			if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeMail || !now.TurnedOff || now.CanWrite || now.CanAddInbox || now.Create != nil || now.StartsAtMillis != 0 {
				t.Errorf("turned off for the network, %s, the home is %+v", name, now)
			}
			box.do(func() {
				box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding}
			})
			if now = home.act(home.Refresh); now.TurnedOff || now.CanWrite != (0 < now.InboxCount) || (now.Create == nil) != now.CanAddInbox {
				t.Errorf("on again, %s, the home is %+v", name, now)
			}
		}

		// with mail off it is said before turning it on
		box.do(func() {
			box.book = testMailOffBook()
			box.status = &sidecarDeskStatus{off: true, indexer: SidecarMailIndexerUnknown, policyLeavesMailOut: true}
		})
		if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeOff || !now.PolicyLeavesMailOut {
			t.Errorf("with mail off the home is %+v", now)
		}
	})
}
