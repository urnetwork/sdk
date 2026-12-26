//go:build !ios_extension && !js

package sdk

// sidecar_mail_rules_test.go -- Burner's home in a network that is older than
// mail's rules: it says so in the place of the first address, and an Owner or
// Admin alone turns them on.

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestMailRulesSayWhoChangesThem(t *testing.T) {
	for name, vector := range map[string]struct {
		status *sidecar.MailRulesStatus
		want   *SidecarMailRules
	}{
		"nothing in the way": {},
		"an Owner": {
			&sidecar.MailRulesStatus{Admin: true, MayTurnOn: true, PausingSidecarIds: []sidecar.Id{sidecar.NewId(), sidecar.NewId()}, PausingMore: true},
			&SidecarMailRules{StateId: SidecarMailRulesTurnOn, IsAdmin: true, CanTurnOn: true, PausingCount: 2, PausingMore: true},
		},
		"an Owner offline":  {&sidecar.MailRulesStatus{Admin: true}, &SidecarMailRules{StateId: SidecarMailRulesTurnOn, IsAdmin: true}},
		"a Member":          {&sidecar.MailRulesStatus{}, &SidecarMailRules{StateId: SidecarMailRulesAskAdmin}},
		"older servers":     {&sidecar.MailRulesStatus{Admin: true, ServicesLack: true}, &SidecarMailRules{StateId: SidecarMailRulesWait, IsAdmin: true}},
		"a policy without":  {&sidecar.MailRulesStatus{On: true}, &SidecarMailRules{StateId: SidecarMailRulesPolicy}},
		"an Admin's policy": {&sidecar.MailRulesStatus{On: true, Admin: true}, &SidecarMailRules{StateId: SidecarMailRulesPolicy, IsAdmin: true}},
	} {
		desk := sidecarDeskRulesOf(vector.status)
		if vector.want == nil {
			if desk != nil {
				t.Errorf("%s: %+v", name, desk)
			}
			continue
		}
		if got := desk.snapshot(false, ""); *got != *vector.want {
			t.Errorf("%s: %+v", name, got)
		}
		if got := desk.snapshot(true, ""); got.CanTurnOn || !got.TurningOn {
			t.Errorf("%s, on its way: %+v", name, got)
		}
	}
}

func TestBurnerHomeInANetworkOlderThanMailsRules(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding, rules: &sidecarDeskRules{}}
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()

		// a Member reads who can, and is asked for no address that would be refused
		now := home.act(home.Start)
		if now.Body != SidecarBurnerHomeMail || now.Rules == nil || now.Rules.StateId != SidecarMailRulesAskAdmin || now.Create != nil || now.CanAddInbox {
			t.Fatalf("a Member's home is %+v, rules %+v", now, now.Rules)
		}
		if home.act(home.TurnOnMailRules, home.CreateAddress); box.takeAsked() != "" {
			t.Error("a Member's press asked for something")
		}

		// an Owner turns them on, once however often they press, and is then asked for
		// their address
		wait := make(chan struct{})
		box.do(func() {
			box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding, rules: &sidecarDeskRules{isAdmin: true, mayTurnOn: true, pausingCount: 1}}
			box.rulesErr, box.rulesWait = &sidecarReadError{id: "MAIL_REFUSED"}, wait
		})
		if now = home.act(home.Refresh); now.Rules == nil || !now.Rules.CanTurnOn || now.Rules.PausingCount != 1 {
			t.Fatalf("an Owner's home is %+v", now.Rules)
		}
		if now = home.act(home.TurnOnMailRules, home.TurnOnMailRules); !now.Rules.TurningOn || now.Rules.CanTurnOn || box.takeAsked() != "rules" {
			t.Errorf("on its way the home is %+v", now.Rules)
		}
		if now = home.act(func() { wait <- struct{}{} }); now.Rules == nil || now.Rules.TurningOn || !now.Rules.CanTurnOn || now.Rules.ErrorId != SidecarMailRulesErrorFailed {
			t.Errorf("after a failure the home is %+v", now.Rules)
		}
		box.do(func() { box.rulesErr, box.rulesWait = nil, nil })
		if now = home.act(home.TurnOnMailRules); now.Rules != nil || now.Create == nil || box.takeAsked() != "rules" {
			t.Errorf("once they are on the home is %+v, rules %+v", now, now.Rules)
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

		// with mail off they come before turning it on
		box.do(func() {
			box.book = testMailOffBook()
			box.status = &sidecarDeskStatus{off: true, indexer: SidecarMailIndexerUnknown, rules: &sidecarDeskRules{isAdmin: true, mayTurnOn: true}}
		})
		if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeOff || now.Rules == nil || !now.Rules.CanTurnOn {
			t.Errorf("with mail off the home is %s with %+v", now.Body, now.Rules)
		}
	})
}
