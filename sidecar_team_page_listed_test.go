//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The page's list as ListedMembers writes it.
func testTeamPageList(readAt time.Time, memberIds ...sidecar.Id) string {
	listed := []string{fmt.Sprint(readAt.UnixMilli())}
	for _, memberId := range memberIds {
		listed = append(listed, connect.Id(memberId).String())
	}
	return strings.Join(listed, " ")
}

// The list of a page is older than the log. Somebody let in meanwhile is in the log alone, as somebody removed is, and is
// never taken for them.
func TestSidecarTeamPageListedNamesNobodyWhoWasLetInMeanwhile(t *testing.T) {
	alex, gone, joined := sidecar.Id(connect.NewId()), sidecar.Id(connect.NewId()), sidecar.Id(connect.NewId())
	start := time.UnixMilli(1_798_000_000_000)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }
	log := []sidecar.Id{alex, gone}
	listed := &sidecarTeamPageListed{}
	owed := func(now time.Time) []sidecar.Id {
		return listed.owed(log, func(serverMemberIds []sidecar.Id) ([]sidecar.Id, error) {
			return slices.DeleteFunc(slices.Clone(log), func(memberId sidecar.Id) bool { return slices.Contains(serverMemberIds, memberId) }), nil
		}, now)
	}
	wants := func(what string, now time.Time, want ...sidecar.Id) {
		t.Helper()
		if named := owed(now); !slices.Equal(named, want) {
			t.Errorf("%s: %v, want %v", what, named, want)
		}
	}

	wants("no list", at(0))
	listed.say(testTeamPageList(at(0), alex))
	wants("a list from before the log was seen", at(1))
	listed.say(testTeamPageList(at(5), alex))
	wants("a list from after it", at(6), gone)
	log = append(log, joined)
	wants("somebody let in after the list", at(7), gone)
	wants("and for as long as that list stands", at(600), gone)
	listed.say(testTeamPageList(at(6), alex))
	wants("a list that was on its way when they were let in", at(601), gone)
	listed.say(testTeamPageList(at(602), alex, joined))
	wants("the next list, which has them", at(603), gone)
	log = []sidecar.Id{alex, joined}
	wants("the removal was signed", at(604))
	log = []sidecar.Id{alex, joined, gone}
	wants("they were let in again", at(605))
	listed.say(testTeamPageList(at(700), alex))
	wants("both were removed", at(701), joined, gone)
}

// What isn't a list changes nothing, and neither does a log that can't be read.
func TestSidecarTeamPageListedTakesAListAlone(t *testing.T) {
	alex, gone := sidecar.Id(connect.NewId()), sidecar.Id(connect.NewId())
	start := time.UnixMilli(1_798_000_000_000)
	list := testTeamPageList(start.Add(time.Second), alex)
	left := func(serverMemberIds []sidecar.Id) ([]sidecar.Id, error) { return []sidecar.Id{gone}, nil }
	for name, other := range map[string]string{
		"nothing": "", "a time alone": "1798000009000", "no time": connect.Id(alex).String() + " " + connect.Id(gone).String(), "no id": list + " everybody",
		"too many": testTeamPageList(start, make([]sidecar.Id, sidecarTeamPagePeopleCount+1)...),
	} {
		listed := &sidecarTeamPageListed{}
		listed.say(other)
		listed.owed([]sidecar.Id{alex, gone}, left, start)
		if named := listed.owed([]sidecar.Id{alex, gone}, left, start.Add(2*time.Second)); len(named) != 0 {
			t.Errorf("%s names %v", name, named)
		}
		listed.say(list)
		listed.say(other)
		if named := listed.owed([]sidecar.Id{alex, gone}, left, start.Add(2*time.Second)); !slices.Equal(named, []sidecar.Id{gone}) {
			t.Errorf("%s after a list: %v", name, named)
		}
		unread := func([]sidecar.Id) ([]sidecar.Id, error) { return nil, errors.New("no log") }
		if named := listed.owed([]sidecar.Id{alex, gone}, unread, start.Add(2*time.Second)); len(named) != 0 {
			t.Errorf("%s without a log: %v", name, named)
		}
	}
}
