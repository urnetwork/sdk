//go:build !ios_extension && !sidecar_page

package sdk

// team_repair_view_controller.go -- what an Owner can do whom the Team's own
// provider keeps out (DESIGN.md §7.6): see the provider, give it a new client
// secret, and where no other Owner can sign in, remove it or end that everyone
// must sign in through it. Each once, within ten minutes.
//
// It is the Team's sign-in page (sidecar_team_sign_in_view_controller.go) alone,
// opened from the sign-in screen, with a line that says why: the person is signed
// in to nothing, so the app shows no other page of the Team and nothing to go on
// to. Close it with the page.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// Where the repair is (TeamRepairSnapshot.StateId).
const (
	TeamRepairReading = "reading"
	TeamRepairReady   = "ready"
	// it is over: ErrorId says why, "" where it did what it could
	TeamRepairEnded = "ended"
	// the provider could not be read: Refresh tries again
	TeamRepairFailed = "failed"
)

// Why it is over or an act is not offered (TeamRepairSnapshot.ErrorId, ReasonId,
// SidecarTeamSignInChange.ErrorId), beside the SidecarTeamError* values.
const (
	TeamRepairErrorExpired = "expired"
	// the act was done with this repair already
	TeamRepairErrorUsed = "used"
	// another Owner can sign in, who removes the provider or ends the requirement
	TeamRepairErrorOtherOwner = "other_owner"
	// the person is an Owner no longer, or the Team is another now
	TeamRepairErrorRefused = "refused"
)

// How the person signs in after what was done (TeamRepairSnapshot.NextId).
const (
	// through the Team's provider again, which has a new secret
	TeamRepairNextTeam = "team"
	// in their own way
	TeamRepairNextOwn = "own"
)

