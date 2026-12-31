//go:build !ios_extension

package sdk

// sidecar_team_add_view_controller.go -- every way into the Team (DESIGN-UI.md's
// TM2) and its auth keys and OAuth clients (TM4): the ways this role has, an
// invitation, a key for a device, a code or a managed profile, a client for CI,
// and ending a key or a client.
//
//   - One form is open at a time. What is typed stays while there is no
//     connection, and nothing is sent.
//   - What is made is made once: an answer that was lost may have made it, so the
//     form says so and is not sent again by itself.
//   - An invitation, a key and a client's secret are given once, in the snapshot
//     of the form that made them, and are cleared as the form or the screen
//     closes. No list has them.

import (
	"context"
	"slices"
	"strings"
	"time"
)

// The ways into the Team, by id, in the order shown (SidecarTeamWay.Id).
const (
	SidecarTeamWayInvite = "invite"
	// a key for one device, drawn as a code its camera reads
	SidecarTeamWayQrCode  = "qr_code"
	SidecarTeamWayAuthKey = "auth_key"
	// a key in a profile that a device management server gives its devices
	SidecarTeamWayMdmProfile       = "mdm_profile"
	SidecarTeamWayOauthClient      = "oauth_client"
	SidecarTeamWayIdentityProvider = "identity_provider"
	SidecarTeamWayWaiting          = "waiting"
)

// A form that is being filled in (SidecarTeamAddForm.StateId), beside the
// SidecarTeamStep* values it goes through once it is sent.
const SidecarTeamStepEdit = "edit"

// What is wrong with a field of a form.
const (
	SidecarTeamFieldEmpty   = "empty"
	SidecarTeamFieldInvalid = "invalid"
)

// The scopes of an OAuth client, in the order shown. SidecarTeamScopeAll has the
// others in it.
const (
	SidecarTeamScopeDevices  = "devices:core"
	SidecarTeamScopeAuthKeys = "auth_keys"
	SidecarTeamScopePolicy   = "policy:read"
	SidecarTeamScopeLogs     = "logs:read"
	SidecarTeamScopeAll      = "all"
)

var (
	sidecarTeamScopes = []string{SidecarTeamScopeDevices, SidecarTeamScopeAuthKeys, SidecarTeamScopePolicy, SidecarTeamScopeLogs, SidecarTeamScopeAll}
	// the least first, since an invitation begins with it
	sidecarTeamInviteRoles = []string{SidecarTeamRoleMember, SidecarTeamRoleAuditor, SidecarTeamRoleBillingAdmin, SidecarTeamRoleItAdmin,
		SidecarTeamRoleNetworkAdmin, SidecarTeamRoleAdmin, SidecarTeamRoleOwner}
)

// The limits of a form, which are the server's, and what it begins with.
type sidecarTeamAddSettings struct {
	EmailByteCount int
	// days an invitation can be used
	InviteDayCount    int64
	InviteMaxDayCount int64
	// seconds a key can be used
	KeySeconds    int64
	KeyMinSeconds int64
	KeyMaxSeconds int64
	KeyMaxUses    int64
}

