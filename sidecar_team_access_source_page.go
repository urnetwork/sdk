//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_access_source_page.go -- a Team's roles and access rules in ur.io's page Worker, to read: the policy
// that the Worker's own core verified, as a member device of the Team has it (sidecar_team_access_source.go).
//
//   - It changes nothing and signs nothing: a page is told not_here for each of those acts. Whoever controls what the
//     key origin serves acts as the member there (DESIGN.md's list of risks), and whether that may reach who
//     administers a Team is the owner's to decide.
//   - The Worker has no Api, so a person whom the policy names by id alone has no address here. The page knows the
//     Team's people from its own sign-in and says their addresses (NamePerson). They are shown and searched, and
//     nothing is decided by them.
//   - Every other screen of a Team is the page's, over its sign-in (sidecar_team_page_js.go).

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The most people whose addresses the page may say.
const sidecarTeamPagePeopleCount = 5000

// See sidecarTeamAccessSource. Every other source of a Team's screens is none here. Safe for concurrent use.
type sidecarTeamAccessPageSource struct {
	sidecarTeamNoSource
	owner *Sidecar

	stateLock sync.Mutex
	// the addresses that the page said, by member id
	emails map[string]string
	// who hears a change, by the listener's own number
	listeners  map[int]func()
	listenedId int
}

func newSidecarTeamViewSource(owner *Sidecar, api *Api) *sidecarTeamAccessPageSource {
	return &sidecarTeamAccessPageSource{owner: owner, emails: map[string]string{}, listeners: map[int]func(){}}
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
	events := self.owner.AddEventListener(follow)
	id := func() int {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listenedId += 1
		self.listeners[self.listenedId] = changed
		return self.listenedId
	}()
	follow.follow()
	return newSub(func() {
		events.Close()
		follow.close()
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.listeners, id)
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
			member: true, readsConfig: true, readsAlone: true, offline: core.Status().State == sidecar.SidecarStateOffline,
		},
		unread: map[string]*sidecarTeamError{},
	}
	if row := state.Member(memberId); row != nil {
		facts.standing.role, facts.standing.roleSigned = sidecarMailRoleWord(row.GetRole()), true
	}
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
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	maps.Copy(access.emails, self.emails)
	return access, nil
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
	self.stateLock.Lock()
	listeners := slices.Collect(maps.Values(self.listeners))
	self.stateLock.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// Takes a person's address as the page knows it. One that is no member's id, and one past the most, is left out.
func (self *sidecarTeamAccessPageSource) namePerson(memberId string, email string) {
	id, err := connect.ParseId(memberId)
	if err != nil || email == "" {
		return
	}
	named := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		last, known := self.emails[id.String()]
		if last == email || !known && sidecarTeamPagePeopleCount <= len(self.emails) {
			return false
		}
		self.emails[id.String()] = email
		return true
	}()
	if named {
		self.refresh()
	}
}

// Says the address of one of the Team's people, as the page's own sign-in reads it (sidecarTeamAccessPageSource).
func (self *SidecarTeamRolesViewController) NamePerson(memberId string, email string) {
	self.reading.source.(*sidecarTeamAccessPageSource).namePerson(memberId, email)
}

// Says the address of one of the Team's people, as the page's own sign-in reads it (sidecarTeamAccessPageSource).
func (self *SidecarTeamRulesViewController) NamePerson(memberId string, email string) {
	self.reading.source.(*sidecarTeamAccessPageSource).namePerson(memberId, email)
}