// The server's names of what a repair does.
const (
	teamRepairActRead       = "read"
	teamRepairActSecret     = "secret"
	teamRepairActRemove     = "remove"
	teamRepairActNotRequire = "not_require"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type TeamRepairViewListener interface {
	TeamRepairChanged()
}

type TeamRepairSnapshot struct {
	Version int64 `json:"version"`
	// a TeamRepair* value
	StateId     string `json:"state_id"`
	NetworkName string `json:"network_name"`
	// when it ends by itself
	ExpireMillis int64                       `json:"expire_millis"`
	Providers    *SidecarTeamProviderRowList `json:"providers"`
	Required     bool                        `json:"required"`
	AccessDays   int64                       `json:"access_days"`
	// which acts are open now; and why the last two are not, "" for no reason
	CanRenew      bool   `json:"can_renew"`
	CanRemove     bool   `json:"can_remove"`
	CanNotRequire bool   `json:"can_not_require"`
	ReasonId      string `json:"reason_id"`
	// the act that is open: SidecarTeamSignInRenew, Remove or NotRequire
	Change *SidecarTeamSignInChange `json:"change"`
	// once something was done, a TeamRepairNext* value, else ""
	NextId  string `json:"next_id"`
	ErrorId string `json:"error_id"`
}

type teamRepairSettings struct {
	SignIn *sidecarTeamSignInSettings
	// One call.
	CallTimeout time.Duration
}

func defaultTeamRepairSettings() *teamRepairSettings {
	return &teamRepairSettings{SignIn: defaultSidecarTeamSignInSettings(), CallTimeout: 30 * time.Second}
}

// What the server says of the repair and the provider.
type teamRepairAnswer struct {
	Idp *struct {
		SsoRequired bool                   `json:"sso_required"`
		Providers   []*sidecarTeamProvider `json:"providers"`
		AccessDays  int64                  `json:"access_days"`
	} `json:"idp"`
	Done  []string `json:"done"`
	Open  []string `json:"open"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

// Immutable but for the change's secret.
type teamRepairState struct {
	stateId    string
	providers  []SidecarTeamProviderRow
	required   bool
	accessDays int64
	done       []string
	open       []string
	change     *sidecarTeamSignInChange
	errorId    string
}

// One call of the repair, whose word the source holds.
type teamRepairSource interface {
	call(ctx context.Context, action string, providerId string, secret *sidecarTeamSecret) (*teamRepairAnswer, error)
}

// Safe for concurrent use.
type TeamRepairViewController struct {
	*sidecarView[teamRepairState]
	source       teamRepairSource
	settings     *teamRepairSettings
	networkName  string
	expireMillis int64

	// the goroutine's own
	reads  sidecarViewAsks
	sends  sidecarViewSends
	nextId int64
}

// The repair that the last refused sign-in gave (GetTeamRepair), nil where there
// is none. It is taken: the page that is opened has the only one.
func (self *Api) OpenTeamRepairViewController() *TeamRepairViewController {
	repair := self.takeTeamRepair()
	if repair == nil {
		return nil
	}
	source := &teamRepairApiSource{api: self, token: newSidecarTeamSecret([]byte(repair.token))}
	controller := newTeamRepairViewController(self.ctx, source, repair.NetworkName, repair.ExpireMillis, defaultTeamRepairSettings())
	context.AfterFunc(controller.ctx, source.token.clear)
	return controller
}

func newTeamRepairViewController(ctx context.Context, source teamRepairSource, networkName string, expireMillis int64, settings *teamRepairSettings) *TeamRepairViewController {
	self := &TeamRepairViewController{source: source, settings: settings, networkName: networkName, expireMillis: expireMillis}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), teamRepairState{stateId: TeamRepairReading}, sidecarViewHooks[teamRepairState]{
		start: func() {
			if state := self.current(); state.stateId != TeamRepairEnded {
				self.read()
			}
		},
		// no secret outlives its screen
		forget: func(state *teamRepairState) {
			if state.change != nil && state.change.step != SidecarTeamStepSending {
				state.change = state.change.withoutSecret()
			}
		},
	})
	timer := time.AfterFunc(time.Until(time.UnixMilli(expireMillis)), func() {
		self.do(func() {
			if self.current().stateId != TeamRepairEnded {
				self.end(TeamRepairErrorExpired)
			}
		})
	})
	context.AfterFunc(self.ctx, func() { timer.Stop() })
	return self
}

func (self *TeamRepairViewController) AddListener(listener TeamRepairViewListener) Sub {
	return self.listen(listener.TeamRepairChanged)
}

// Reads the provider again, as the person asked.
func (self *TeamRepairViewController) Refresh() {
	self.do(func() {
		if self.current().stateId != TeamRepairEnded {
			self.read()
		}
	})
}

func (self *TeamRepairViewController) read() {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*teamRepairAnswer, error) {
		ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
		defer cancel()
		return self.source.call(ctx, teamRepairActRead, "", nil)
	}, func(answer *teamRepairAnswer, err error) {
		self.answered(answer, err)
	})
}

// What a call says of the whole repair. The answer's refusal, nil for none.
func (self *TeamRepairViewController) answered(answer *teamRepairAnswer, err error) *sidecarTeamError {
	switch {
	case self.current().stateId == TeamRepairEnded:
		return &sidecarTeamError{code: TeamRepairErrorExpired}
	case err != nil:
		if self.current().stateId == TeamRepairReading {
			self.change(func(state *teamRepairState) {
				state.stateId, state.errorId = TeamRepairFailed, sidecarTeamErrorOf(err).code
			})
		}
		return sidecarTeamErrorOf(err)
	case answer.Error != nil && (answer.Error.Code == TeamRepairErrorExpired || answer.Error.Code == TeamRepairErrorRefused):
		self.end(answer.Error.Code)
		return &sidecarTeamError{code: answer.Error.Code}
	}
	if answer.Idp != nil {
		self.change(func(state *teamRepairState) {
			state.stateId, state.errorId = TeamRepairReady, ""
			state.required, state.accessDays, state.providers = answer.Idp.SsoRequired, answer.Idp.AccessDays, nil
			state.done, state.open = answer.Done, answer.Open
			for _, provider := range answer.Idp.Providers {
				if provider != nil && provider.IdpId != nil {
					state.providers = append(state.providers, SidecarTeamProviderRow{
						Id: provider.IdpId.String(), Issuer: provider.Issuer, ClientId: provider.ClientId, AuthId: provider.ClientAuth,
						Used: provider.Used, CanRenew: provider.ClientAuth == SidecarTeamAuthClientSecret,
					})
				}
			}
		})
	}
	if answer.Error != nil {
		return &sidecarTeamError{code: answer.Error.Code}
	}
	return nil
}

func (self *TeamRepairViewController) end(errorId string) {
	self.change(func(state *teamRepairState) {
		if state.change != nil {
			state.change.withoutSecret()
		}
		state.stateId, state.errorId, state.change, state.open = TeamRepairEnded, errorId, nil, nil
	})
}

// The server's name of an act of the page.
func teamRepairActOf(act string) string {
	switch act {
	case SidecarTeamSignInRenew:
		return teamRepairActSecret
	case SidecarTeamSignInRemove:
		return teamRepairActRemove
	case SidecarTeamSignInNotRequire:
		return teamRepairActNotRequire
	}
	return ""
}

func (self *teamRepairState) can(act string) bool {
	return self.stateId == TeamRepairReady && slices.Contains(self.open, teamRepairActOf(act))
}

// Opens change in place of one that is not being sent.
func (self *TeamRepairViewController) openChange(act string, providerId string) {
	self.do(func() {
		state := self.current()
		if !state.can(act) || state.change != nil && state.change.step == SidecarTeamStepSending {
			return
		}
		change := &sidecarTeamSignInChange{act: act, step: SidecarTeamStepConfirm, effectUnknown: act == SidecarTeamSignInRemove}
		if act != SidecarTeamSignInNotRequire {
			at := slices.IndexFunc(state.providers, func(provider SidecarTeamProviderRow) bool { return provider.Id == providerId })
			if at < 0 || act == SidecarTeamSignInRenew && !state.providers[at].CanRenew {
				return
			}
			change.providerId, change.issuer = providerId, state.providers[at].Issuer
			change.endsRequired = act == SidecarTeamSignInRemove && len(state.providers) == 1 && state.required
		}
		self.nextId += 1
		change.id = self.nextId
		self.setChange(change)
	})
}

func (self *TeamRepairViewController) setChange(change *sidecarTeamSignInChange) {
	self.change(func(state *teamRepairState) {
		if state.change != nil && (change == nil || change.secret != state.change.secret) {
			state.change.withoutSecret()
		}
		state.change = change
	})
}

// Asks for a new client secret of a provider that has one.
func (self *TeamRepairViewController) OpenRenew(providerId string) {
	providerId = idTextOf(providerId)
	self.openChange(SidecarTeamSignInRenew, providerId)
}

// Asks whether to remove a provider.
func (self *TeamRepairViewController) OpenRemove(providerId string) {
	providerId = idTextOf(providerId)
	self.openChange(SidecarTeamSignInRemove, providerId)
}

// Asks whether to end that everyone must sign in through the provider.
func (self *TeamRepairViewController) OpenNotRequire() {
	self.openChange(SidecarTeamSignInNotRequire, "")
}

// The new client secret as it is typed. It is cleared once it was sent, and when
// the change or the page closes.
func (self *TeamRepairViewController) SetNewSecret(id int64, clientSecret string) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id {
			self.setChange(change.withSecret(clientSecret))
		}
	})
}

// Closes the change, unless it is being sent.
func (self *TeamRepairViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step != SidecarTeamStepSending {
			self.setChange(nil)
		}
	})
}

// Makes the change, once.
func (self *TeamRepairViewController) ConfirmChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.id != id || !change.whole(self.settings.SignIn) || !state.can(change.act) {
			return
		}
		sending := change.sending()
		self.setChange(sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*teamRepairAnswer, error) {
			// sent or not, it is not kept
			defer sending.secret.clear()
			ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
			defer cancel()
			return self.source.call(ctx, teamRepairActOf(sending.act), sending.providerId, sending.secret)
		}, func(answer *teamRepairAnswer, err error) {
			refusal := self.answered(answer, err)
			if self.current().stateId == TeamRepairEnded {
				return
			}
			var sentErr error
			if refusal != nil {
				sentErr = refusal
				if err != nil {
					// it may have been done
					sentErr = sidecarTeamWriteErrorOf(refusal)
				}
			}
			self.setChange(sending.sent(0, sentErr))
			if refusal != nil {
				self.read()
			}
		})
	})
}

// The refusal of a write that nothing answered: it says nothing of whether the
// server did it.
func sidecarTeamWriteErrorOf(refusal *sidecarTeamError) *sidecarTeamError {
	if refusal.code == SidecarTeamErrorFailed {
		return &sidecarTeamError{code: SidecarTeamErrorUnknown, message: refusal.message}
	}
	return refusal
}

func (self *TeamRepairViewController) GetSnapshot() *TeamRepairSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *TeamRepairViewController) GetSnapshotSince(version int64) *TeamRepairSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &TeamRepairSnapshot{
		Version: nowVersion, StateId: state.stateId, NetworkName: self.networkName, ExpireMillis: self.expireMillis,
		Providers: &SidecarTeamProviderRowList{}, Required: state.required, AccessDays: state.accessDays,
		CanRenew: state.can(SidecarTeamSignInRenew), CanRemove: state.can(SidecarTeamSignInRemove), CanNotRequire: state.can(SidecarTeamSignInNotRequire),
		ErrorId: state.errorId,
	}
	for i := range state.providers {
		row := state.providers[i]
		snapshot.Providers.Add(&row)
	}
	did := func(act string) bool { return slices.Contains(state.done, act) }
	switch {
	case did(teamRepairActNotRequire) || did(teamRepairActRemove) && !state.required:
		snapshot.NextId = TeamRepairNextOwn
	case did(teamRepairActSecret):
		snapshot.NextId = TeamRepairNextTeam
	}
	if state.stateId == TeamRepairReady && snapshot.NextId != TeamRepairNextOwn && !snapshot.CanRemove && !snapshot.CanNotRequire {
		snapshot.ReasonId = TeamRepairErrorOtherOwner
	}
	if state.change != nil {
		notNow := ""
		if !state.can(state.change.act) {
			notNow = TeamRepairErrorUsed
		}
		snapshot.Change = state.change.snapshot(self.settings.SignIn, notNow)
	}
	return snapshot
}

// The server's call.
type teamRepairApiSource struct {
	api   *Api
	token *sidecarTeamSecret
}

func (self *teamRepairApiSource) call(ctx context.Context, action string, providerId string, secret *sidecarTeamSecret) (*teamRepairAnswer, error) {
	body, err := json.Marshal(&struct {
		Token        string `json:"token"`
		Action       string `json:"action"`
		IdpId        string `json:"idp_id,omitempty"`
		ClientSecret string `json:"client_secret,omitempty"`
	}{Token: self.token.text(), Action: action, IdpId: providerId, ClientSecret: secret.text()})
	if err != nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	defer clear(body)
	answerJson, err := self.api.teamRepairCall(ctx, body)
	if err != nil {
		var status *connect.HttpStatusError
		if errors.As(err, &status) && status != nil {
			refusal, _ := sidecarTeamStatusError(status)
			// the server's words of a request, never what it was sent
			refusal.message = strings.TrimSpace(refusal.message)
			return nil, refusal
		}
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	answer := &teamRepairAnswer{}
	if json.Unmarshal(answerJson, answer) != nil || answer.Idp == nil && answer.Error == nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return answer, nil
}