func defaultSidecarTeamAddSettings() *sidecarTeamAddSettings {
	return &sidecarTeamAddSettings{
		EmailByteCount:    256,
		InviteDayCount:    7,
		InviteMaxDayCount: 30,
		KeySeconds:        24 * 60 * 60,
		KeyMinSeconds:     5 * 60,
		KeyMaxSeconds:     90 * 24 * 60 * 60,
		KeyMaxUses:        1000000,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamAddViewListener interface {
	TeamAddChanged()
}

// One way in, for a role that has it.
type SidecarTeamWay struct {
	// a SidecarTeamWay* value
	Id string `json:"id"`
	// "" where it can be opened, else a SidecarTeamNot* value
	ReasonId string `json:"reason_id"`
}

type SidecarTeamWayList struct {
	exportedList[*SidecarTeamWay]
}

// A key as the Team lists it, without the key itself.
type SidecarTeamAuthKeyRow struct {
	Id string `json:"id"`
	// the person made it
	Mine         bool  `json:"mine"`
	Uses         int64 `json:"uses"`
	MaxUses      int64 `json:"max_uses"`
	CreateMillis int64 `json:"create_millis"`
	ExpireMillis int64 `json:"expire_millis"`
	// its devices are gone once they disconnect
	Ephemeral   bool  `json:"ephemeral"`
	PreApproved bool  `json:"pre_approved"`
	TagCount    int64 `json:"tag_count"`
	// what the Team calls it, "" for none, and the role its devices take, nil for none
	Name string                   `json:"name"`
	Role *SidecarTeamAccessChoice `json:"role"`
	// it lets devices in without a question until AdmitsUntilMillis, LetInLeft more of
	// them; 0 for one that lets nobody in by itself
	AdmitsUntilMillis int64 `json:"admits_until_millis"`
	LetInLeft         int64 `json:"let_in_left"`
	// the key is ended at the server and a copy of it still lets devices in: only
	// ending it here stops that
	OnlyAdmits bool `json:"only_admits"`
	// why ending it is not offered, "" where it is
	RevokeReasonId string `json:"revoke_reason_id"`
}

type SidecarTeamAuthKeyRowList struct {
	exportedList[*SidecarTeamAuthKeyRow]
}

// An OAuth client, without its secret.
type SidecarTeamOauthClientRow struct {
	Id string `json:"id"`
	// what it signs in with, which is no secret
	ClientId       string      `json:"client_id"`
	Scopes         *StringList `json:"scopes"`
	Mine           bool        `json:"mine"`
	RevokeReasonId string      `json:"revoke_reason_id"`
}

type SidecarTeamOauthClientRowList struct {
	exportedList[*SidecarTeamOauthClientRow]
}

// The form that is open. A field is set for the ways its comment names.
type SidecarTeamAddForm struct {
	// this opening's own, which every action on it names
	Id int64 `json:"id"`
	// a SidecarTeamWay* value
	WayId string `json:"way_id"`
	// SidecarTeamStepEdit, or a SidecarTeamStep* value
	StateId string `json:"state_id"`

	// invite
	Email string `json:"email"`
	// "" where it is fine or not typed yet, else a SidecarTeamField* value
	EmailErrorId  string      `json:"email_error_id"`
	RoleId        string      `json:"role_id"`
	Roles         *StringList `json:"roles"`
	ExpireDays    int64       `json:"expire_days"`
	MaxExpireDays int64       `json:"max_expire_days"`
	// the days to choose from, fewest first, ExpireDays among them
	ExpireDaysChoices *Int64List `json:"expire_days_choices"`
	// the Team has no free seat: the invitation can be made, and the person joins
	// once there is one
	SeatsFull bool `json:"seats_full"`

	// a key's
	Uses          int64  `json:"uses"`
	MaxUses       int64  `json:"max_uses"`
	UsesErrorId   string `json:"uses_error_id"`
	ExpireSeconds int64  `json:"expire_seconds"`
	// how long it can admit, shortest first, ExpireSeconds among them
	ExpireSecondsChoices *Int64List `json:"expire_seconds_choices"`
	Ephemeral            bool       `json:"ephemeral"`
	// the role its devices take, nil for none: they are then the person's own. The
	// roles to choose are the tags of the Team's access policy that the person may
	// give a device, and KeyRoleReasonId says why there are none to choose: a
	// SidecarTeamNot* value, SidecarTeamAccessNotHeld or another reason of the
	// access pages, "" where they are listed
	KeyRole         *SidecarTeamAccessChoice     `json:"key_role"`
	KeyRoles        *SidecarTeamAccessChoiceList `json:"key_roles"`
	KeyRoleReasonId string                       `json:"key_role_reason_id"`
	// the key lets its devices in without a question to anybody, and why it can't be
	// chosen: SidecarTeamKeyNeedsRole, a SidecarTeamNot* value, SidecarTeamKeyNoStorage
	// or a reason of the access pages, "" where it can. While PreApproved is on, the
	// form says what that means (team_key_lets_in_note) and that MaxExpireSeconds is the
	// longest it can
	PreApproved         bool   `json:"pre_approved"`
	PreApprovedReasonId string `json:"pre_approved_reason_id"`
	MaxExpireSeconds    int64  `json:"max_expire_seconds"`
	// what the Team calls the key, "" for none; why it can't have that name,
	// SidecarTeamRoleNameTooLong or SidecarTeamRoleNameNotAllowed; and why a name can't be given here
	KeyName         string `json:"key_name"`
	KeyNameErrorId  string `json:"key_name_error_id"`
	KeyNameReasonId string `json:"key_name_reason_id"`
	// once done: the key works and its name could not be kept
	NameUnsaved bool `json:"name_unsaved"`

	// an OAuth client's
	Scopes       *StringList `json:"scopes"`
	ChosenScopes *StringList `json:"chosen_scopes"`

	CanSend bool `json:"can_send"`
	// why it cannot be sent though it is filled in, a SidecarTeamNot* value
	SendReasonId string `json:"send_reason_id"`

	// once done: the invitation, the key or the client's secret, given here alone
	Secret       string `json:"secret"`
	ClientId     string `json:"client_id"`
	ExpireMillis int64  `json:"expire_millis"`

	// a SidecarUnlock* value too, for a key that lets devices in and a computer that
	// was not unlocked for it. A person who closed that prompt is back in the form
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	// why the phone's own unlock did not work, a SidecarPresenceKey* value, for
	// SidecarTeamErrorPresence
	PresenceId        string `json:"presence_id"`
	RetryAfterSeconds int64  `json:"retry_after_seconds"`
}

// A key or a client that is being ended.
type SidecarTeamKeyEnd struct {
	Id int64 `json:"id"`
	// SidecarTeamWayAuthKey or SidecarTeamWayOauthClient, and which one
	WayId    string `json:"way_id"`
	TargetId string `json:"target_id"`
	// SidecarTeamStepConfirm, and on
	StateId string `json:"state_id"`
	// a copy of the key's bundle can still admit a device until it ends
	KeyStillAdmits bool   `json:"key_still_admits"`
	ErrorId        string `json:"error_id"`
	ErrorMessage   string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamAddSnapshot struct {
	Version int64               `json:"version"`
	Read    *SidecarReadState   `json:"read"`
	Ways    *SidecarTeamWayList `json:"ways"`
	// the devices to approve, once known
	HasWaitingCount bool  `json:"has_waiting_count"`
	WaitingCount    int64 `json:"waiting_count"`

	// the keys this person sees, with their own read's state
	AuthKeysRead     *SidecarReadState              `json:"auth_keys_read"`
	AuthKeys         *SidecarTeamAuthKeyRowList     `json:"auth_keys"`
	OauthClientsRead *SidecarReadState              `json:"oauth_clients_read"`
	OauthClients     *SidecarTeamOauthClientRowList `json:"oauth_clients"`

	Form *SidecarTeamAddForm `json:"form"`
	End  *SidecarTeamKeyEnd  `json:"end"`
}

// A key in the facts.
type sidecarTeamAuthKeyFact struct {
	id           string
	mine         bool
	uses         int64
	maxUses      int64
	createMillis int64
	expireMillis int64
	ephemeral    bool
	preApproved  bool
	tagCount     int64
	// what lets its devices in (sidecar_team_pre_approval.go)
	sidecarTeamKeyLetsIn
}

// An OAuth client in the facts.
type sidecarTeamOauthClientFact struct {
	id       string
	clientId string
	scopes   []string
	mine     bool
}

// What an invitation, a key or a client is asked to be.
type sidecarTeamAsked struct {
	way string

	email      string
	role       string
	expireDays int64

	uses          int64
	expireSeconds int64
	ephemeral     bool
	// nil for the person's own devices
	keyRole *sidecarTeamKeyRole
	// it lets its devices in without a question, which takes a role
	preApproved bool
	// what the Team calls it, as typed
	keyName string

	scopes []string
}

// A tag that a key can give its devices, as the verified policy has it. Immutable.
type sidecarTeamKeyRole struct {
	key  string
	name string
	// what the server knows it by
	tagId string
	// the person is one of the tag's owners
	owned bool
}

// What was made.
type sidecarTeamMade struct {
	// given once: cleared with the form
	secret       *sidecarTeamSecret
	clientId     string
	expireMillis int64
	// the key stands and its name could not be kept
	nameUnsaved bool
}

// The Add controller's source.
type sidecarTeamAddSource interface {
	sidecarTeamSource
	listenWaiting(waiting func(count int64)) Sub
	// Makes what asked says, once.
	add(ctx context.Context, asked *sidecarTeamAsked) (*sidecarTeamMade, error)
	// The tags of the policy that this device verified. It asks no server.
	keyRoles(ctx context.Context) ([]*sidecarTeamKeyRole, error)
	// Why no key can let a device in here, whatever its role: SidecarTeamKeyNoStorage or
	// a reason of the access pages, "" where one can. It asks no server.
	letsInReason(ctx context.Context) string
	// Ends the key or the client of a way, once, and with a key what lets its devices
	// in, which delegationId names. id is "" for a key that the server has no more.
	// Whether a copy of the key still admits devices.
	end(ctx context.Context, way string, id string, delegationId string) (keyStillAdmits bool, err error)
}

// A form in the state. Immutable but for its secret, which forget clears.
type sidecarTeamAddForm struct {
	id     int64
	step   string
	asked  sidecarTeamAsked
	target sidecarTeamTarget
	// the address was typed and left, or sent
	emailTouched bool
	made         *sidecarTeamMade
	err          *sidecarTeamError
}

type sidecarTeamKeyEnd struct {
	id          int64
	way         string
	targetId    string
	step        string
	stillAdmits bool
	err         *sidecarTeamError
}

type sidecarTeamAddState struct {
	read         sidecarRead
	facts        *sidecarTeamFacts
	waitingKnown bool
	waiting      int64
	form         *sidecarTeamAddForm
	end          *sidecarTeamKeyEnd

	// read as a key's form opens
	keyRolesRead sidecarRead
	keyRoles     []*sidecarTeamKeyRole
	// why no key can let a device in here, "" where one can
	letsInReason string
}

// The controller. Safe for concurrent use.
type SidecarTeamAddViewController struct {
	*sidecarView[sidecarTeamAddState]
	source   sidecarTeamAddSource
	settings *sidecarTeamAddSettings

	// the goroutine's own
	reading  *sidecarTeamReading[sidecarTeamAddState]
	keyRoles *sidecarReader[sidecarTeamAddState, *sidecarTeamKeyChoices]
	sends    sidecarViewSends
	nextId   int64
}

// The ways into the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamAddViewController(api *Api) *SidecarTeamAddViewController {
	return newSidecarTeamAddViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api), defaultSidecarTeamAddSettings())
}

