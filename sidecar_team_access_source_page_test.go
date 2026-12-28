//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A Worker that no person has set up reads nothing of a Team, says so, and refuses each change.
func TestSidecarTeamAccessPageReadsWhatTheCoreHolds(t *testing.T) {
	source := newSidecarTeamViewSource(&Sidecar{}, nil)
	facts, _ := source.facts()
	if facts.refused == nil || facts.refused.code != SidecarTeamErrorSignedOut {
		t.Errorf("the facts say %+v", facts.refused)
	}
	if access, err := source.access(t.Context()); access != nil || err == nil {
		t.Errorf("a policy of nobody's: %+v, %v", access, err)
	}
	if answer, err := source.check(t.Context(), &sidecarTeamAccessQuestion{hostId: connect.NewId().String()}); answer != nil || err == nil {
		t.Errorf("an answer of nobody's: %+v, %v", answer, err)
	}
	memberId := connect.NewId().String()
	proposal := &sidecarTeamAccessProposal{id: "one"}
	for act, run := range map[string]func() error{
		"plan own sessions": func() error { _, err := source.planOwnSessions(t.Context(), true); return err },
		"plan the unlock":   func() error { _, err := source.planComputerUnlock(t.Context(), true); return err },
		"save the unlock":   func() error { return source.saveComputerUnlock(t.Context(), true, "") },
		"plan rules":        func() error { _, err := source.planRules(t.Context(), nil, nil); return err },
		"save rules":        func() error { return source.saveRules(t.Context(), nil, nil, "") },
		"plan a role": func() error {
			_, err := source.planRole(t.Context(), sidecarTeamRoleAsked{memberId: memberId, role: SidecarTeamRoleAdmin})
			return err
		},
		"change a role": func() error {
			_, err := source.changeRole(t.Context(), sidecarTeamRoleAsked{memberId: memberId, role: SidecarTeamRoleAdmin}, "", false)
			return err
		},
		"sign a change":         func() error { _, err := source.signChange(t.Context(), proposal, nil); return err },
		"plan own roles":        func() error { _, err := source.planRolesOn(t.Context()); return err },
		"turn own roles on":     func() error { return source.turnRolesOn(t.Context(), "") },
		"confirm the deletion":  func() error { return source.confirmDeletion(t.Context(), sidecarTeamTarget{networkName: "northwind"}) },
		"ask to be let in":      func() error { return source.ask(t.Context(), "") },
		"say where it stands":   func() error { _, err := source.askDevice(t.Context()); return err },
		"say whether one Owner": func() error { _, err := source.oneOwner(t.Context()); return err },
	} {
		if err := run(); err == nil {
			t.Errorf("nobody's browser could %s", act)
		}
	}
}

// The page's addresses are kept by member for every page of the Team, each told once, and one that is nobody's is left
// out. A person of whom the server has no address is known as such.
func TestSidecarTeamPageNamesKeepTheAddressesSaid(t *testing.T) {
	names := &sidecarTeamPageNames{}
	told := 0
	listening := names.listen(func() { told += 1 })
	memberId, unnamed := connect.NewId().String(), connect.NewId().String()
	for _, said := range [][2]string{{memberId, "me@team.example"}, {memberId, "me@team.example"}, {"nobody", "x@team.example"}, {unnamed, ""}} {
		names.say(said[0], said[1])
	}
	held, stamp := names.all()
	if email, known := held[unnamed]; len(held) != 2 || held[memberId] != "me@team.example" || !known || email != "" || told != 2 || stamp != 2 {
		t.Errorf("%v at %d, told %d times", held, stamp, told)
	}
	listening.Close()
	names.say(memberId, "new@team.example")
	for range sidecarTeamPagePeopleCount {
		names.say(connect.NewId().String(), "other@team.example")
	}
	if held, _ := names.all(); len(held) != sidecarTeamPagePeopleCount || held[memberId] != "new@team.example" || told != 2 {
		t.Errorf("%d addresses, the person's is %q, told %d times", len(held), held[memberId], told)
	}
}

// Nobody's role is changed by an address that the page didn't say, or said differently by now.
func TestSidecarTeamAccessPageSignsOnlyForANamedPerson(t *testing.T) {
	source := newSidecarTeamViewSource(&Sidecar{}, nil)
	memberId := connect.NewId().String()
	refused := func(address string) {
		t.Helper()
		if _, err := source.named(memberId, address); err == nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorAddressUnconfirmed {
			t.Errorf("%q: %v", address, err)
		}
	}
	refused("me@team.example")
	refused("")
	source.owner.teamNames.say(memberId, "me@team.example")
	if id, err := source.named(memberId, "me@team.example"); err != nil || connect.Id(id).String() != memberId {
		t.Errorf("the person that was said: %v, %v", id, err)
	}
	source.owner.teamNames.say(memberId, "new@team.example")
	refused("me@team.example")
}

// What the browser's key says is told apart: none that is held here, and one that said no.
func TestSidecarTeamPageErrorsSayWhatTheKeyDid(t *testing.T) {
	for _, each := range []struct {
		err      error
		code     string
		presence string
	}{
		{err: errSidecarPresenceNoSigner, code: SidecarTeamErrorPresence, presence: SidecarPresenceKeyNone},
		{err: sidecar.ErrSidecarActPresence, code: SidecarTeamErrorPresence, presence: SidecarPresenceKeyRefused},
		{err: sidecar.ErrSidecarRoleLastOwner, code: SidecarTeamErrorLastOwner},
	} {
		said := sidecarTeamErrorOf(sidecarTeamPageError(each.err, sidecarTeamRoleError))
		if said.code != each.code || said.presence() != each.presence {
			t.Errorf("%v: %q, %q", each.err, said.code, said.presence())
		}
	}
	if err := sidecarTeamPageError(nil, sidecarTeamRoleError); err != nil {
		t.Errorf("no error: %v", err)
	}
}
