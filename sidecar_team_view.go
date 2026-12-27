//go:build !ios_extension

package sdk

// sidecar_team_view.go -- what the Team screens' view controllers share
// (DESIGN-UI.md's A3, TM1 to TM4, TM8 and TM9): the Team as last read, in plain
// values, and the refusals of its calls. The sidecar core and the routes sit
// behind each controller's source (sidecar_team_view_source.go); a build that
// has neither answers not_built (sidecar_team_view_none.go).
//
// The person's sign-in is theirs alone: a controller opens with the Api of the
// device that is signed in, its view ends with that sign-in
// (sidecarViewHooks.member), and nothing here keeps a credential.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// The refusals a Team screen tells apart, beside the ids a route answers by
// itself (sidecar_team.go). Any other failure is SidecarTeamErrorFailed. Keep
// these untyped so gomobile exports them on every app platform.
const (
	SidecarTeamErrorFailed = "error"
	// the outcome is not known: it may have been done. Never sent again by
	// itself
	SidecarTeamErrorUnknown = "ambiguous"
	// the role does not have it, or no longer
	SidecarTeamErrorRole = "role"
	// what was confirmed is not what is true now: read it again
	SidecarTeamErrorChanged = "changed"
	// sign in again
	SidecarTeamErrorSignedOut = "signed_out"
	// nothing was done, and the person is still signed in: this act takes a recent
	// sign-in, after which the same press works
	SidecarTeamErrorSignInAgain = "sign_in_again"
	// the Team signs in through its own provider alone (TeamSsoRequiredErrorCode)
	SidecarTeamErrorOwnProvider = "team_sso_required"
	// the app is signed in to another network than this device's sidecar
	SidecarTeamErrorWrongNetwork = "wrong_network"
	// the plan's seats or limits do not allow it
	SidecarTeamErrorUpgrade = "upgrade"
	SidecarTeamErrorLimited = "rate_limited"
	// Teams are not available at this server
	SidecarTeamErrorUnavailable = "unavailable"
	// denied at the server, and the signature that ends it is owed
	SidecarTeamErrorSignatureOwed = "signature_owed"
	// this device can let nobody into the Team, so nobody is invited from it: it
	// waits to be let in itself, or its person's role does not have it
	SidecarTeamErrorNotInviter = "not_inviter"
	// this device could not keep the invite it made, so there is no link to give:
	// invite the person again
	SidecarTeamErrorInviteNotKept = "invite_not_kept"
)

// The route's own id for a read whose sign-in, config or enrollment moved while it
// ran, or whose check found a lock held.
const sidecarTeamViewSessionChanged = "session_changed"

// The route's own id for a request it does not take.
const sidecarTeamViewRequest = "request"

// The person closed the prompt for this computer's unlock: nothing was signed, and they know it.
const sidecarTeamViewNotUnlocked = "not_unlocked"

// Why a Team call was refused.
type sidecarTeamError struct {
	// a SidecarTeamError* value, or a route's own
	code string
	// the server's words, for a refusal that has some; shown under the app's own
	message string
	// how long to wait, for SidecarTeamErrorLimited
	retryAfterMillis int64
	// a SidecarPresenceKey* value, for SidecarTeamErrorPresence
	presenceId string
	// a removal that waits: the access can be ended now, and whose removals come
	// first
	canSuspend        bool
	unsignedMemberIds []string
}

// Why the person's unlock did not work, "" for another refusal.
func (self *sidecarTeamError) presence() string {
	if self == nil {
		return ""
	}
	return self.presenceId
}

func (self *sidecarTeamError) Error() string {
	return self.code
}

// The refusal that err is, for a snapshot.
func sidecarTeamErrorOf(err error) *sidecarTeamError {
	if err == nil {
		return nil
	}
	if errors.Is(err, errSidecarViewLeft) {
		return &sidecarTeamError{code: SidecarTeamErrorSignedOut}
	}
	var refusal *sidecarTeamError
	if errors.As(err, &refusal) {
		return refusal
	}
	return &sidecarTeamError{code: SidecarTeamErrorFailed}
}