func newSidecarTeamAddViewController(ctx context.Context, source sidecarTeamAddSource, member sidecarViewMember, settings *sidecarTeamAddSettings) *SidecarTeamAddViewController {
	self := &SidecarTeamAddViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamAddState{}, sidecarViewHooks[sidecarTeamAddState]{
		member: member,
		left: func(state *sidecarTeamAddState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: self.start,
		// a secret does not outlive its screen, and what was typed does
		forget: func(state *sidecarTeamAddState) {
			if state.form != nil && state.form.made != nil {
				state.form.made.secret.clear()
				state.form = nil
			}
		},
	})
	self.reading = &sidecarTeamReading[sidecarTeamAddState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamAddState) *sidecarRead { return &state.read },
		factsOf: func(state *sidecarTeamAddState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	self.keyRoles = &sidecarReader[sidecarTeamAddState, *sidecarTeamKeyChoices]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamAddState) *sidecarRead { return &state.keyRolesRead },
		read: func(ctx context.Context) (*sidecarTeamKeyChoices, error) {
			roles, err := source.keyRoles(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return &sidecarTeamKeyChoices{roles: roles, letsInReason: source.letsInReason(ctx)}, nil
		},
		set: func(state *sidecarTeamAddState, choices *sidecarTeamKeyChoices) bool {
			state.keyRoles, state.letsInReason = choices.roles, choices.letsInReason
			return len(choices.roles) == 0
		},
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamAddViewController) AddListener(listener SidecarTeamAddViewListener) Sub {
	return self.listen(listener.TeamAddChanged)
}

func (self *SidecarTeamAddViewController) start() {
	self.reading.start()
	self.keep(self.source.listenWaiting(func(count int64) {
		self.do(func() {
			self.change(func(state *sidecarTeamAddState) {
				state.waitingKnown, state.waiting = true, count
			})
		})
	}))
}

// Reads the Team again, as the person asked.
func (self *SidecarTeamAddViewController) Refresh() {
	self.do(self.reading.refresh)
}

// What a way needs of a role.
func sidecarTeamWayAct(way string) sidecarTeamAct {
	switch way {
	case SidecarTeamWayInvite:
		return sidecarTeamActInvite
	case SidecarTeamWayOauthClient:
		return sidecarTeamActManageKeys
	case SidecarTeamWayIdentityProvider:
		return sidecarTeamActReadSettings
	}
	return sidecarTeamActOwnKeys
}

// A form does not outlive the Team or the role it was opened with.
func (self *SidecarTeamAddViewController) factsMoved(facts *sidecarTeamFacts) {
	state := self.current()
	if form := state.form; form != nil && form.step != SidecarTeamStepSending && form.made == nil &&
		(form.target != facts.target() || !facts.standing.sees(sidecarTeamWayAct(form.asked.way))) {
		self.setForm(nil)
	}
	if facts.keysHaveRoles() && facts.standing.sees(sidecarTeamActReadRules) {
		// the policy says what the keys' roles are called
		self.keyRoles.ask(false)
	}
	if end := state.end; end != nil && end.step == SidecarTeamStepConfirm && state.notEndable(end.way, end.targetId) != "" {
		self.setEnd(nil)
	}
}

func (self *SidecarTeamAddViewController) setForm(form *sidecarTeamAddForm) {
	self.change(func(state *sidecarTeamAddState) {
		state.form = form
	})
}

func (self *SidecarTeamAddViewController) setEnd(end *sidecarTeamKeyEnd) {
	self.change(func(state *sidecarTeamAddState) {
		state.end = end
	})
}

// Opens the form of a way that has one, in place of the form that is open.
// SidecarTeamWayIdentityProvider and SidecarTeamWayWaiting are screens of their
// own.
func (self *SidecarTeamAddViewController) OpenForm(wayId string) {
	self.do(func() {
		state := self.current()
		if state.facts == nil || state.facts.refused != nil || !state.facts.standing.sees(sidecarTeamWayAct(wayId)) ||
			state.facts.standing.not(sidecarTeamWayAct(wayId)) == SidecarTeamNotHere || state.form != nil && state.form.step == SidecarTeamStepSending {
			return
		}
		asked := sidecarTeamAsked{way: wayId}
		switch wayId {
		case SidecarTeamWayInvite:
			asked.role, asked.expireDays = SidecarTeamRoleMember, self.settings.InviteDayCount
		case SidecarTeamWayQrCode, SidecarTeamWayAuthKey, SidecarTeamWayMdmProfile:
			asked.uses, asked.expireSeconds = 1, self.settings.KeySeconds
			if sidecarTeamWayTakesRole(wayId) && state.facts.standing.sees(sidecarTeamActTagKeys) {
				self.keyRoles.ask(true)
			}
		case SidecarTeamWayOauthClient:
		default:
			return
		}
		self.nextId += 1
		self.setForm(&sidecarTeamAddForm{id: self.nextId, step: SidecarTeamStepEdit, asked: asked, target: state.facts.target()})
	})
}

// Changes the form of id while it is filled in. After a refusal it can be
// changed, and sent, again; after an outcome that is not known it cannot.
func (self *SidecarTeamAddViewController) edit(id int64, edit func(form *sidecarTeamAddForm)) {
	self.do(func() {
		form := self.current().form
		if form == nil || form.id != id || !form.editable() {
			return
		}
		next := *form
		next.asked.scopes = slices.Clone(form.asked.scopes)
		next.step, next.err = SidecarTeamStepEdit, nil
		edit(&next)
		self.setForm(&next)
	})
}

func (self *sidecarTeamAddForm) editable() bool {
	return self.step == SidecarTeamStepEdit || self.step == SidecarTeamStepFailed && self.err != nil && self.err.code != SidecarTeamErrorUnknown
}

// The address as it is typed.
func (self *SidecarTeamAddViewController) SetEmail(id int64, email string) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		form.asked.email = email
	})
}

