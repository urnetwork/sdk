//go:build !ios_extension

package sdk

// sidecar_team_view_controller.go -- the Team (DESIGN-UI.md's TM1) and what
// Account shows of it (A3): what the network is, the person's role, the seats,
// what waits for the person, the rows this role has with their counts, the
// person's other networks, and the Team's deletion.
//
//   - The rows and what is offered come from one table (sidecar_team_rights.go)
//     and the role the network's config signs. A role that has not got something
//     sees no row for it.
//   - The Team is read once for the page. A part that could not be read keeps
//     what it last held, and says so where it holds nothing.
//   - The deletion is bound to the Team, the member and the sign-in it was opened
//     for. Whether the person is its Owner is checked as it opens and again as it
//     is confirmed, the name must be typed exactly, and it is sent once. An app
//     hears that the Team is gone even when its screen is not there any more
//     (SidecarTeamDeletedListener), since the sign-in must end with it.

import (
	"context"
	"errors"
	"slices"
	"time"
)

// What the network is to the person (SidecarTeamSnapshot.AccountId).
const (
	// not read yet
	SidecarTeamAccountUnknown = "unknown"
	// a network of the person's own, which can become a team
	SidecarTeamAccountPersonal = "personal"
	SidecarTeamAccountMember   = "member"
	// a team, and a sign-in from before it was one: sign in again for the rest
	SidecarTeamAccountStanding = "standing"
)

// The Team page's sections and rows, by id.
const (
	SidecarTeamSectionPeople   = "people"
	SidecarTeamSectionAccess   = "access"
	SidecarTeamSectionSettings = "settings"

	SidecarTeamRowPeople           = "people"
	SidecarTeamRowDevices          = "devices"
	SidecarTeamRowWaiting          = "waiting"
	SidecarTeamRowProjects         = "projects"
	SidecarTeamRowAgents           = "agents"
	SidecarTeamRowAuthKeys         = "auth_keys"
	SidecarTeamRowOauthClients     = "oauth_clients"
	SidecarTeamRowRoles            = "roles"
	SidecarTeamRowAccessRules      = "access_rules"
	SidecarTeamRowIdentityProvider = "identity_provider"
	SidecarTeamRowCustomDomain     = "custom_domain"
	SidecarTeamRowAuditLog         = "audit_log"
	SidecarTeamRowBilling          = "billing"
	// the switch that SidecarTeamSnapshot.Charges has
	SidecarTeamRowCharges = "charges"
	// the switch that SidecarTeamSnapshot.OwnKeys has
	SidecarTeamRowOwnKeys = "own_keys"
)

// What waits for the person (SidecarTeamAttention.Id).
const (
	// devices to approve
	SidecarTeamAttentionWaiting = "waiting"
	// people the server removed whose removal is not signed
	SidecarTeamAttentionRemovals = "removals"
	// other admins' changes to sign, which the access rules' page lists
	SidecarTeamAttentionChanges = "changes"
)

// Where a deletion or a switch of networks is (StateId).
const (
	// whether the person may is being checked
	SidecarTeamStepChecking = "checking"
	// waits for the person
	SidecarTeamStepConfirm = "confirm"
	SidecarTeamStepSending = "sending"
	SidecarTeamStepDone    = "done"
	SidecarTeamStepFailed  = "failed"
	// a waiting device shows another number (SidecarTeamWaitingRequest)
	SidecarTeamStepMismatch = "mismatch"
	// whether to refuse a waiting device waits for the person (SidecarTeamWaitingRequest)
	SidecarTeamStepRefuse = "refuse"
	// the Team's sign-in can be repaired: the app opens the repair
	// (Api.OpenTeamRepairViewController)
	SidecarTeamStepRepair = "repair"
)