// The refusal that a team route's status and body are, and the limit it names
// for one over a limit.
func sidecarTeamStatusError(status *connect.HttpStatusError) (refusal *sidecarTeamError, limitKey string) {
	refusal = &sidecarTeamError{code: SidecarTeamErrorFailed, message: string(status.Body)}
	switch status.StatusCode {
	case http.StatusUnauthorized:
		refusal.code = SidecarTeamErrorSignedOut
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		quota := &struct {
			LimitKey     string `json:"limit_key"`
			RetryAfterMs int64  `json:"retry_after_ms"`
			Upgrade      bool   `json:"upgrade"`
		}{}
		refusal.code = SidecarTeamErrorLimited
		if json.Unmarshal(status.Body, quota) == nil {
			refusal.retryAfterMillis, refusal.message, limitKey = max(quota.RetryAfterMs, 0), "", quota.LimitKey
		}
		if quota.Upgrade || status.StatusCode == http.StatusPaymentRequired {
			refusal.code = SidecarTeamErrorUpgrade
		}
	case http.StatusForbidden:
		// the role gate's own words or the route's: either way the person stays
		// signed in
		refusal.code = SidecarTeamErrorRole
		if sidecarTeamAsksSignIn(status) {
			refusal.code, refusal.message = SidecarTeamErrorSignInAgain, ""
		}
	case http.StatusServiceUnavailable:
		refusal.code = SidecarTeamErrorUnavailable
	case http.StatusBadRequest:
		refusal.code = sidecarTeamViewRequest
	}
	return refusal, limitKey
}

// Whether the same read can be made again and answer: nothing about the person,
// the network or the role is said by the failure.
func (self *sidecarTeamError) passing() bool {
	switch self.code {
	case SidecarTeamErrorFailed, SidecarTeamErrorLimited, SidecarTeamErrorUnavailable, sidecarTeamViewRequest:
		return true
	}
	return false
}

// A read's failure as the screen's read state takes it. What is held stays for a
// failure that passes, and is hidden for one that says it is not this person's
// to see.
func sidecarTeamReadError(err error, offline bool) error {
	refusal := sidecarTeamErrorOf(err)
	switch {
	case refusal.code == SidecarTeamErrorRole:
		return &sidecarReadError{state: SidecarReadNotAllowed, id: refusal.code}
	case refusal.passing():
		return &sidecarReadError{offline: offline, id: refusal.code}
	}
	return &sidecarReadError{state: SidecarReadUnavailable, id: refusal.code}
}

// Why the person is not shown what act shows, as a read's failure. A role that
// could not be read is one to read again.
func (self *sidecarTeamFacts) notSeen(act sidecarTeamAct) error {
	reason := self.standing.not(act)
	if reason == SidecarTeamNotUnread {
		return &sidecarReadError{offline: self.standing.offline, id: reason}
	}
	return &sidecarReadError{state: SidecarReadNotAllowed, id: reason}
}

// The state of one part of the Team as the app draws it, within team, the state
// of the Team's own read. act shows the part, known is whether it is held, and
// empty whether there is nothing in it.
func (self *sidecarTeamFacts) partRead(team *sidecarRead, act sidecarTeamAct, part string, known bool, empty bool) *SidecarReadState {
	read := *team
	if self != nil && self.refused == nil {
		refusal := self.unread[part]
		switch {
		case !self.standing.sees(act):
			read = sidecarRead{}
			read.fail(self.notSeen(act), time.Time{})
		case !known && refusal != nil:
			read = sidecarRead{}
			read.fail(sidecarTeamReadError(refusal, self.standing.offline), time.Time{})
		case refusal != nil:
			read.fail(&sidecarReadError{offline: self.standing.offline, id: refusal.code}, time.Time{})
		default:
			read.empty = known && empty
		}
	}
	return sidecarTeamReadState(&read)
}

// A Team read as the app draws it. One whose sign-in or config moved while it
// ran is hidden, and can be read again.
func sidecarTeamReadState(read *sidecarRead) *SidecarReadState {
	state := read.snapshot()
	if state.State == SidecarReadUnavailable && (state.ErrorId == sidecarTeamViewSessionChanged || state.ErrorId == SidecarTeamErrorChanged) {
		state.CanRetry = true
	}
	return state
}

// A count as last read.
type sidecarTeamCount struct {
	known bool
	count int64
	// there are more than were listed
	over bool
}

// The Team's parts that are read apart, by the names SidecarTeam.State gives
// them.
const (
	sidecarTeamViewUsage        = "usage"
	sidecarTeamViewMembers      = "members"
	sidecarTeamViewDevices      = "devices"
	sidecarTeamViewAuthKeys     = "auth_keys"
	sidecarTeamViewOauthClients = "oauth_clients"
	sidecarTeamViewDns          = "dns"
	sidecarTeamViewSettings     = "team_settings"
	sidecarTeamViewDomains      = "domains"
	sidecarTeamViewJoins        = "joins"
)