// The person left the address: what is wrong with it is said from now on.
func (self *SidecarTeamAddViewController) LeaveEmail(id int64) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		form.emailTouched = form.asked.email != ""
	})
}

func (self *SidecarTeamAddViewController) SetRole(id int64, roleId string) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		if slices.Contains(sidecarTeamInviteRoles, roleId) {
			form.asked.role = roleId
		}
	})
}

// The days an invitation can be used, within what the server takes.
func (self *SidecarTeamAddViewController) SetExpireDays(id int64, days int64) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		form.asked.expireDays = min(max(days, 1), self.settings.InviteMaxDayCount)
	})
}

// How many devices a key can add. One out of the server's range is kept, and
// said to be wrong, since a person types it.
func (self *SidecarTeamAddViewController) SetUses(id int64, uses int64) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		if form.asked.way != SidecarTeamWayQrCode {
			form.asked.uses = uses
		}
	})
}

// The seconds a key can be used, within what the server takes.
func (self *SidecarTeamAddViewController) SetExpireSeconds(id int64, seconds int64) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		form.asked.expireSeconds = min(max(seconds, self.settings.KeyMinSeconds), self.settings.KeyMaxSeconds)
	})
}

func (self *SidecarTeamAddViewController) SetEphemeral(id int64, ephemeral bool) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		form.asked.ephemeral = ephemeral
	})
}

