//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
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
	if plan, err := source.planOwnSessions(t.Context(), true); plan != nil || err == nil {
		t.Errorf("a browser plans a change of the rules: %+v, %v", plan, err)
	}
}

// The page's addresses are kept by member, each told once, and one that is nobody's is left out.
func TestSidecarTeamAccessPageKeepsTheAddressesSaid(t *testing.T) {
	source := &sidecarTeamAccessPageSource{emails: map[string]string{}, listeners: map[int]func(){}}
	told := 0
	source.listeners[1] = func() { told += 1 }
	memberId := connect.NewId().String()
	for _, said := range [][2]string{{memberId, "me@team.example"}, {memberId, "me@team.example"}, {"nobody", "x@team.example"}, {connect.NewId().String(), ""}} {
		source.namePerson(said[0], said[1])
	}
	if len(source.emails) != 1 || source.emails[memberId] != "me@team.example" || told != 1 {
		t.Errorf("%v, told %d times", source.emails, told)
	}
	source.namePerson(memberId, "new@team.example")
	for range sidecarTeamPagePeopleCount {
		source.namePerson(connect.NewId().String(), "other@team.example")
	}
	if len(source.emails) != sidecarTeamPagePeopleCount || source.emails[memberId] != "new@team.example" {
		t.Errorf("%d addresses, the person's is %q", len(source.emails), source.emails[memberId])
	}
}
