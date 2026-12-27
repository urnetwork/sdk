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
//
// The list is always a little older than the log, so whoever was let in meanwhile is in the log alone, as somebody removed
// is. Only the time tells them apart: a person is in the server's list before they are in the log, so one whom this device
// saw in the log before the list was read, and who isn't in it, was removed.

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The list that the page said last, and since when the log has whom. Safe for concurrent use; the zero value was told of
// no list.
type sidecarTeamPageListed struct {
	stateLock sync.Mutex
	// immutable once it is here
	memberIds []sidecar.Id
	// when its read began, by this browser's clock
	readAt time.Time
	// by when this device saw each person in the log
	seenAt map[sidecar.Id]time.Time
}

// Takes a list as ListedMembers writes it. One with anything else in it, and one of too many, is no list.
func (self *sidecarTeamPageListed) say(listed string) {
	fields := strings.Fields(listed)
	if len(fields) < 2 || 1+sidecarTeamPagePeopleCount < len(fields) {
		return
	}
	readMillis, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return
	}
	memberIds := []sidecar.Id{}
	for _, field := range fields[1:] {
		id, err := connect.ParseId(field)
		if err != nil {
			return
		}
		memberIds = append(memberIds, sidecar.Id(id))
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.memberIds, self.readAt = memberIds, time.UnixMilli(readMillis)
}

// Notes whom the log has at now, which is after it was read, and answers the list.
func (self *sidecarTeamPageListed) see(logMemberIds []sidecar.Id, now time.Time) (memberIds []sidecar.Id, before func(memberId sidecar.Id) bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// one who left the log and comes back is new in it
	seenAt := map[sidecar.Id]time.Time{}
	for _, memberId := range logMemberIds {
		at, ok := self.seenAt[memberId]
		if !ok {
			at = now
		}
		seenAt[memberId] = at
	}
	self.seenAt = seenAt
	readAt := self.readAt
	return self.memberIds, func(memberId sidecar.Id) bool {
		at, ok := seenAt[memberId]
		return ok && at.Before(readAt)
	}
}

// Whose removal still has to be signed, of those whom the list leaves out and whom the log had before it was read. left
// holds a list to the log as it is now (sidecar's MemberRemovalsLeft).
func (self *sidecarTeamPageListed) owed(logMemberIds []sidecar.Id, left func(serverMemberIds []sidecar.Id) ([]sidecar.Id, error), now time.Time) []sidecar.Id {
	memberIds, before := self.see(logMemberIds, now)
	if len(memberIds) == 0 {
		return nil
	}
	leftOut, err := left(memberIds)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(leftOut, func(memberId sidecar.Id) bool { return !before(memberId) })
}

// Says whom the server lists, as the page's Team gives it (SidecarTeamViewController.ListedMembers), so that OwedMemberIds has
// the removals too that this browser didn't begin.
func (self *SidecarTeamPeopleViewController) SayListed(listed string) {
	source := self.source.(*sidecarTeamAccessPageSource)
	source.listed.say(listed)
	source.refresh()
}

// The people whose removal nobody signed: those that this browser began, and those whom the page's list leaves out.
func (self *sidecarTeamAccessPageSource) owedMemberIds(core *sidecar.Sidecar, state *sidecar.ConfigState) []string {
	memberIds := sidecarTeamPageOwed(core)
	for _, memberId := range self.listed.owed(state.MemberIds(), core.MemberRemovalsLeft, time.Now()) {
		if id := connect.Id(memberId).String(); !slices.Contains(memberIds, id) {
			memberIds = append(memberIds, id)
		}
	}
	return memberIds
}
