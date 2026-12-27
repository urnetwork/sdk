//go:build !ios_extension

package sdk

// sidecar_team_sign_in_view_controller.go -- a Team's identity provider and its
// directory sync (DESIGN-UI.md's TM8): what is connected, and for an Owner
// connecting a provider, a new sync token and turning the sync off. What is
// changed of a connected provider is in sidecar_team_sign_in_changes.go.
//
//   - What could not be read is not known, which is never told as off or as not
//     connected.
//   - The provider's client secret is taken from the app, sent once and cleared.
//     No snapshot has it. The sync token is given once, in the snapshot of the
//     change that made it.
//   - A new token ends the one before at once, so it is asked for first.

import (
	"context"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// How the Team proves itself to its provider (SidecarTeamProviderRow.AuthId), as
// the server names it.
const (
	SidecarTeamAuthClientSecret  = "client_secret"
	SidecarTeamAuthPrivateKeyJwt = "private_key_jwt"
)

// What is done to the directory sync (SidecarTeamSyncChange.ActId).
const (
	SidecarTeamSyncNewToken = "new_token"
	SidecarTeamSyncTurnOff  = "turn_off"
)

// The server's limits.
type sidecarTeamSignInSettings struct {
	IssuerByteCount   int
	ClientIdByteCount int
	SecretByteCount   int
	// how long the question before a switch to a key says that it is new
	KeyFreshDuration time.Duration
}

func defaultSidecarTeamSignInSettings() *sidecarTeamSignInSettings {
	return &sidecarTeamSignInSettings{
		IssuerByteCount:   1024,
		ClientIdByteCount: 1024,
		// far more than any provider gives, so that a file pasted by mistake is
		// not sent
		SecretByteCount: 4096,
		// longer than the time a provider may keep what it read at the address
		KeyFreshDuration: 24 * time.Hour,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamSignInViewListener interface {
	TeamSignInChanged()
}

// One connected provider. It has no secret.
type SidecarTeamProviderRow struct {
	Id       string `json:"id"`
	Issuer   string `json:"issuer"`
	ClientId string `json:"client_id"`
	// a SidecarTeamAuth* value
	AuthId string `json:"auth_id"`
	// the one that the Team's sign-ins go to, for a Team with several
	Used bool `json:"used"`
	// it has a client secret, which an Owner can renew
	CanRenew bool `json:"can_renew"`
}

type SidecarTeamProviderRowList struct {
	exportedList[*SidecarTeamProviderRow]
}

// The provider that is being connected.
type SidecarTeamProviderForm struct {
	Id int64 `json:"id"`
	// SidecarTeamStepEdit, or a SidecarTeamStep* value
	StateId  string `json:"state_id"`
	Issuer   string `json:"issuer"`
	ClientId string `json:"client_id"`
	AuthId   string `json:"auth_id"`
	// the methods to choose from
	Auths *StringList `json:"auths"`
	// the method takes a secret, and whether one was typed. Once this is false
	// the app clears its field
	NeedsSecret bool `json:"needs_secret"`
	HasSecret   bool `json:"has_secret"`
	// the method takes the Team's key: the form shows SidecarTeamSignInSnapshot.Keys
	// under it, and sends once there is a key in use
	NeedsKey bool `json:"needs_key"`
	// "" where it is fine or not typed yet, else a SidecarTeamField* value
	IssuerErrorId string `json:"issuer_error_id"`
	CanSend       bool   `json:"can_send"`
	SendReasonId  string `json:"send_reason_id"`
	ErrorId       string `json:"error_id"`
	ErrorMessage  string `json:"error_message"`
}

// A change of the directory sync.
type SidecarTeamSyncChange struct {
	Id int64 `json:"id"`
	// a SidecarTeamSync* value
	ActId string `json:"act_id"`
	// SidecarTeamStepConfirm, and on
	StateId string `json:"state_id"`
	// the token that is used now stops working at once
	EndsToken bool `json:"ends_token"`
	// once a new token is made, given here alone, with the address to use it at
	Secret       string `json:"secret"`
	Url          string `json:"url"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamSignInSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	Providers *SidecarTeamProviderRowList `json:"providers"`
	// there are more than these
	HasMore bool `json:"has_more"`
	// whether the Team's people must sign in through it, where that is known
	RequiredKnown bool `json:"required_known"`
	Required      bool `json:"required"`
	// for how many days a sign-in through the provider gives access, 0 where that
	// is not known; and whether the page says that somebody turned off at the
	// provider can keep access as long: with a provider and without the directory
	// sync, which ends their access at once
	AccessDays int64 `json:"access_days"`
	TellsDays  bool  `json:"tells_days"`

	// the people whose access ended with a provider that the Team removed since,
	// the longest first, whether there are more than these, and why the person
	// can't let anybody in. A page says that nobody is outside only where this is
	// empty and the read is there
	Late         *SidecarTeamLatePersonList `json:"late"`
	HasMoreLate  bool                       `json:"has_more_late"`
	LateReasonId string                     `json:"late_reason_id"`

	// what the Team signs in to its provider with, for the method that takes a key
	Keys *SidecarTeamSignInKeys `json:"keys"`

	// the directory sync, where that is known
	SyncKnown bool   `json:"sync_known"`
	SyncOn    bool   `json:"sync_on"`
	SyncUrl   string `json:"sync_url"`

	// why connecting and the sync's changes are not offered, "" where they are
	ChangeReasonId string `json:"change_reason_id"`
	// why the page of groups and roles can't be opened, "" where it can, and how many
	// people wait there to get their role
	GroupsReasonId     string `json:"groups_reason_id"`
	GroupsWaitingCount int64  `json:"groups_waiting_count"`

	Form   *SidecarTeamProviderForm `json:"form"`
	Sync   *SidecarTeamSyncChange   `json:"sync"`
	Change *SidecarTeamSignInChange `json:"change"`
}

// The Team's sign-in in the facts.
type sidecarTeamSignInFacts struct {
	known         bool
	providers     []SidecarTeamProviderRow
	more          bool
	requiredKnown bool
	required      bool
	accessDays    int64
	late          []SidecarTeamLatePerson
	moreLate      bool
	keys          []SidecarTeamSignInKey
	keyUrl        string
	syncKnown     bool
	syncOn        bool
	syncUrl       string
}

// The provider asked for.
type sidecarTeamProviderAsked struct {
	issuer   string
	clientId string
	auth     string
	secret   *sidecarTeamSecret
	// of the secret, 0 for none
	secretByteCount int
}

// The Sign-in controller's source.
type sidecarTeamSignInSource interface {
	sidecarTeamSource
	sidecarTeamSignInChanger
	connectProvider(ctx context.Context, asked *sidecarTeamProviderAsked) error
	// A new sync token, given once, and the address to use it at.
	newSyncToken(ctx context.Context) (token *sidecarTeamSecret, syncUrl string, err error)
	turnSyncOff(ctx context.Context) error
}

// The form in the state. Immutable but for its secret, which is cleared.
type sidecarTeamProviderForm struct {
	id      int64
	step    string
	asked   sidecarTeamProviderAsked
	touched bool
	target  sidecarTeamTarget
	err     *sidecarTeamError
}

type sidecarTeamSyncChange struct {
	id        int64
	act       string
	step      string
	endsToken bool
	target    sidecarTeamTarget
	token     *sidecarTeamSecret
	url       string
	err       *sidecarTeamError
}

type sidecarTeamSignInState struct {
	read  sidecarRead
	facts *sidecarTeamFacts
	form  *sidecarTeamProviderForm
	sync  *sidecarTeamSyncChange

	change *sidecarTeamSignInChange
	// the people outside who are chosen, by member id
	chosen map[string]bool

	// how many people wait for the role of their group, 0 while that isn't known
	groupsRead    sidecarRead
	groupsWaiting int64
}

// The controller. Safe for concurrent use.
type SidecarTeamSignInViewController struct {
	*sidecarView[sidecarTeamSignInState]
	source   sidecarTeamSignInSource
	settings *sidecarTeamSignInSettings

	// the goroutine's own
	reading      *sidecarTeamReading[sidecarTeamSignInState]
	sends        sidecarViewSends
	nextId       int64
	groupsReader *sidecarReader[sidecarTeamSignInState, int64]
	groupsPace   sidecarViewPace
	// what a removal would do
	plans sidecarViewAsks
}

// The sign-in of the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamSignInViewController(api *Api) *SidecarTeamSignInViewController {
	return newSidecarTeamSignInViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api), defaultSidecarTeamSignInSettings())
}

func newSidecarTeamSignInViewController(ctx context.Context, source sidecarTeamSignInSource, member sidecarViewMember, settings *sidecarTeamSignInSettings) *SidecarTeamSignInViewController {
	self := &SidecarTeamSignInViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamSignInState{}, sidecarViewHooks[sidecarTeamSignInState]{
		member: member,
		left: func(state *sidecarTeamSignInState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			self.reading.start()
			// a read that ended with the screen before is made again
			self.planRemoval()
		},
		// no secret outlives its screen, and the rest of the form does
		forget: func(state *sidecarTeamSignInState) {
			if state.form != nil && state.form.step != SidecarTeamStepSending {
				state.form = state.form.withoutSecret()
			}
			if state.sync != nil && state.sync.token != nil {
				state.sync.token.clear()
				state.sync = nil
			}
			if state.change != nil && state.change.step != SidecarTeamStepSending {
				state.change = state.change.withoutSecret()
			}
		},
	})
	self.reading = &sidecarTeamReading[sidecarTeamSignInState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamSignInState) *sidecarRead { return &state.read },
		factsOf: func(state *sidecarTeamSignInState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	if groups, held := source.(sidecarTeamGroupsSource); held {
		self.groupsReader = newSidecarTeamGroupsWaitingReader(self.sidecarView, groups)
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamSignInViewController) AddListener(listener SidecarTeamSignInViewListener) Sub {
	return self.listen(listener.TeamSignInChanged)
}

// Reads the Team again, as the person asked.
func (self *SidecarTeamSignInViewController) Refresh() {
	self.do(self.reading.refresh)
}

// The form with its secret cleared.
func (self *sidecarTeamProviderForm) withoutSecret() *sidecarTeamProviderForm {
	if self.asked.secret == nil {
		return self
	}
	self.asked.secret.clear()
	next := *self
	next.asked.secret, next.asked.secretByteCount = nil, 0
	return &next
}

// What was opened does not outlive the Team or the role.
func (self *SidecarTeamSignInViewController) factsMoved(facts *sidecarTeamFacts) {
	sees := facts.standing.sees(sidecarTeamActManageSignIn)
	self.change(func(state *sidecarTeamSignInState) {
		if form := state.form; form != nil && form.step != SidecarTeamStepSending && (!sees || form.target != facts.target()) {
			form.withoutSecret()
			state.form = nil
		}
		if sync := state.sync; sync != nil && sync.step == SidecarTeamStepConfirm && (!sees || sync.target != facts.target()) {
			state.sync = nil
		}
		if change := state.change; change != nil && change.open() && (change.target != facts.target() || !facts.standing.sees(change.needs())) {
			change.withoutSecret()
			state.change = nil
		}
	})
	self.countGroups(facts.refused == nil && facts.standing.sees(sidecarTeamGroupRolesActRead))
}

// Why the sign-in cannot be changed now, "" where it can.
func (self *sidecarTeamSignInState) notChangeable() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	return self.facts.standing.not(sidecarTeamActManageSignIn)
}

// Opens the form that connects a provider.
func (self *SidecarTeamSignInViewController) OpenConnect() {
	self.do(func() {
		state := self.current()
		if reason := state.notChangeable(); reason != "" && reason != SidecarTeamNotOffline || state.form != nil && state.form.step == SidecarTeamStepSending {
			return
		}
		self.nextId += 1
		form := &sidecarTeamProviderForm{
			id: self.nextId, step: SidecarTeamStepEdit, target: state.facts.target(),
			asked: sidecarTeamProviderAsked{auth: SidecarTeamAuthClientSecret},
		}
		self.change(func(state *sidecarTeamSignInState) {
			if state.form != nil {
				state.form.withoutSecret()
			}
			state.form = form
		})
	})
}

func (self *sidecarTeamProviderForm) editable() bool {
	return self.step == SidecarTeamStepEdit || self.step == SidecarTeamStepFailed && self.err != nil && self.err.code != SidecarTeamErrorUnknown
}

func (self *SidecarTeamSignInViewController) edit(id int64, edit func(form *sidecarTeamProviderForm)) {
	self.do(func() {
		self.change(func(state *sidecarTeamSignInState) {
			if form := state.form; form != nil && form.id == id && form.editable() {
				next := *form
				next.step, next.err = SidecarTeamStepEdit, nil
				edit(&next)
				state.form = &next
			}
		})
	})
}

// The provider's address as it is typed.
func (self *SidecarTeamSignInViewController) SetIssuer(id int64, issuer string) {
	self.edit(id, func(form *sidecarTeamProviderForm) {
		form.asked.issuer = issuer
	})
}

// The person left the address: what is wrong with it is said from now on.
func (self *SidecarTeamSignInViewController) LeaveIssuer(id int64) {
	self.edit(id, func(form *sidecarTeamProviderForm) {
		form.touched = form.asked.issuer != ""
	})
}

func (self *SidecarTeamSignInViewController) SetClientId(id int64, clientId string) {
	self.edit(id, func(form *sidecarTeamProviderForm) {
		form.asked.clientId = clientId
	})
}

// Chooses a SidecarTeamAuth* method.
func (self *SidecarTeamSignInViewController) SetAuth(id int64, authId string) {
	self.edit(id, func(form *sidecarTeamProviderForm) {
		if authId != SidecarTeamAuthClientSecret && authId != SidecarTeamAuthPrivateKeyJwt {
			return
		}
		*form = *form.withoutSecret()
		form.asked.auth = authId
	})
}

// The client secret as it is typed. It is cleared once it was sent, and when the
// form or the screen closes.
func (self *SidecarTeamSignInViewController) SetClientSecret(id int64, clientSecret string) {
	self.edit(id, func(form *sidecarTeamProviderForm) {
		*form = *form.withoutSecret()
		if form.asked.auth == SidecarTeamAuthClientSecret && clientSecret != "" {
			form.asked.secret, form.asked.secretByteCount = newSidecarTeamSecret([]byte(clientSecret)), len(clientSecret)
		}
	})
}

func (self *SidecarTeamSignInViewController) CloseConnect(id int64) {
	self.do(func() {
		self.change(func(state *sidecarTeamSignInState) {
			if state.form != nil && state.form.id == id && state.form.step != SidecarTeamStepSending {
				state.form.withoutSecret()
				state.form = nil
			}
		})
	})
}

// Whether issuer is an address the server reads a provider from: https, with no
// user, query or fragment, and not an address inside a network.
func (self *sidecarTeamSignInSettings) issuerGood(issuer string) bool {
	parsed, err := url.Parse(issuer)
	if err != nil || issuer == "" || self.IssuerByteCount < len(issuer) || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	address, err := netip.ParseAddr(parsed.Hostname())
	return err != nil || address.Unmap().IsGlobalUnicast() && !address.Unmap().IsPrivate()
}

// Whether what is asked is whole.
func (self *sidecarTeamProviderAsked) whole(settings *sidecarTeamSignInSettings) bool {
	clientId := strings.TrimSpace(self.clientId)
	if !settings.issuerGood(strings.TrimSpace(self.issuer)) || clientId == "" || settings.ClientIdByteCount < len(clientId) {
		return false
	}
	return self.auth != SidecarTeamAuthClientSecret || 0 < self.secretByteCount && self.secretByteCount <= settings.SecretByteCount
}

// Connects the provider, once. A refusal keeps all but the secret, which is
// typed again.
func (self *SidecarTeamSignInViewController) Connect(id int64) {
	self.do(func() {
		state := self.current()
		form := state.form
		if form == nil || form.id != id || !form.editable() || state.notChangeable() != "" || form.target != state.facts.target() || !form.asked.whole(self.settings) || !state.signsBy(form.asked.auth) {
			return
		}
		sending := *form
		sending.step, sending.err = SidecarTeamStepSending, nil
		sending.asked.issuer, sending.asked.clientId = strings.TrimSpace(form.asked.issuer), strings.TrimSpace(form.asked.clientId)
		self.change(func(state *sidecarTeamSignInState) {
			state.form = &sending
		})
		asked := sending.asked
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			// sent or not, it is not kept
			defer asked.secret.clear()
			return true, self.source.connectProvider(ctx, &asked)
		}, func(_ bool, err error) {
			next := *sending.withoutSecret()
			next.step, next.err = SidecarTeamStepDone, sidecarTeamErrorOf(err)
			if err != nil {
				next.step = SidecarTeamStepFailed
			}
			self.change(func(state *sidecarTeamSignInState) {
				state.form = &next
			})
			self.source.refresh()
		})
	})
}

func (self *SidecarTeamSignInViewController) openSync(act string) {
	self.do(func() {
		state := self.current()
		if state.notChangeable() != "" || state.sync != nil && state.sync.step == SidecarTeamStepSending {
			return
		}
		facts := &state.facts.signInFacts
		if act == SidecarTeamSyncTurnOff && facts.syncKnown && !facts.syncOn {
			return
		}
		self.nextId += 1
		sync := &sidecarTeamSyncChange{
			id: self.nextId, act: act, step: SidecarTeamStepConfirm, target: state.facts.target(),
			// one that is not known to be off may be in use
			endsToken: !facts.syncKnown || facts.syncOn,
		}
		self.setSync(sync)
	})
}

// Puts sync in the place of the change shown, whose token is cleared.
func (self *SidecarTeamSignInViewController) setSync(sync *sidecarTeamSyncChange) {
	self.change(func(state *sidecarTeamSignInState) {
		if state.sync != nil {
			state.sync.token.clear()
		}
		state.sync = sync
	})
}

// Asks whether to make a new sync token.
func (self *SidecarTeamSignInViewController) OpenNewToken() {
	self.openSync(SidecarTeamSyncNewToken)
}

// Asks whether to turn the sync off.
func (self *SidecarTeamSignInViewController) OpenTurnOff() {
	self.openSync(SidecarTeamSyncTurnOff)
}

// Closes the change with the token it made, unless it is being sent.
func (self *SidecarTeamSignInViewController) CloseSync(id int64) {
	self.do(func() {
		if sync := self.current().sync; sync != nil && sync.id == id && sync.step != SidecarTeamStepSending {
			self.setSync(nil)
		}
	})
}

// Makes the change of the sync, once.
func (self *SidecarTeamSignInViewController) ConfirmSync(id int64) {
	self.do(func() {
		state := self.current()
		sync := state.sync
		if sync == nil || sync.id != id || sync.step != SidecarTeamStepConfirm || state.notChangeable() != "" || sync.target != state.facts.target() {
			return
		}
		sending := *sync
		sending.step = SidecarTeamStepSending
		self.setSync(&sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamSyncChange, error) {
			next := sending
			var err error
			if next.act == SidecarTeamSyncTurnOff {
				err = self.source.turnSyncOff(ctx)
			} else {
				next.token, next.url, err = self.source.newSyncToken(ctx)
			}
			return &next, err
		}, func(next *sidecarTeamSyncChange, err error) {
			if next == nil {
				copied := sending
				next = &copied
			}
			next.step, next.err = SidecarTeamStepDone, sidecarTeamErrorOf(err)
			if err != nil {
				next.step = SidecarTeamStepFailed
			}
			self.setSync(next)
			self.source.refresh()
		})
	})
}

// The snapshot now, whole.
func (self *SidecarTeamSignInViewController) GetSnapshot() *SidecarTeamSignInSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now. It has no windowed list, so it is whole for any version.
func (self *SidecarTeamSignInViewController) GetSnapshotSince(version int64) *SidecarTeamSignInSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarTeamSignInSnapshot{
		Version:        nowVersion,
		Read:           state.signInRead(),
		Providers:      &SidecarTeamProviderRowList{},
		ChangeReasonId: state.notChangeable(),
		GroupsReasonId: state.groupsReason(),
		Late:           sidecarTeamLatePersonListOf(state.latePeople()),
		LateReasonId:   state.notReadmittable(),
		Keys:           state.keysSnapshot(),
	}
	if state.facts != nil && state.facts.refused == nil && state.facts.standing.sees(sidecarTeamActReadSettings) {
		facts := &state.facts.signInFacts
		for i := range facts.providers {
			row := facts.providers[i]
			snapshot.Providers.Add(&row)
		}
		snapshot.HasMore = facts.more
		snapshot.RequiredKnown, snapshot.Required = facts.requiredKnown, facts.required
		snapshot.SyncKnown, snapshot.SyncOn, snapshot.SyncUrl = facts.syncKnown, facts.syncOn, facts.syncUrl
		snapshot.GroupsWaitingCount = state.groupsWaiting
		snapshot.HasMoreLate = facts.moreLate
		snapshot.AccessDays = facts.accessDays
		snapshot.TellsDays = 0 < facts.accessDays && 0 < len(facts.providers) && facts.syncKnown && !facts.syncOn
	}
	if form := state.form; form != nil {
		snapshot.Form = &SidecarTeamProviderForm{
			Id: form.id, StateId: form.step, Issuer: form.asked.issuer, ClientId: form.asked.clientId, AuthId: form.asked.auth, Auths: NewStringList(),
			NeedsSecret: form.asked.auth == SidecarTeamAuthClientSecret, HasSecret: 0 < form.asked.secretByteCount,
			NeedsKey: form.asked.auth == SidecarTeamAuthPrivateKeyJwt,
		}
		snapshot.Form.Auths.addAll(SidecarTeamAuthClientSecret, SidecarTeamAuthPrivateKeyJwt)
		snapshot.Form.ErrorId, snapshot.Form.ErrorMessage = form.err.snapshot()
		if form.touched && !self.settings.issuerGood(strings.TrimSpace(form.asked.issuer)) {
			snapshot.Form.IssuerErrorId = SidecarTeamFieldInvalid
		}
		if form.editable() && form.asked.whole(self.settings) && state.signsBy(form.asked.auth) {
			snapshot.Form.SendReasonId = snapshot.ChangeReasonId
			snapshot.Form.CanSend = snapshot.ChangeReasonId == ""
		}
	}
	if sync := state.sync; sync != nil {
		snapshot.Sync = &SidecarTeamSyncChange{Id: sync.id, ActId: sync.act, StateId: sync.step, EndsToken: sync.endsToken, Secret: sync.token.text(), Url: sync.url}
		snapshot.Sync.ErrorId, snapshot.Sync.ErrorMessage = sync.err.snapshot()
	}
	if change := state.change; change != nil {
		snapshot.Change = change.snapshot(self.settings, state.notChangeableBy(change.act))
	}
	return snapshot
}

// The state of the settings' read, within the Team's.
func (self *sidecarTeamSignInState) signInRead() *SidecarReadState {
	facts := sidecarTeamSignInFacts{}
	if self.facts != nil {
		facts = self.facts.signInFacts
	}
	return self.facts.partRead(&self.read, sidecarTeamActReadSettings, sidecarTeamViewSettings, facts.known, len(facts.providers) == 0)
}