// Whether a way's key can give its devices a role. A code is for one device of the
// person's own.
func sidecarTeamWayTakesRole(way string) bool {
	return way == SidecarTeamWayAuthKey || way == SidecarTeamWayMdmProfile
}

// The roles the person can give a key's devices: any for an Owner or Admin, and
// for a Network admin the ones they own (DESIGN §7.8).
func (self *sidecarTeamAddState) keyRolesOffered() []*sidecarTeamKeyRole {
	if self.facts == nil || self.facts.refused != nil || !self.keyRolesRead.answered || self.facts.standing.not(sidecarTeamActTagKeys) != "" {
		return nil
	}
	if self.facts.standing.sees(sidecarTeamActManageKeys) {
		return self.keyRoles
	}
	offered := []*sidecarTeamKeyRole{}
	for _, role := range self.keyRoles {
		if role.owned {
			offered = append(offered, role)
		}
	}
	return offered
}

// The role of a key's devices, by the key of one of the form's KeyRoles; "" for the
// person's own devices.
func (self *SidecarTeamAddViewController) SetKeyRole(id int64, key string) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		if key == "" {
			// without a role no key lets anything in by itself
			form.asked.keyRole, form.asked.preApproved = nil, false
			return
		}
		if !sidecarTeamWayTakesRole(form.asked.way) {
			return
		}
		for _, role := range self.current().keyRolesOffered() {
			if role.key == key {
				form.asked.keyRole = role
				form.asked.preApproved = form.asked.preApproved && self.current().notLettingIn(&form.asked) == ""
			}
		}
	})
}

// Chooses a scope or takes it back. SidecarTeamScopeAll stands alone.
func (self *SidecarTeamAddViewController) SetScope(id int64, scope string, chosen bool) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		if !slices.Contains(sidecarTeamScopes, scope) {
			return
		}
		scopes := []string{}
		for _, each := range sidecarTeamScopes {
			held := slices.Contains(form.asked.scopes, each)
			switch {
			case each == scope:
				held = chosen
			case chosen && (scope == SidecarTeamScopeAll || each == SidecarTeamScopeAll):
				held = false
			}
			if held {
				scopes = append(scopes, each)
			}
		}
		form.asked.scopes = scopes
	})
}