// The Team as last read. Immutable once a source gave it.
type sidecarTeamFacts struct {
	// why nothing is known: no sign-in, or another network's; nil for a Team or
	// a personal network that was read
	refused *sidecarTeamError

	networkId   string
	networkName string
	// the person's membership, "" for a sign-in that names none
	memberId string
	// the network is a team, whether or not the sign-in names a membership
	team bool
	// free, pro or team; "" until read
	tier string

	standing sidecarTeamStanding

	people sidecarTeamCount
	// another number when anything about the people read moved, 0 until read
	peopleStamp  uint64
	devices      sidecarTeamCount
	authKeys     sidecarTeamCount
	oauthClients sidecarTeamCount
	// the keys and clients themselves, the person's own first
	authKeyFacts     []sidecarTeamAuthKeyFact
	oauthClientFacts []sidecarTeamOauthClientFact
	domainFacts      sidecarTeamDomainFacts
	signInFacts      sidecarTeamSignInFacts
	seatsKnown       bool
	seatsPaid        int64
	seatsUsed        int64
	// the members the server removed whose removal no device has signed
	owedMemberIds []string
	// a SidecarTeamAdmins* value, "" for a Team that can lose an admin
	adminsStanding string
	// why a part is not known, by its name
	unread map[string]*sidecarTeamError
}

// These facts with what last held of a part that could not be read now: a
// network that failed for a moment takes nothing off the screen. last is nil, or
// another sign-in's, for none.
func (self *sidecarTeamFacts) keeping(last *sidecarTeamFacts) *sidecarTeamFacts {
	if last == nil || self.refused != nil || last.refused != nil || self.networkId != last.networkId || self.memberId != last.memberId {
		return self
	}
	keeps := func(part string) bool {
		refusal := self.unread[part]
		// a check that a busy lock failed says nothing of the person: the role
		// is held to the table whatever is kept
		return refusal != nil && (refusal.passing() || refusal.code == sidecarTeamViewSessionChanged)
	}
	kept := *self
	if keeps(sidecarTeamViewUsage) {
		kept.tier = last.tier
		kept.team = kept.team || last.team
		// the plan came with the usage, and says whether the network is a team
		kept.standing.personal, kept.standing.planRead = last.standing.personal, last.standing.planRead
	}
	if keeps(sidecarTeamViewMembers) {
		kept.people = last.people
		kept.peopleStamp = last.peopleStamp
		kept.owedMemberIds = last.owedMemberIds
		kept.adminsStanding = last.adminsStanding
	}
	if keeps(sidecarTeamViewDevices) {
		kept.devices = last.devices
	}
	if keeps(sidecarTeamViewAuthKeys) {
		kept.authKeys, kept.authKeyFacts = last.authKeys, last.authKeyFacts
	}
	if keeps(sidecarTeamViewOauthClients) {
		kept.oauthClients, kept.oauthClientFacts = last.oauthClients, last.oauthClientFacts
	}
	if keeps(sidecarTeamViewSettings) {
		kept.seatsKnown, kept.seatsPaid, kept.seatsUsed = last.seatsKnown, last.seatsPaid, last.seatsUsed
		kept.signInFacts = last.signInFacts
	}
	if (keeps(sidecarTeamViewSettings) || keeps(sidecarTeamViewDomains)) && last.domainFacts.whole ||
		keeps(sidecarTeamViewDns) && !self.domainFacts.known {
		// without the read that names them all the zone has the verified domains alone
		kept.domainFacts = last.domainFacts
	}
	if kept.standing.role == "" && keeps(sidecarTeamViewMembers) {
		// the server's word on the role came with the people
		kept.standing.role, kept.standing.roleSigned = last.standing.role, last.standing.roleSigned
	}
	return &kept
}

// Whose Team this is, which a confirmation is bound to.
type sidecarTeamTarget struct {
	networkId   string
	networkName string
	memberId    string
}

func (self *sidecarTeamFacts) target() sidecarTeamTarget {
	return sidecarTeamTarget{networkId: self.networkId, networkName: self.networkName, memberId: self.memberId}
}

// Where every Team controller hears of the Team. Safe for concurrent use, and
// answers from memory but for the calls with a ctx.
type sidecarTeamSource interface {
	// Calls changed at the end of each read of the Team and when the person's
	// role may have moved, until the answer closes. Reads it once now.
	listen(changed func()) Sub
	// The Team as last read, with the role as it is now, and when it was read;
	// nil before the first read.
	facts() (*sidecarTeamFacts, time.Time)
	// Reads the Team again in the background.
	refresh()
}

// How a Team controller follows its source: the facts in its state with their
// read's state, from what is held at once, and again at each change. For the
// view's goroutine alone.
type sidecarTeamReading[S any] struct {
	view    *sidecarView[S]
	source  sidecarTeamSource
	readOf  func(state *S) *sidecarRead
	factsOf func(state *S) **sidecarTeamFacts
	// called once new facts are in the state; nil for nothing
	moved func(facts *sidecarTeamFacts)

	// the read taken last, and the last that answered
	takenAt    time.Time
	answeredAt time.Time
}

