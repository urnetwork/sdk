//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_page_listed.go -- the removals from a Team that nobody signed yet, as ur.io tells an admin of them. The
// company's directory, or a device that went away, had the server end somebody's access, and until an admin signs their
// removal the members go on encrypting to that person's devices (DESIGN §7.10).
//
// Whom the server lists is read under the page's sign-in, which the Worker doesn't have: the page's Team says it
// (SidecarTeamViewController.ListedMembers), and the page passes it on (SayListed). It is a hint and nothing more. Whom it
// leaves out is held to the log that this device verified, and a removal is asked for in the key origin's own sheet, by
// what the log says of the person.

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// How long a list may wait for a log to be held to. Whoever is let in after it was read is in the log and not in the list,
// and would be taken for somebody removed.
const sidecarTeamPageListedAge = 30 * time.Second

// The page's list. Immutable.
type sidecarTeamPageList struct {
	memberIds []sidecar.Id
	saidAt    time.Time
	// it was held to the log, which had these besides
	compared bool
	leftOut  []sidecar.Id
}

// The list that the page said last. Safe for concurrent use; the zero value was told of none.
type sidecarTeamPageListed struct {
	stateLock sync.Mutex
	list      *sidecarTeamPageList
}

// Takes the ids of a list, parted by spaces. One with anything else in it, and one of too many, is no list.
func (self *sidecarTeamPageListed) say(memberIds string, now time.Time) {
	fields := strings.Fields(memberIds)
	if len(fields) == 0 || sidecarTeamPagePeopleCount < len(fields) {
		return
	}
	list := &sidecarTeamPageList{saidAt: now}
	for _, field := range fields {
		id, err := connect.ParseId(field)
		if err != nil {
			return
		}
		list.memberIds = append(list.memberIds, sidecar.Id(id))
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.list = list
}

func (self *sidecarTeamPageListed) current() *sidecarTeamPageList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.list
}

// Whose removal still has to be signed, of those whom the list leaves out. left holds a list to the log as it is now
// (sidecar's MemberRemovalsLeft); whoever was let in since the list was first held to it is nobody whom it leaves out.
func (self *sidecarTeamPageListed) owed(left func(serverMemberIds []sidecar.Id) ([]sidecar.Id, error), now time.Time) []sidecar.Id {
	list := self.current()
	if list == nil || !list.compared && sidecarTeamPageListedAge < now.Sub(list.saidAt) {
		return nil
	}
	leftOut, err := left(list.memberIds)
	if err != nil {
		// no log yet
		return nil
	}
	if !list.compared {
		compared := *list
		compared.compared, compared.leftOut = true, leftOut
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.list == list {
			self.list = &compared
		}
		return leftOut
	}
	return slices.DeleteFunc(leftOut, func(memberId sidecar.Id) bool { return !slices.Contains(list.leftOut, memberId) })
}

// Says whom the server lists, as the page's Team gives it (SidecarTeamViewController.ListedMembers), so that OwedMemberIds has
// the removals too that this browser didn't begin.
func (self *SidecarTeamPeopleViewController) SayListed(memberIds string) {
	source := self.source.(*sidecarTeamAccessPageSource)
	source.listed.say(memberIds, time.Now())
	source.refresh()
}

// The people whose removal nobody signed: those that this browser began, and those whom the page's list leaves out.
func (self *sidecarTeamAccessPageSource) owedMemberIds(core *sidecar.Sidecar) []string {
	memberIds := sidecarTeamPageOwed(core)
	for _, memberId := range self.listed.owed(core.MemberRemovalsLeft, time.Now()) {
		if id := connect.Id(memberId).String(); !slices.Contains(memberIds, id) {
			memberIds = append(memberIds, id)
		}
	}
	return memberIds
}
