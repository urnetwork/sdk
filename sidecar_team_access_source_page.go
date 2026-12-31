//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_access_source_page.go -- a Team's roles and access rules in ur.io's page Worker: the policy that the
// Worker's own core verified, as a member device of the Team has it (sidecar_team_access_source.go). Its changes are in
// sidecar_team_access_write_page.go.
//
//   - The Worker has no Api, so a person whom the policy names by id alone has no address here. The page knows the
//     Team's people from its own sign-in and says their addresses (NamePerson).
//   - Every other screen of a Team is the page's, over its sign-in (sidecar_team_page_js.go).

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// See sidecarTeamAccessSource. Every other source of a Team's screens is none here. Safe for concurrent use.
type sidecarTeamAccessPageSource struct {
	sidecarTeamNoSource
	owner *Sidecar
	// hears the person ask for a new look
	asked *connect.CallbackList[func()]
	// whom the server lists, as the page says it
	listed sidecarTeamPageListed
}

func newSidecarTeamViewSource(owner *Sidecar, api *Api) *sidecarTeamAccessPageSource {
	return &sidecarTeamAccessPageSource{owner: owner, asked: connect.NewCallbackList[func()]()}
}

// The view ends with the enrollment of the Worker's core.
func newSidecarViewPersonMember(owner *Sidecar, api *Api) sidecarViewMember {
	return newSidecarViewMember(owner, api)
}

func (self *sidecarTeamAccessPageSource) core() (*sidecar.Sidecar, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	return core, nil
}

// The network's config as the core last verified it, nil while it holds none.
func (self *sidecarTeamAccessPageSource) config() *sidecar.ConfigClient {
	core, err := self.core()
	if err != nil {
		return nil
	}
	replica := core.MemberReplica()
	if replica == nil {
		return nil
	}
	return replica.Config()
}

// See sidecarTeamSource. The core has its config some time after it opened, and each of its events is a time to look.
func (self *sidecarTeamAccessPageSource) listen(changed func()) Sub {
	follow := &sidecarTeamAccessPageListen{source: self, changed: changed}
	events, names := self.owner.AddEventListener(follow), self.owner.teamNames.listen(changed)
	askedId := self.asked.Add(changed)
	acts := sidecarTeamActsOfPage.listen(changed)
	follow.follow()
	return newSub(func() {
		self.asked.Remove(askedId)
		acts.Close()
		names.Close()
		events.Close()
		follow.close()
	})
}

// One listener of the source: the core's events, and the entries of the config once there is one.
type sidecarTeamAccessPageListen struct {
	source  *sidecarTeamAccessPageSource
	changed func()

	stateLock  sync.Mutex
	closed     bool
	stopConfig func()
}

// See SidecarEventListener.
func (self *sidecarTeamAccessPageListen) SidecarEventReceived(event *SidecarEvent) {
	self.follow()
	if event != nil && event.Kind == string(sidecar.SidecarEventState) {
		self.changed()
	}
}

func (self *sidecarTeamAccessPageListen) follow() {
	config := self.source.config()
	if config == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.closed && self.stopConfig == nil {
		self.stopConfig = config.AddEntryCallback(func(entry *sidecar.SidecarAuthorityEntry) {
			self.changed()
		})
	}
}

func (self *sidecarTeamAccessPageListen) close() {
	stopConfig := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		stopConfig := self.stopConfig
		self.stopConfig = nil
		return stopConfig
	}()
	if stopConfig != nil {
		stopConfig()
	}
}

// See sidecarTeamSource: the network and the person's role in it, both by the config as it is held now.
func (self *sidecarTeamAccessPageSource) facts() (*sidecarTeamFacts, time.Time) {
	refused := func(code string) (*sidecarTeamFacts, time.Time) {
		return &sidecarTeamFacts{refused: &sidecarTeamError{code: code}}, time.Now()
	}
	core, err := self.core()
	if err != nil {
		return refused(SidecarTeamErrorSignedOut)
	}
	identity := core.Identity()
	if identity == nil {
		return refused(SidecarTeamErrorSignedOut)
	}
	memberId, held := core.OwnMemberId()
	var state *sidecar.ConfigState
	if config := self.config(); config != nil {
		state = config.State()
	}
	if !held || state == nil {
		// another device lets this browser in first
		return refused(SidecarTeamAccessNotHeld)
	}
	facts := &sidecarTeamFacts{
		networkId: connect.Id(identity.NetworkId).String(),
		memberId:  connect.Id(memberId).String(),
		team:      true,
		standing: sidecarTeamStanding{
			member: true, readsConfig: true, offline: core.Status().State == sidecar.SidecarStateOffline,
		},
		unread: map[string]*sidecarTeamError{},
	}
	if row := state.Member(memberId); row != nil {
		facts.standing.role, facts.standing.roleSigned = sidecarMailRoleWord(row.GetRole()), true
	}
	facts.owedMemberIds = self.owedMemberIds(core, state)
	_, stamp := self.owner.teamNames.all()
	facts.peopleStamp = 1 + state.Pin().GetVersion() + stamp
	return facts, time.Now()
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamAccessPageSource) access(ctx context.Context) (*sidecarTeamAccess, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	read, err := core.TeamAccess()
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	access := sidecarTeamAccessOf(read)
	names, _ := self.owner.teamNames.all()
	maps.Copy(access.emails, names)
	return access, nil
}

// See sidecarTeamAuditSource. The Team's events are the page's own, over its sign-in: this is all that the Worker's core
// adds to them.
func (self *sidecarTeamAccessPageSource) decided(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	entries, err := core.AclLog()
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	listed, _ := self.owner.teamNames.all()
	names := map[[16]byte]string{}
	for memberId, address := range listed {
		if id, err := sidecar.ParseId(memberId); err == nil {
			names[id] = address
		}
	}
	return sidecarTeamDecidedRows(sidecarTeamConfigVersionsOf(entries), names, core.TeamAccess), nil
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamAccessPageSource) check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	asked, err := sidecarTeamAccessQuestionOf(question)
	if err != nil {
		return nil, err
	}
	read, err := core.CheckTeamAccess(asked)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	return sidecarTeamAccessAnswerOf(read), nil
}

// See sidecarTeamSource: the policy is held here, so looking again is all there is.
func (self *sidecarTeamAccessPageSource) refresh() {
	for _, changed := range self.asked.Get() {
		changed()
	}
}

// Says the address of one of the Team's people, as the page's own sign-in reads it, for every page of the Team
// (sidecar_team_page_names.go).
func (self *SidecarTeamRolesViewController) NamePerson(memberId string, email string) {
	memberId = idTextOf(memberId)
	self.reading.source.(*sidecarTeamAccessPageSource).owner.teamNames.say(memberId, email)
}

// Says the address of one of the Team's people (SidecarTeamRolesViewController.NamePerson).
func (self *SidecarTeamRulesViewController) NamePerson(memberId string, email string) {
	memberId = idTextOf(memberId)
	self.reading.source.(*sidecarTeamAccessPageSource).owner.teamNames.say(memberId, email)
}

// Says the address of one of the Team's people (SidecarTeamRolesViewController.NamePerson).
func (self *SidecarTeamAuditViewController) NamePerson(memberId string, email string) {
	memberId = idTextOf(memberId)
	self.reading.source.(*sidecarTeamAccessPageSource).owner.teamNames.say(memberId, email)
}