// Follows the source until Stop or Close, from the controller's start hook.
func (self *sidecarTeamReading[S]) start() {
	// a config that catches up tells of every entry: one look is out at a time
	var looking atomic.Bool
	self.view.keep(self.source.listen(func() {
		if looking.CompareAndSwap(false, true) {
			self.view.do(func() {
				looking.Store(false)
				self.take()
			})
		}
	}))
	self.take()
}

// Reads the Team again, as the person asked.
func (self *sidecarTeamReading[S]) refresh() {
	self.view.change(func(state *S) {
		self.readOf(state).begin(true)
	})
	self.source.refresh()
}

func (self *sidecarTeamReading[S]) take() {
	facts, readAt := self.source.facts()
	if facts == nil || !self.view.checkMember() {
		return
	}
	facts = facts.keeping(*self.factsOf(self.view.current()))
	// the role alone can move between two reads
	again := !readAt.Equal(self.takenAt)
	self.takenAt = readAt
	failure := facts.refused
	if refusal := facts.unread[sidecarTeamViewUsage]; failure == nil && refusal != nil && refusal.passing() {
		// the read every other part waits for
		failure = refusal
	}
	hidden := false
	self.view.change(func(state *S) {
		switch {
		case !again:
			*self.factsOf(state) = facts
		case failure != nil:
			*self.factsOf(state) = facts
			hidden = self.readOf(state).fail(sidecarTeamReadError(failure, facts.standing.offline), self.answeredAt)
		default:
			self.answeredAt = readAt
			sidecarReadAnswered(state, self.readOf, readAt, func() bool {
				*self.factsOf(state) = facts
				return false
			})
		}
	})
	if hidden {
		self.view.forgetState()
	}
	if self.moved != nil {
		self.moved(facts)
	}
}

// What another network of the person's is, for the switcher (A3).
type sidecarTeamMembership struct {
	networkId string
	name      string
	role      string
	tier      string
}

// A Team that is closed to the person now, and why, as the server says it.
type sidecarTeamClosed struct {
	networkId string
	name      string
	role      string
	reason    string
}

// The person's networks, and whether there are more than these.
type sidecarTeamNetworks struct {
	memberships []sidecarTeamMembership
	more        bool
	closed      []sidecarTeamClosed
}

// What a switch to another network gave: the sign-in for it, or, beside its
// refusal, that the person is an Owner who may repair the Team's sign-in.
type sidecarTeamSwitched struct {
	byJwt     string
	canRepair bool
}

// The Team controller's source (sidecar_team_view_controller.go).
type sidecarTeamOverviewSource interface {
	sidecarTeamSource
	// Tells the devices that wait for an approval, when it changes, until the
	// answer closes. Nothing is told while it is not known.
	listenWaiting(waiting func(count int64)) Sub
	// Tells how far the check of the network's log is, nil once it is through,
	// when it changes, until the answer closes. Nothing is told where none runs.
	listenChecking(changed func(checking *SidecarTeamChecking)) Sub
	networks(ctx context.Context) (sidecarTeamNetworks, error)
	// The sign-in for another of the person's networks, once.
	switchNetwork(ctx context.Context, networkId string) (sidecarTeamSwitched, error)
	// Asks for the repair of a Team's sign-in, which the Api has then
	// (Api.GetTeamRepair).
	repairSignIn(ctx context.Context, networkId string) error
	// Refuses unless target is this device's Team and the network's config signs
	// its member as an Owner, both as they are now.
	owns(ctx context.Context, target sidecarTeamTarget) error
	// Whether the Team of memberId pays for data on other networks' sites
	// (sidecar_team_charges.go).
	charges(ctx context.Context, memberId string) (*sidecarTeamChargesNow, error)
	// Has it pay or not, once, and the value that is so after.
	setCharges(ctx context.Context, memberId string, allowed bool) (bool, error)
	// Whether the Team's rules let its members use provider keys of their own
	// (sidecar_team_own_keys.go).
	ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error)
	// Has them let it or not, once.
	setOwnKeys(ctx context.Context, allowed bool) error
	// Tells that the rules changed, until the answer closes.
	listenOwnKeys(changed func()) Sub
	// How many changes of the admins wait for the person's signature on this device.
	waitingChanges(ctx context.Context) (int64, error)
	// How many projects the Team's people show each other. errSidecarViewUnavailable
	// where a Team has none of it here.
	projectCount(ctx context.Context) (int64, error)
	// The same of the sessions they show each other.
	agentCount(ctx context.Context) (int64, error)
	// Deletes target. The server checks the role, the name and the membership
	// again.
	deleteTeam(ctx context.Context, target sidecarTeamTarget) error
}

// Whether the Team is known to have no free seat: an invitation can be made, and the
// person joins once there is one.
func (self *sidecarTeamFacts) seatsFull() bool {
	return self != nil && self.seatsKnown && self.seatsPaid <= self.seatsUsed
}