// The address an invitation goes to, "" for one that cannot be. As the server
// takes it: trimmed, in lowercase.
func (self *sidecarTeamAddSettings) emailOf(typed string) string {
	email := strings.ToLower(strings.TrimSpace(typed))
	local, domain, found := strings.Cut(email, "@")
	if !found || local == "" || domain == "" || strings.ContainsAny(email, " \t\r\n") || self.EmailByteCount < len(email) {
		return ""
	}
	return email
}

// Whether what is asked is whole.
func (self *sidecarTeamAsked) whole(settings *sidecarTeamAddSettings) bool {
	switch self.way {
	case SidecarTeamWayInvite:
		return settings.emailOf(self.email) != "" && sidecarTeamRoleKnown(self.role)
	case SidecarTeamWayOauthClient:
		return 0 < len(self.scopes)
	}
	return 1 <= self.uses && self.uses <= settings.KeyMaxUses && settings.keyNameError(self.keyName) == ""
}

// Why what is asked is not the person's to send now, "" where it is.
func (self *sidecarTeamAsked) notSendable(facts *sidecarTeamFacts) string {
	if self.keyRole != nil {
		if not := facts.standing.not(sidecarTeamActTagKeys); not != "" {
			return not
		}
		if !self.keyRole.owned && (self.preApproved || !facts.standing.sees(sidecarTeamActManageKeys)) {
			return SidecarTeamNotRole
		}
	}
	if strings.TrimSpace(self.keyName) != "" {
		if not := facts.standing.not(sidecarTeamActNameKeys); not != "" {
			return not
		}
	}
	return facts.standing.not(sidecarTeamWayAct(self.way))
}

// Closes the form of id with what it made, unless it is being sent.
func (self *SidecarTeamAddViewController) CloseForm(id int64) {
	self.do(func() {
		form := self.current().form
		if form == nil || form.id != id || form.step == SidecarTeamStepSending {
			return
		}
		if form.made != nil {
			self.forgetState()
		}
		self.setForm(nil)
	})
}

// Sends the form of id, once. Refused forms can be changed and sent again.
func (self *SidecarTeamAddViewController) Send(id int64) {
	self.do(func() {
		state := self.current()
		form := state.form
		if form == nil || form.id != id || !form.editable() || !form.asked.whole(self.settings) ||
			state.notSendable(&form.asked) != "" || state.facts.target() != form.target {
			return
		}
		sending := *form
		sending.step, sending.err = SidecarTeamStepSending, nil
		self.setForm(&sending)
		asked := sending.asked
		asked.email, asked.keyName = self.settings.emailOf(asked.email), strings.TrimSpace(asked.keyName)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamMade, error) {
			return self.source.add(ctx, &asked)
		}, func(made *sidecarTeamMade, err error) {
			form := self.current().form
			if form == nil || form.id != id || form.step != SidecarTeamStepSending {
				if made != nil {
					made.secret.clear()
				}
				return
			}
			next := *form
			next.step, next.made = SidecarTeamStepDone, made
			if err != nil || made == nil {
				next.step, next.made, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
				if next.err == nil {
					next.err = &sidecarTeamError{code: SidecarTeamErrorUnknown}
				}
				if next.err.code == sidecarTeamViewNotUnlocked {
					next.step, next.err = SidecarTeamStepEdit, nil
				}
			}
			self.setForm(&next)
			// what was made is in the lists, and one whose answer was lost may be
			self.source.refresh()
		})
	})
}

// Why ending a key or a client is not offered, "" where it is. A person ends
// their own keys, and who manages the Team's ends any.
func (self *sidecarTeamAddState) notEndable(way string, id string) string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	act := sidecarTeamActManageKeys
	found := false
	switch way {
	case SidecarTeamWayAuthKey:
		for _, key := range self.facts.authKeyFacts {
			if key.id == id {
				found = true
				if key.mine {
					act = sidecarTeamActOwnKeys
				}
				if key.onlyAdmits {
					// the server has no such key: a device signs its end
					act = sidecarTeamActLettingKeys
				}
			}
		}
	case SidecarTeamWayOauthClient:
		for _, client := range self.facts.oauthClientFacts {
			found = found || client.id == id
		}
	}
	if !found {
		return SidecarTeamNotUnread
	}
	return self.facts.standing.not(act)
}