// Why one of the person's Teams is closed to them now
// (SidecarTeamClosedNetworkRow.ReasonId).
const (
	// an admin of the Team has not let them in yet
	SidecarTeamClosedAwaitsAdmin = "awaits_admin"
	// every seat the Team pays for is taken
	SidecarTeamClosedAwaitsSeat = "awaits_seat"
	// their last sign-in through the Team's provider is too long ago
	SidecarTeamClosedSignInDue = "sign_in_due"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamViewListener interface {
	TeamChanged()
}

// Hears that the Team a person deleted is gone, once, on a Go thread, whether
// or not the screen it was deleted from is still open.
type SidecarTeamDeletedListener interface {
	TeamDeleted(networkId string)
}

// One row of the Team page.
type SidecarTeamRow struct {
	// a SidecarTeamRow* value
	Id string `json:"id"`
	// how many there are, and whether there are more than that
	HasCount  bool  `json:"has_count"`
	Count     int64 `json:"count"`
	CountOver bool  `json:"count_over"`
	// the row opens its screen
	Enabled bool `json:"enabled"`
	// why it does not, or why its count is not known; "" for neither
	ReasonId string `json:"reason_id"`
}

type SidecarTeamRowList struct {
	exportedList[*SidecarTeamRow]
}

// A titled group of rows.
type SidecarTeamSection struct {
	// a SidecarTeamSection* value
	Id   string              `json:"id"`
	Rows *SidecarTeamRowList `json:"rows"`
}

type SidecarTeamSectionList struct {
	exportedList[*SidecarTeamSection]
}

// One thing that waits for the person.
type SidecarTeamAttention struct {
	// a SidecarTeamAttention* value
	Id    string `json:"id"`
	Count int64  `json:"count"`
}

type SidecarTeamAttentionList struct {
	exportedList[*SidecarTeamAttention]
}

// One of the person's networks (A3's switcher).
type SidecarTeamNetworkRow struct {
	NetworkId string `json:"network_id"`
	// written by a person: shown as it is, never as this app's own words
	Name string `json:"name"`
	// a SidecarTeamRole* value, as the server has it
	RoleId string `json:"role_id"`
	// free, pro or team
	TierId string `json:"tier_id"`
	// the network of this sign-in
	Current bool `json:"current"`
}

type SidecarTeamNetworkRowList struct {
	exportedList[*SidecarTeamNetworkRow]
}

// One of the person's Teams that they don't sign in to now.
type SidecarTeamClosedNetworkRow struct {
	NetworkId string `json:"network_id"`
	// written by a person: shown as it is, never as this app's own words
	Name string `json:"name"`
	// a SidecarTeamRole* value, as the server has it
	RoleId string `json:"role_id"`
	// a SidecarTeamClosed* value, or one that a later server has
	ReasonId string `json:"reason_id"`
	// an Owner can ask to repair the Team's sign-in (RepairSignIn)
	CanRepair bool `json:"can_repair"`
}

type SidecarTeamClosedNetworkRowList struct {
	exportedList[*SidecarTeamClosedNetworkRow]
}

// The change to another network.
type SidecarTeamSwitch struct {
	NetworkId string `json:"network_id"`
	// a SidecarTeamStep* value
	StateId string `json:"state_id"`
	// the sign-in for the network, once done: a secret, gone when the screen
	// closes
	ByJwt string `json:"by_jwt"`
	// a SidecarTeamError* value or a route's own, once failed
	ErrorId string `json:"error_id"`
	// the server's words with it, "" for none
	ErrorMessage string `json:"error_message"`
	// refused, and the person is an Owner who can ask to repair the Team's
	// sign-in (RepairSignIn)
	CanRepair bool `json:"can_repair"`
}

// The Team's deletion while it is open.
type SidecarTeamDeletion struct {
	// this opening's own, which SetDeletionName, ConfirmDeletion and
	// CancelDeletion name
	Id int64 `json:"id"`
	// a SidecarTeamStep* value
	StateId     string `json:"state_id"`
	NetworkId   string `json:"network_id"`
	NetworkName string `json:"network_name"`
	// the name typed is the Team's, and nothing is in the way
	CanConfirm   bool   `json:"can_confirm"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The Team page as it is now.
type SidecarTeamSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarTeamAccount* value
	AccountId string `json:"account_id"`
	// written by a person
	NetworkName string `json:"network_name"`
	// a SidecarTeamRole* value, "" while it is not verified
	RoleId string `json:"role_id"`
	// free, pro or team, "" while it is not known
	TierId     string `json:"tier_id"`
	SeatsKnown bool   `json:"seats_known"`
	SeatsPaid  int64  `json:"seats_paid"`
	SeatsUsed  int64  `json:"seats_used"`
	// no seat is free: who is invited joins once there is one
	SeatsFull bool `json:"seats_full"`

	// how far this device is with the check of the network's log, nil for no check:
	// until it is through, no role is verified here and nothing can be changed
	Checking *SidecarTeamChecking `json:"checking"`

	// what waits for the person, the most urgent first
	Attention *SidecarTeamAttentionList `json:"attention"`
	// a SidecarTeamAdmins* value for whoever may remove people, "" for a Team that
	// can lose an admin. With one_left the removals' card says why to sign now;
	// short is said by itself, whether or not a removal is listed
	AdminsStandingId string                  `json:"admins_standing_id"`
	Sections         *SidecarTeamSectionList `json:"sections"`

	// what the row SidecarTeamRowCharges shows, nil where there is none
	Charges *SidecarTeamCharges `json:"charges"`
	// what the row SidecarTeamRowOwnKeys shows, nil where there is none
	OwnKeys *SidecarTeamOwnKeys `json:"own_keys"`

	// Add to the team, the page's primary
	ShowAdd     bool   `json:"show_add"`
	AddReasonId string `json:"add_reason_id"`
	// Join a Team, for a person whose network is their own
	ShowJoin bool `json:"show_join"`
	// "Plan it with us"
	ShowServices bool `json:"show_services"`
	// Leave the Team, which has a sheet of its own (OpenTeamLeaveViewController)
	ShowLeave     bool   `json:"show_leave"`
	LeaveReasonId string `json:"leave_reason_id"`
	// Delete Team
	ShowDelete     bool                 `json:"show_delete"`
	DeleteReasonId string               `json:"delete_reason_id"`
	Deletion       *SidecarTeamDeletion `json:"deletion"`

	// the person's networks, once OpenNetworks asked for them
	NetworksRead *SidecarReadState          `json:"networks_read"`
	Networks     *SidecarTeamNetworkRowList `json:"networks"`
	// the person has more than are listed
	NetworksMore bool `json:"networks_more"`
	// their Teams that are closed to them now, beside those
	NetworksClosed *SidecarTeamClosedNetworkRowList `json:"networks_closed"`
	Switching      *SidecarTeamSwitch               `json:"switching"`
}

// The Team's deletion in the state. Immutable.
type sidecarTeamDeletion struct {
	id     int64
	step   string
	target sidecarTeamTarget
	typed  string
	err    *sidecarTeamError
}

// A change of networks in the state. Immutable.
type sidecarTeamSwitch struct {
	networkId string
	step      string
	byJwt     string
	canRepair bool
	err       *sidecarTeamError
}

type sidecarTeamViewState struct {
	read         sidecarRead
	facts        *sidecarTeamFacts
	waitingKnown bool
	waitingCount int64
	checking     *SidecarTeamChecking
	networksRead sidecarRead
	networks     sidecarTeamNetworks
	switching    *sidecarTeamSwitch
	deletion     *sidecarTeamDeletion
	charges      sidecarTeamChargesState
	ownKeys      sidecarTeamOwnKeysState
	changesRead  sidecarRead
	changesCount int64
	// the projects that the Team's people show each other, -1 where a Team has none of it here
	projectsRead  sidecarRead
	projectsCount int64
	// the sessions that they show each other, in the same way
	agentsRead  sidecarRead
	agentsCount int64
}

// The controller. Safe for concurrent use.
type SidecarTeamViewController struct {
	*sidecarView[sidecarTeamViewState]
	source sidecarTeamOverviewSource

	// the goroutine's own
	reading        *sidecarTeamReading[sidecarTeamViewState]
	networkReader  *sidecarReader[sidecarTeamViewState, sidecarTeamNetworks]
	chargesReader  *sidecarReader[sidecarTeamViewState, sidecarTeamChargesNow]
	ownKeysReader  *sidecarReader[sidecarTeamViewState, sidecarTeamOwnKeysNow]
	changesReader  *sidecarReader[sidecarTeamViewState, int64]
	projectsReader *sidecarReader[sidecarTeamViewState, int64]
	projectsPace   sidecarViewPace
	agentsReader   *sidecarReader[sidecarTeamViewState, int64]
	agentsPace     sidecarViewPace
	changesPace    sidecarViewPace
	ownerAsks      sidecarViewAsks
	switches       sidecarViewSends
	deletions      sidecarViewSends
	nextDeletionId int64
	// the member the switch was read for since the screen opened
	chargesOf     string
	chargesSends  sidecarViewSends
	nextChargesId int64
	ownKeysSends  sidecarViewSends
	nextOwnKeysId int64
}

// The Team of the person signed in to api, on this device's sidecar. Close it
// with the screen; a new sign-in opens another.
func (self *Sidecar) OpenTeamViewController(api *Api) *SidecarTeamViewController {
	return newSidecarTeamViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamViewController(ctx context.Context, source sidecarTeamOverviewSource, member sidecarViewMember) *SidecarTeamViewController {
	self := &SidecarTeamViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamViewState{}, sidecarViewHooks[sidecarTeamViewState]{
		member: member,
		left: func(state *sidecarTeamViewState) {
			state.facts = &sidecarTeamFacts{refused: &sidecarTeamError{code: SidecarTeamErrorSignedOut}}
			state.read.fail(sidecarTeamReadError(state.facts.refused, false), time.Time{})
		},
		start:  self.start,
		stop:   self.stop,
		forget: forgetSidecarTeamView,
	})
	self.reading = &sidecarTeamReading[sidecarTeamViewState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamViewState) *sidecarRead { return &state.read },
		factsOf: func(state *sidecarTeamViewState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	self.networkReader = &sidecarReader[sidecarTeamViewState, sidecarTeamNetworks]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamViewState) *sidecarRead { return &state.networksRead },
		read: func(ctx context.Context) (sidecarTeamNetworks, error) {
			networks, err := self.source.networks(ctx)
			if err != nil {
				return sidecarTeamNetworks{}, sidecarTeamReadError(err, self.offline())
			}
			return networks, nil
		},
		set: func(state *sidecarTeamViewState, answer sidecarTeamNetworks) bool {
			state.networks = answer
			return len(answer.memberships) == 0
		},
	}
	self.chargesReader = self.newChargesReader()
	self.ownKeysReader = self.newOwnKeysReader()
	self.changesReader = self.newChangesReader()
	self.projectsReader = self.newShownReader(self.source.projectCount, func(state *sidecarTeamViewState) (*sidecarRead, *int64) {
		return &state.projectsRead, &state.projectsCount
	})
	self.agentsReader = self.newShownReader(self.source.agentCount, func(state *sidecarTeamViewState) (*sidecarRead, *int64) {
		return &state.agentsRead, &state.agentsCount
	})
	return self
}

// Reads how many of one kind the Team's people show each other into partOf's count, -1 where a Team has none of it here.
func (self *SidecarTeamViewController) newShownReader(
	countOf func(ctx context.Context) (int64, error),
	partOf func(state *sidecarTeamViewState) (*sidecarRead, *int64),
) *sidecarReader[sidecarTeamViewState, int64] {
	return &sidecarReader[sidecarTeamViewState, int64]{
		view: self.sidecarView,
		readOf: func(state *sidecarTeamViewState) *sidecarRead {
			read, _ := partOf(state)
			return read
		},
		read: func(ctx context.Context) (int64, error) {
			count, err := countOf(ctx)
			var refused *sidecarReadError
			switch {
			case errors.As(err, &refused) && refused.state != "":
				return -1, nil
			case err != nil:
				// the row stays as it was: its page says why they can't be read
				return 0, &sidecarReadError{offline: self.offline()}
			}
			return count, nil
		},
		set: func(state *sidecarTeamViewState, count int64) bool {
			_, held := partOf(state)
			*held = count
			return count <= 0
		},
	}
}

// The sign-in for another network does not outlive the screen.
func forgetSidecarTeamView(state *sidecarTeamViewState) {
	state.switching = nil
	if state.read.hidden != "" {
		state.waitingKnown = false
		state.waitingCount = 0
		state.charges = sidecarTeamChargesState{}
		state.checking = nil
		state.ownKeys = sidecarTeamOwnKeysState{}
		state.changesRead, state.changesCount = sidecarRead{}, 0
		state.projectsRead, state.projectsCount = sidecarRead{}, 0
		state.agentsRead, state.agentsCount = sidecarRead{}, 0
	}
	if state.networksRead.hidden != "" {
		state.networks = sidecarTeamNetworks{}
	}
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamViewController) AddListener(listener SidecarTeamViewListener) Sub {
	return self.listen(listener.TeamChanged)
}

func (self *SidecarTeamViewController) start() {
	self.chargesOf = ""
	self.keep(self.source.listenOwnKeys(func() {
		self.do(func() { self.readOwnKeys(true) })
	}))
	self.keep(self.source.listenWaiting(func(count int64) {
		self.do(func() {
			self.change(func(state *sidecarTeamViewState) {
				state.waitingKnown = true
				state.waitingCount = count
			})
		})
	}))
	if self.current().checking != nil {
		// it is told again where it still runs, and nothing is of one that ended meanwhile
		self.change(func(state *sidecarTeamViewState) { state.checking = nil })
	}
	self.keep(self.source.listenChecking(func(checking *SidecarTeamChecking) {
		self.do(func() {
			self.change(func(state *sidecarTeamViewState) {
				state.checking = checking
			})
			if checking == nil {
				// the roles are verified now
				self.reading.take()
			}
		})
	}))
	self.reading.start()
}

func (self *SidecarTeamViewController) stop() {
	self.dropDeletion()
	self.dropCharges()
}

func (self *SidecarTeamViewController) offline() bool {
	facts := self.current().facts
	return facts != nil && facts.standing.offline
}

// Reads the Team again, as the person asked.
func (self *SidecarTeamViewController) Refresh() {
	self.do(func() {
		self.reading.refresh()
		self.readCharges(true)
		self.readOwnKeys(true)
		if self.current().networksRead.answered {
			self.networkReader.ask(true)
		}
	})
}

// Reads the person's networks for the switcher (A3).
func (self *SidecarTeamViewController) OpenNetworks() {
	self.do(func() {
		self.networkReader.ask(true)
	})
}

// Signs in to another of the person's networks: Switching has the sign-in once it
// is done, and the app starts that network's session with it, as for a second
// account.
func (self *SidecarTeamViewController) SwitchNetwork(networkId string) {
	networkId = idTextOf(networkId)
	self.do(func() {
		state := self.current()
		if state.switching != nil && state.switching.step == SidecarTeamStepSending || self.offline() {
			return
		}
		listed := slices.ContainsFunc(state.networks.memberships, func(membership sidecarTeamMembership) bool {
			return membership.networkId == networkId
		})
		if !listed || state.facts != nil && state.facts.networkId == networkId {
			return
		}
		self.change(func(state *sidecarTeamViewState) {
			state.switching = &sidecarTeamSwitch{networkId: networkId, step: SidecarTeamStepSending}
		})
		sidecarViewSend(self.sidecarView, &self.switches, func(ctx context.Context) (sidecarTeamSwitched, error) {
			return self.source.switchNetwork(ctx, networkId)
		}, func(switched sidecarTeamSwitched, err error) {
			self.change(func(state *sidecarTeamViewState) {
				if state.switching == nil || state.switching.networkId != networkId {
					// the screen closed: the sign-in is not wanted any more
					return
				}
				if err != nil {
					state.switching = &sidecarTeamSwitch{networkId: networkId, step: SidecarTeamStepFailed, canRepair: switched.canRepair, err: sidecarTeamErrorOf(err)}
					return
				}
				state.switching = &sidecarTeamSwitch{networkId: networkId, step: SidecarTeamStepDone, byJwt: switched.byJwt}
			})
		})
	})
}

// Asks to repair the sign-in of a Team whose own provider keeps its Owner out:
// one that a switch was refused by, or a closed one, where CanRepair is set. No
// sign-in comes of it. Once Switching is at SidecarTeamStepRepair, the app opens
// the Team's sign-in page alone (Api.OpenTeamRepairViewController). It takes a
// full and recent sign-in of the person's own, else SidecarTeamErrorSignInAgain.
func (self *SidecarTeamViewController) RepairSignIn(networkId string) {
	networkId = idTextOf(networkId)
	self.do(func() {
		state := self.current()
		if self.offline() || !state.canRepair(networkId) {
			return
		}
		self.change(func(state *sidecarTeamViewState) {
			state.switching = &sidecarTeamSwitch{networkId: networkId, step: SidecarTeamStepSending, canRepair: true}
		})
		sidecarViewSend(self.sidecarView, &self.switches, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.repairSignIn(ctx, networkId)
		}, func(_ struct{}, err error) {
			self.change(func(state *sidecarTeamViewState) {
				if state.switching == nil || state.switching.networkId != networkId {
					return
				}
				if err != nil {
					state.switching = &sidecarTeamSwitch{networkId: networkId, step: SidecarTeamStepFailed, canRepair: true, err: sidecarTeamErrorOf(err)}
					return
				}
				state.switching = &sidecarTeamSwitch{networkId: networkId, step: SidecarTeamStepRepair}
			})
		})
	})
}

// The person stays in this network after all, as when they cancel what signing out of
// it asks. The other network's sign-in is forgotten, and they can choose again.
func (self *SidecarTeamViewController) StayHere() {
	self.do(func() {
		if self.current().switching != nil {
			self.change(func(state *sidecarTeamViewState) { state.switching = nil })
		}
	})
}

// Opens the Team's deletion, once this device has checked that the person is
// its Owner.
func (self *SidecarTeamViewController) OpenDeletion() {
	self.do(func() {
		state := self.current()
		if state.facts == nil || state.facts.standing.not(sidecarTeamActDelete) != "" {
			return
		}
		target := state.facts.target()
		if target.networkId == "" || target.networkName == "" || target.memberId == "" {
			return
		}
		if state.deletion != nil && state.deletion.step != SidecarTeamStepFailed {
			return
		}
		self.nextDeletionId += 1
		id := self.nextDeletionId
		self.setDeletion(&sidecarTeamDeletion{id: id, step: SidecarTeamStepChecking, target: target})
		sidecarViewAsk(self.sidecarView, &self.ownerAsks, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.owns(ctx, target)
		}, func(_ struct{}, err error) {
			deletion := self.deletion(id, SidecarTeamStepChecking)
			if deletion == nil {
				return
			}
			next := *deletion
			next.step = SidecarTeamStepConfirm
			if err != nil {
				next.step = SidecarTeamStepFailed
				next.err = sidecarTeamErrorOf(err)
				self.reading.refresh()
			}
			self.setDeletion(&next)
		})
	})
}

// The deletion that is open as id at step, nil for none.
func (self *SidecarTeamViewController) deletion(id int64, step string) *sidecarTeamDeletion {
	deletion := self.current().deletion
	if deletion == nil || deletion.id != id || deletion.step != step {
		return nil
	}
	return deletion
}

func (self *SidecarTeamViewController) setDeletion(deletion *sidecarTeamDeletion) {
	self.change(func(state *sidecarTeamViewState) {
		state.deletion = deletion
	})
}

// The name as it is typed in the deletion of id.
func (self *SidecarTeamViewController) SetDeletionName(id int64, name string) {
	self.do(func() {
		if deletion := self.deletion(id, SidecarTeamStepConfirm); deletion != nil {
			next := *deletion
			next.typed = name
			self.setDeletion(&next)
		}
	})
}

// Closes the deletion of id, unless it is sent already.
func (self *SidecarTeamViewController) CancelDeletion(id int64) {
	self.do(func() {
		if deletion := self.current().deletion; deletion != nil && deletion.id == id {
			self.dropDeletion()
		}
	})
}

// Closes a deletion that is not sent.
func (self *SidecarTeamViewController) dropDeletion() {
	self.ownerAsks.drop()
	if deletion := self.current().deletion; deletion != nil && deletion.step != SidecarTeamStepSending && deletion.step != SidecarTeamStepDone {
		self.setDeletion(nil)
	}
}

// Whether the deletion can be confirmed now.
func (self *sidecarTeamViewState) canDelete() bool {
	return self.deletion != nil && self.deletion.step == SidecarTeamStepConfirm && self.deletion.typed == self.deletion.target.networkName &&
		self.facts != nil && self.facts.target() == self.deletion.target && self.facts.standing.not(sidecarTeamActDelete) == ""
}

// Deletes the Team of the deletion id, once the name typed is exactly its name.
// That the person is its Owner is checked again before it is sent. It is sent
// once: after a refusal or an answer that was lost the person opens another.
// listener hears that the Team is gone, whatever became of this screen.
func (self *SidecarTeamViewController) ConfirmDeletion(id int64, listener SidecarTeamDeletedListener) {
	self.do(func() {
		if self.deletion(id, SidecarTeamStepConfirm) == nil || !self.current().canDelete() {
			return
		}
		sending := *self.current().deletion
		sending.step = SidecarTeamStepSending
		self.setDeletion(&sending)
		target := sending.target
		sidecarViewSend(self.sidecarView, &self.deletions, func(ctx context.Context) (struct{}, error) {
			if err := self.source.owns(ctx, target); err != nil {
				return struct{}{}, err
			}
			if err := self.source.deleteTeam(ctx, target); err != nil {
				return struct{}{}, err
			}
			if listener != nil {
				listener.TeamDeleted(target.networkId)
			}
			return struct{}{}, nil
		}, func(_ struct{}, err error) {
			if self.deletion(id, SidecarTeamStepSending) == nil {
				return
			}
			next := sending
			next.step = SidecarTeamStepDone
			if err != nil {
				next.step = SidecarTeamStepFailed
				next.err = sidecarTeamErrorOf(err)
				self.reading.refresh()
			}
			self.setDeletion(&next)
		})
	})
}

// A deletion ends when what it was opened for is not so any more.
func (self *SidecarTeamViewController) factsMoved(facts *sidecarTeamFacts) {
	self.readChanges()
	if facts.refused == nil && facts.team && facts.memberId != "" {
		// a project can be shown at any time, and the Team moves with it
		sidecarViewPaced(self.sidecarView, &self.projectsPace, func() { self.projectsReader.ask(false) })
		sidecarViewPaced(self.sidecarView, &self.agentsPace, func() { self.agentsReader.ask(false) })
	}
	if memberId := self.current().chargesMemberId(); memberId != self.chargesOf {
		self.chargesOf = memberId
		self.readCharges(false)
		self.readOwnKeys(false)
	}
	deletion := self.current().deletion
	if deletion == nil || deletion.step == SidecarTeamStepSending || deletion.step == SidecarTeamStepDone {
		return
	}
	if facts.target() != deletion.target || deletion.step != SidecarTeamStepFailed && !facts.standing.sees(sidecarTeamActDelete) {
		self.dropDeletion()
	}
}

// The snapshot now, whole.
func (self *SidecarTeamViewController) GetSnapshot() *SidecarTeamSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now. It has no long list, so it is the same whatever version the
// app holds.
func (self *SidecarTeamViewController) GetSnapshotSince(version int64) *SidecarTeamSnapshot {
	state, nowVersion, _ := self.since(version)
	return state.snapshot(nowVersion)
}

// Whether an Owner may ask to repair this closed Team's sign-in. The server
// decides it again.
func (self *sidecarTeamClosed) canRepair() bool {
	return self.role == SidecarTeamRoleOwner && self.reason == SidecarTeamClosedSignInDue
}

// Whether the person may ask to repair the network's sign-in now.
func (self *sidecarTeamViewState) canRepair(networkId string) bool {
	if switching := self.switching; switching != nil {
		if switching.step == SidecarTeamStepSending {
			return false
		}
		if switching.networkId == networkId && switching.canRepair {
			return true
		}
	}
	return slices.ContainsFunc(self.networks.closed, func(team sidecarTeamClosed) bool {
		return team.networkId == networkId && team.canRepair()
	})
}

func (self *sidecarTeamViewState) snapshot(version int64) *SidecarTeamSnapshot {
	snapshot := &SidecarTeamSnapshot{
		Version:      version,
		Read:         sidecarTeamReadState(&self.read),
		AccountId:    SidecarTeamAccountUnknown,
		Attention:    &SidecarTeamAttentionList{},
		Sections:     &SidecarTeamSectionList{},
		NetworksRead: sidecarTeamReadState(&self.networksRead),
		Networks:     &SidecarTeamNetworkRowList{},
		NetworksMore: self.networks.more,

		NetworksClosed: &SidecarTeamClosedNetworkRowList{},
	}
	currentNetworkId := ""
	if facts := self.facts; facts != nil && facts.refused == nil {
		currentNetworkId = facts.networkId
		self.setTeam(snapshot, facts)
	}
	for _, membership := range self.networks.memberships {
		snapshot.Networks.Add(&SidecarTeamNetworkRow{
			NetworkId: membership.networkId,
			Name:      membership.name,
			RoleId:    membership.role,
			TierId:    membership.tier,
			Current:   membership.networkId == currentNetworkId,
		})
	}
	for _, team := range self.networks.closed {
		snapshot.NetworksClosed.Add(&SidecarTeamClosedNetworkRow{
			NetworkId: team.networkId, Name: team.name, RoleId: team.role, ReasonId: team.reason, CanRepair: team.canRepair(),
		})
	}
	if switching := self.switching; switching != nil {
		snapshot.Switching = &SidecarTeamSwitch{NetworkId: switching.networkId, StateId: switching.step, ByJwt: switching.byJwt, CanRepair: switching.canRepair}
		snapshot.Switching.ErrorId, snapshot.Switching.ErrorMessage = switching.err.snapshot()
	}
	if deletion := self.deletion; deletion != nil {
		snapshot.Deletion = &SidecarTeamDeletion{
			Id:          deletion.id,
			StateId:     deletion.step,
			NetworkId:   deletion.target.networkId,
			NetworkName: deletion.target.networkName,
			CanConfirm:  self.canDelete(),
		}
		snapshot.Deletion.ErrorId, snapshot.Deletion.ErrorMessage = deletion.err.snapshot()
	}
	return snapshot
}

func (self *sidecarTeamViewState) setTeam(snapshot *SidecarTeamSnapshot, facts *sidecarTeamFacts) {
	standing := &facts.standing
	if self.checking != nil {
		checking := *self.checking
		snapshot.Checking = &checking
	}
	snapshot.NetworkName = facts.networkName
	snapshot.TierId = facts.tier
	switch {
	case standing.member:
		snapshot.AccountId = SidecarTeamAccountMember
	case facts.team:
		snapshot.AccountId = SidecarTeamAccountStanding
	case facts.tier != "":
		snapshot.AccountId = SidecarTeamAccountPersonal
		snapshot.ShowJoin = true
	}
	if !standing.member {
		return
	}
	snapshot.RoleId = standing.shownRole()
	if standing.sees(sidecarTeamActReadSettings) {
		snapshot.SeatsKnown, snapshot.SeatsPaid, snapshot.SeatsUsed = facts.seatsKnown, facts.seatsPaid, facts.seatsUsed
		snapshot.SeatsFull = facts.seatsFull()
		snapshot.ShowServices = true
	}
	snapshot.ShowAdd = standing.sees(sidecarTeamActInvite)
	if snapshot.AddReasonId = standing.not(sidecarTeamActInvite); snapshot.AddReasonId == SidecarTeamNotHere {
		// the page behind it has other ways, and says so of the invite
		snapshot.AddReasonId = ""
	}
	// every member may, whatever the role and whether or not it is verified here
	snapshot.ShowLeave = true
	if standing.offline {
		snapshot.LeaveReasonId = SidecarTeamNotOffline
	}
	snapshot.ShowDelete = standing.sees(sidecarTeamActDelete)
	snapshot.DeleteReasonId = standing.not(sidecarTeamActDelete)
	if self.deletion != nil && (self.deletion.step == SidecarTeamStepSending || self.deletion.step == SidecarTeamStepDone) {
		snapshot.DeleteReasonId, snapshot.LeaveReasonId = SidecarTeamNotBusy, SidecarTeamNotBusy
	}

	// the card counts them and opens them, so the row is left out beside it
	waits := self.waitingKnown && 0 < self.waitingCount
	if waits {
		snapshot.Attention.Add(&SidecarTeamAttention{Id: SidecarTeamAttentionWaiting, Count: self.waitingCount})
	}
	if 0 < len(facts.owedMemberIds) && standing.sees(sidecarTeamActRemovePeople) {
		snapshot.Attention.Add(&SidecarTeamAttention{Id: SidecarTeamAttentionRemovals, Count: int64(len(facts.owedMemberIds))})
	}
	if standing.sees(sidecarTeamActRemovePeople) {
		snapshot.AdminsStandingId = facts.adminsStanding
	}
	if 0 < self.changesCount && standing.sees(sidecarTeamActRemovePeople) {
		snapshot.Attention.Add(&SidecarTeamAttention{Id: SidecarTeamAttentionChanges, Count: self.changesCount})
	}

	section := func(id string, rows ...*SidecarTeamRow) {
		list := &SidecarTeamRowList{}
		for _, row := range rows {
			if row != nil {
				list.Add(row)
			}
		}
		if 0 < list.Len() {
			snapshot.Sections.Add(&SidecarTeamSection{Id: id, Rows: list})
		}
	}
	// a row the role sees, with the count of its part
	row := func(act sidecarTeamAct, id string, count sidecarTeamCount, part string) *SidecarTeamRow {
		if !standing.sees(act) {
			return nil
		}
		return sidecarTeamRowOf(id, count, facts.unread[part])
	}
	var waitingRow *SidecarTeamRow
	if !waits {
		waitingRow = sidecarTeamRowOf(SidecarTeamRowWaiting, sidecarTeamCount{known: self.waitingKnown, count: self.waitingCount}, nil)
	}
	// for every member: whoever works in the Team can ask for access to what is shown
	var projectsRow *SidecarTeamRow
	if self.projectsRead.answered && 0 <= self.projectsCount {
		projectsRow = sidecarTeamRowOf(SidecarTeamRowProjects, sidecarTeamCount{known: true, count: self.projectsCount}, nil)
	}
	var agentsRow *SidecarTeamRow
	if self.agentsRead.answered && 0 <= self.agentsCount {
		agentsRow = sidecarTeamRowOf(SidecarTeamRowAgents, sidecarTeamCount{known: true, count: self.agentsCount}, nil)
	}
	section(SidecarTeamSectionPeople,
		row(sidecarTeamActReadPeople, SidecarTeamRowPeople, facts.people, sidecarTeamViewMembers),
		sidecarTeamRowOf(SidecarTeamRowDevices, facts.devices, facts.unread[sidecarTeamViewDevices]),
		waitingRow,
		projectsRow,
		agentsRow,
	)
	var ownKeysRow *SidecarTeamRow
	if snapshot.OwnKeys = self.ownKeysSnapshot(); snapshot.OwnKeys != nil {
		ownKeysRow = &SidecarTeamRow{Id: SidecarTeamRowOwnKeys, Enabled: true, ReasonId: snapshot.OwnKeys.ReasonId}
	}
	section(SidecarTeamSectionAccess,
		row(sidecarTeamActOwnKeys, SidecarTeamRowAuthKeys, facts.authKeys, sidecarTeamViewAuthKeys),
		row(sidecarTeamActManageKeys, SidecarTeamRowOauthClients, facts.oauthClients, sidecarTeamViewOauthClients),
		ownKeysRow,
		row(sidecarTeamActReadRules, SidecarTeamRowRoles, sidecarTeamCount{}, ""),
		row(sidecarTeamActReadRules, SidecarTeamRowAccessRules, sidecarTeamCount{}, ""),
	)
	var chargesRow *SidecarTeamRow
	if snapshot.Charges = self.chargesSnapshot(); snapshot.Charges != nil {
		chargesRow = &SidecarTeamRow{Id: SidecarTeamRowCharges, Enabled: true, ReasonId: snapshot.Charges.ReasonId}
	}
	section(SidecarTeamSectionSettings,
		row(sidecarTeamActReadSettings, SidecarTeamRowIdentityProvider, sidecarTeamCount{}, ""),
		row(sidecarTeamActReadSettings, SidecarTeamRowCustomDomain, sidecarTeamCount{}, ""),
		row(sidecarTeamActReadAudit, SidecarTeamRowAuditLog, sidecarTeamCount{}, ""),
		row(sidecarTeamActBuySeats, SidecarTeamRowBilling, sidecarTeamCount{}, ""),
		chargesRow,
	)
}

func sidecarTeamRowOf(id string, count sidecarTeamCount, unread *sidecarTeamError) *SidecarTeamRow {
	row := &SidecarTeamRow{Id: id, HasCount: count.known, Count: count.count, CountOver: count.over, Enabled: true}
	if unread != nil && !count.known {
		row.ReasonId = SidecarTeamNotUnread
	}
	return row
}

// The refusal's id and the server's words, for a snapshot.
func (self *sidecarTeamError) snapshot() (id string, message string) {
	if self == nil {
		return "", ""
	}
	return self.code, self.message
}