// Asks whether to end the key or the client of wayId.
func (self *SidecarTeamAddViewController) OpenEnd(wayId string, targetId string) {
	targetId = idTextOf(targetId)
	self.do(func() {
		state := self.current()
		if state.notEndable(wayId, targetId) != "" || state.end != nil && state.end.step == SidecarTeamStepSending {
			return
		}
		self.nextId += 1
		self.setEnd(&sidecarTeamKeyEnd{id: self.nextId, way: wayId, targetId: targetId, step: SidecarTeamStepConfirm})
	})
}

func (self *SidecarTeamAddViewController) CancelEnd(id int64) {
	self.do(func() {
		if end := self.current().end; end != nil && end.id == id && end.step != SidecarTeamStepSending {
			self.setEnd(nil)
		}
	})
}

// Ends it, once.
func (self *SidecarTeamAddViewController) ConfirmEnd(id int64) {
	self.do(func() {
		state := self.current()
		if state.end == nil || state.end.id != id || state.end.step != SidecarTeamStepConfirm || state.notEndable(state.end.way, state.end.targetId) != "" {
			return
		}
		sending := *state.end
		sending.step = SidecarTeamStepSending
		self.setEnd(&sending)
		targetId, delegationId := state.facts.keyEnds(sending.way, sending.targetId)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return self.source.end(ctx, sending.way, targetId, delegationId)
		}, func(stillAdmits bool, err error) {
			next := sending
			next.step, next.stillAdmits = SidecarTeamStepDone, stillAdmits
			if err != nil {
				next.step, next.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			}
			self.setEnd(&next)
			self.source.refresh()
		})
	})
}

// The snapshot now, whole.
func (self *SidecarTeamAddViewController) GetSnapshot() *SidecarTeamAddSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now. It has no windowed list, so it is whole for any version.
func (self *SidecarTeamAddViewController) GetSnapshotSince(version int64) *SidecarTeamAddSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarTeamAddSnapshot{
		Version:          nowVersion,
		Read:             sidecarTeamReadState(&state.read),
		Ways:             &SidecarTeamWayList{},
		HasWaitingCount:  state.waitingKnown,
		WaitingCount:     state.waiting,
		AuthKeysRead:     state.partRead(sidecarTeamViewAuthKeys, sidecarTeamActOwnKeys),
		AuthKeys:         &SidecarTeamAuthKeyRowList{},
		OauthClientsRead: state.partRead(sidecarTeamViewOauthClients, sidecarTeamActManageKeys),
		OauthClients:     &SidecarTeamOauthClientRowList{},
	}
	if state.facts != nil && state.facts.refused == nil {
		self.addRows(state, snapshot)
	}
	if state.form != nil {
		snapshot.Form = self.formSnapshot(state)
	}
	if end := state.end; end != nil {
		snapshot.End = &SidecarTeamKeyEnd{Id: end.id, WayId: end.way, TargetId: end.targetId, StateId: end.step, KeyStillAdmits: end.stillAdmits}
		snapshot.End.ErrorId, snapshot.End.ErrorMessage = end.err.snapshot()
	}
	return snapshot
}

// The state of the list of the Team's part that act shows.
func (self *sidecarTeamAddState) partRead(part string, act sidecarTeamAct) *SidecarReadState {
	count := sidecarTeamCount{}
	if self.facts != nil {
		count = self.facts.authKeys
		if part == sidecarTeamViewOauthClients {
			count = self.facts.oauthClients
		}
	}
	return self.facts.partRead(&self.read, act, part, count.known, count.count == 0)
}

func (self *SidecarTeamAddViewController) addRows(state *sidecarTeamAddState, snapshot *SidecarTeamAddSnapshot) {
	standing := &state.facts.standing
	for _, way := range []string{SidecarTeamWayInvite, SidecarTeamWayQrCode, SidecarTeamWayAuthKey, SidecarTeamWayMdmProfile,
		SidecarTeamWayOauthClient, SidecarTeamWayIdentityProvider, SidecarTeamWayWaiting} {
		act := sidecarTeamWayAct(way)
		if !standing.sees(act) {
			continue
		}
		row := &SidecarTeamWay{Id: way}
		if way != SidecarTeamWayIdentityProvider && way != SidecarTeamWayWaiting {
			row.ReasonId = standing.not(act)
		}
		snapshot.Ways.Add(row)
	}
	if standing.sees(sidecarTeamActOwnKeys) {
		for i := range state.facts.authKeyFacts {
			key := &state.facts.authKeyFacts[i]
			if key.onlyAdmits && !standing.sees(sidecarTeamActLettingKeys) {
				continue
			}
			row := &SidecarTeamAuthKeyRow{
				Id: key.id, Mine: key.mine, Uses: key.uses, MaxUses: key.maxUses, CreateMillis: key.createMillis, ExpireMillis: key.expireMillis,
				Ephemeral: key.ephemeral, PreApproved: key.preApproved, TagCount: key.tagCount,
				RevokeReasonId: state.notEndable(SidecarTeamWayAuthKey, key.id),
			}
			state.showKeyLetsIn(row, &key.sidecarTeamKeyLetsIn)
			snapshot.AuthKeys.Add(row)
		}
	}
	if standing.sees(sidecarTeamActManageKeys) {
		for _, client := range state.facts.oauthClientFacts {
			row := &SidecarTeamOauthClientRow{Id: client.id, ClientId: client.clientId, Scopes: NewStringList(), Mine: client.mine,
				RevokeReasonId: state.notEndable(SidecarTeamWayOauthClient, client.id)}
			row.Scopes.addAll(client.scopes...)
			snapshot.OauthClients.Add(row)
		}
	}
}

func (self *sidecarTeamKeyRole) choice() *SidecarTeamAccessChoice {
	return &SidecarTeamAccessChoice{Key: self.key, KindId: SidecarTeamAccessTag, Name: sidecarViewLine(self.name)}
}

func (self *sidecarTeamAddState) addKeyRoles(snapshot *SidecarTeamAddForm, chosen *sidecarTeamKeyRole) {
	if chosen != nil {
		snapshot.KeyRole = chosen.choice()
	}
	snapshot.KeyRoleReasonId = SidecarTeamNotUnread
	if self.facts == nil || self.facts.refused != nil {
		return
	}
	if not := self.facts.standing.not(sidecarTeamActTagKeys); not != "" {
		snapshot.KeyRoleReasonId = not
		return
	}
	if !self.keyRolesRead.answered {
		if self.keyRolesRead.errorId != "" {
			snapshot.KeyRoleReasonId = self.keyRolesRead.errorId
		}
		return
	}
	snapshot.KeyRoleReasonId = ""
	for _, role := range self.keyRolesOffered() {
		snapshot.KeyRoles.Add(role.choice())
	}
}

func (self *SidecarTeamAddViewController) formSnapshot(state *sidecarTeamAddState) *SidecarTeamAddForm {
	form := state.form
	asked := &form.asked
	snapshot := &SidecarTeamAddForm{
		Id: form.id, WayId: asked.way, StateId: form.step,
		Email: asked.email, RoleId: asked.role, Roles: NewStringList(), ExpireDays: asked.expireDays,
		Uses: asked.uses, ExpireSeconds: asked.expireSeconds, Ephemeral: asked.ephemeral,
		ExpireDaysChoices: NewInt64List(), ExpireSecondsChoices: NewInt64List(),
		KeyRoles: &SidecarTeamAccessChoiceList{}, Scopes: NewStringList(), ChosenScopes: NewStringList(),
	}
	switch asked.way {
	case SidecarTeamWayInvite:
		snapshot.Roles.addAll(sidecarTeamInviteRoles...)
		snapshot.MaxExpireDays = self.settings.InviteMaxDayCount
		if form.emailTouched && self.settings.emailOf(asked.email) == "" {
			snapshot.EmailErrorId = SidecarTeamFieldInvalid
		}
		snapshot.ExpireDaysChoices.addAll(sidecarTeamInviteDayChoices(asked.expireDays, self.settings.InviteMaxDayCount)...)
		snapshot.SeatsFull = state.facts.seatsFull()
	case SidecarTeamWayOauthClient:
		snapshot.Scopes.addAll(sidecarTeamScopes...)
		snapshot.ChosenScopes.addAll(asked.scopes...)
	default:
		snapshot.MaxUses = self.settings.KeyMaxUses
		snapshot.ExpireSecondsChoices.addAll(sidecarChoicesWith(asked.expireSeconds, 1*sidecarTeamDaySeconds, 30*sidecarTeamDaySeconds, 90*sidecarTeamDaySeconds)...)
		if sidecarTeamWayTakesRole(asked.way) {
			state.addKeyRoles(snapshot, asked.keyRole)
		}
		self.addKeyLetsIn(state, snapshot)
		switch {
		case asked.uses == 0:
			snapshot.UsesErrorId = SidecarTeamFieldEmpty
		case asked.uses < 0 || self.settings.KeyMaxUses < asked.uses:
			snapshot.UsesErrorId = SidecarTeamFieldInvalid
		}
	}
	if form.editable() && asked.whole(self.settings) && state.facts != nil {
		snapshot.SendReasonId = state.notSendable(asked)
		snapshot.CanSend = snapshot.SendReasonId == ""
	}
	if made := form.made; made != nil {
		snapshot.Secret, snapshot.ClientId, snapshot.ExpireMillis = made.secret.text(), made.clientId, made.expireMillis
		snapshot.NameUnsaved = made.nameUnsaved
	}
	snapshot.ErrorId, snapshot.ErrorMessage = form.err.snapshot()
	snapshot.PresenceId = form.err.presence()
	if form.err != nil {
		// rounded up, so it is not too soon
		snapshot.RetryAfterSeconds = (form.err.retryAfterMillis + 999) / 1000
	}
	return snapshot
}
