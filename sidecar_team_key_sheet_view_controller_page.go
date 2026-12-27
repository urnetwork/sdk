//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_key_sheet_view_controller_page.go -- the key origin's own sheet for an auth key whose devices nobody is asked
// about (DESIGN-UI.md's TM4; DESIGN §7.8, §7.9; decision 1441), for the frame alone (js/page_views.json's frame_only): ur.io's
// page only asks for the sheet. The person chooses the role, how many devices, how many days and the name in it.
//
// Confirm names the digest of all that the sheet showed. The browser's passkey signs what lets the devices in, once, then the
// page sends the one request with its sign-in (sidecar_team_page_requests.go), whose answer lets no device in without a
// person's yes, and this device joins the two (sidecar's MakePreApprovedAuthKey). The whole key is a secret: it is shown and copied here
// alone, never crosses to the page, and is gone once the person has it or the sheet closes.

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The days that a new key has until the person chooses others.
const sidecarTeamKeySheetDays = 7

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamKeySheetViewListener interface {
	TeamKeySheetChanged()
}

// The sheet as it is now.
type SidecarTeamKeySheetSnapshot struct {
	Version int64 `json:"version"`
	// it was read: before, nothing below counts
	Ready bool `json:"ready"`
	// SidecarTeamStepEdit, SidecarTeamStepSending, SidecarTeamStepDone with Key, or SidecarTeamStepFailed with ErrorId, which
	// an edit ends
	StateId string `json:"state_id"`
	// a SidecarTeamError* value, and of SidecarTeamErrorPresence a SidecarPresenceKey* value
	ErrorId    string `json:"error_id"`
	PresenceId string `json:"presence_id"`
	// why no key can be made here, whatever is chosen: a SidecarTeamNot* value, SidecarTeamKeyNoStorage or a
	// SidecarTeamError* value; "" where one can
	ReasonId string `json:"reason_id"`
	// the Team's own name, "" where the token names none
	NetworkName string `json:"network_name"`
	NetworkId   string `json:"network_id"`

	// the roles that a key can give, and the one chosen, nil for none
	Roles *SidecarTeamAccessChoiceList `json:"roles"`
	Role  *SidecarTeamAccessChoice     `json:"role"`
	// what the Team calls the key, "" for nothing, and why it can't: a SidecarTeamRoleName* value
	KeyName        string `json:"key_name"`
	KeyNameErrorId string `json:"key_name_error_id"`
	// how many devices it lets in, and for how many days
	Uses          int64 `json:"uses"`
	MaxUses       int64 `json:"max_uses"`
	ExpireDays    int64 `json:"expire_days"`
	MaxExpireDays int64 `json:"max_expire_days"`

	// what Confirm names, "" where it can't be made as it is
	Digest string `json:"digest"`
	// done: the whole key, until HandedOver, when it ends, and that its name wasn't saved
	Key          string `json:"key"`
	ExpireMillis int64  `json:"expire_millis"`
	NameUnsaved  bool   `json:"name_unsaved"`
}

type sidecarTeamKeySheetState struct {
	ready       bool
	reason      string
	networkName string
	networkId   string
	roles       []*sidecarTeamKeyRole

	roleKey    string
	name       string
	uses       int64
	expireDays int64

	step string
	err  *sidecarTeamError
	made *sidecar.PreApprovedAuthKey
}

// What the sheet reads.
type sidecarTeamKeySheetRead struct {
	networkName string
	networkId   string
	roles       []*sidecarTeamKeyRole
	reason      string
}

// The controller. Safe for concurrent use.
type SidecarTeamKeySheetViewController struct {
	*sidecarView[sidecarTeamKeySheetState]
	source   *sidecarTeamAccessPageSource
	settings *sidecarTeamAddSettings
	// what the sheet shows stays while the key is made
	confirming atomic.Bool

	// the goroutine's own
	sends sidecarViewSends
	reads sidecarViewAsks
}

// Opens the sheet; close it with it, and a key that nobody took is gone. nil for ur.io's page, which sees no key.
func (self *Sidecar) OpenTeamKeySheetViewController(api *Api) *SidecarTeamKeySheetViewController {
	if !self.framed {
		return nil
	}
	view := &SidecarTeamKeySheetViewController{source: newSidecarTeamViewSource(self, api), settings: defaultSidecarTeamAddSettings()}
	first := sidecarTeamKeySheetState{step: SidecarTeamStepEdit, uses: 1, expireDays: sidecarTeamKeySheetDays}
	view.sidecarView = newSidecarView(self.ctx, defaultSidecarViewSettings(), first, sidecarViewHooks[sidecarTeamKeySheetState]{
		member: newSidecarViewPersonMember(self, api),
		left:   func(state *sidecarTeamKeySheetState) { *state = first },
		start: func() {
			view.keep(view.source.listen(func() { view.do(view.look) }))
			view.look()
		},
		// the key must not outlive the sheet
		forget: func(state *sidecarTeamKeySheetState) { state.made = nil },
	})
	return view
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamKeySheetViewController) AddListener(listener SidecarTeamKeySheetViewListener) Sub {
	return self.listen(listener.TeamKeySheetChanged)
}

func (self *SidecarTeamKeySheetViewController) look() {
	if self.confirming.Load() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecarTeamKeySheetRead, error) {
		return self.read()
	}, func(read *sidecarTeamKeySheetRead, err error) {
		if self.confirming.Load() {
			return
		}
		self.change(func(state *sidecarTeamKeySheetState) {
			state.ready = true
			if err != nil {
				state.reason = sidecarTeamPagePersonError(err).code
				return
			}
			state.networkName, state.networkId, state.roles, state.reason = read.networkName, read.networkId, read.roles, read.reason
			if state.role() == nil {
				state.roleKey = ""
			}
		})
	})
}

// The Team's roles whose keys this person may make, by the log that this device verified.
func (self *SidecarTeamKeySheetViewController) read() (*sidecarTeamKeySheetRead, error) {
	core, err := self.source.core()
	if err != nil {
		return nil, err
	}
	identity := core.Identity()
	if identity == nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorSignedOut}
	}
	access, err := core.TeamAccess()
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	read := &sidecarTeamKeySheetRead{networkName: core.TokenNetworkName(), networkId: connect.Id(identity.NetworkId).String()}
	for _, role := range access.Roles {
		if role == nil || role.Kind != sidecar.TeamAccessRoleTag || !sidecarTeamTagIdValid(role.TagId) {
			continue
		}
		if tagId, err := sidecarTeamKeyTagId(role.TagId); err == nil && core.PreApprovalRefusal([]sidecar.Id{tagId}) == nil {
			read.roles = append(read.roles, &sidecarTeamKeyRole{key: role.Key, name: role.Name, tagId: role.TagId, owned: true})
		}
	}
	switch {
	case core.StorageMode() == sidecar.StorageModeIsland:
		read.reason = SidecarTeamKeyNoStorage
	case len(read.roles) == 0:
		read.reason = SidecarTeamNotRole
	}
	return read, nil
}

func sidecarTeamKeyTagId(text string) (sidecar.Id, error) {
	tagBytes, err := hex.DecodeString(text)
	if err != nil {
		return sidecar.Id{}, err
	}
	return sidecar.IdFromBytes(tagBytes)
}

func (self *sidecarTeamKeySheetState) role() *sidecarTeamKeyRole {
	for _, role := range self.roles {
		if role.key == self.roleKey {
			return role
		}
	}
	return nil
}

// What the state asks for, nil where a key can't be made as it is.
func (self *sidecarTeamKeySheetState) ask(settings *sidecarTeamAddSettings) *sidecar.AuthKeyAsk {
	role := self.role()
	if !self.ready || self.reason != "" || role == nil || self.made != nil || settings.keyNameError(self.name) != "" {
		return nil
	}
	tagId, err := sidecarTeamKeyTagId(role.tagId)
	if err != nil {
		return nil
	}
	return &sidecar.AuthKeyAsk{Name: strings.TrimSpace(self.name), TagId: tagId, Role: role.name, MaxUses: int(self.uses), ExpireDays: int(self.expireDays)}
}

func (self *SidecarTeamKeySheetViewController) maxDays() int64 {
	return self.settings.KeyMaxSeconds / int64(24*time.Hour/time.Second)
}

func (self *SidecarTeamKeySheetViewController) edit(edit func(state *sidecarTeamKeySheetState)) {
	self.do(func() {
		if self.confirming.Load() || self.current().made != nil {
			return
		}
		self.change(func(state *sidecarTeamKeySheetState) {
			state.step, state.err = SidecarTeamStepEdit, nil
			edit(state)
		})
	})
}

// The role that the key's devices take, by the key of one of Roles.
func (self *SidecarTeamKeySheetViewController) SetRole(key string) {
	self.edit(func(state *sidecarTeamKeySheetState) {
		if slices.ContainsFunc(state.roles, func(role *sidecarTeamKeyRole) bool { return role.key == key }) {
			state.roleKey = key
		}
	})
}

// What the Team calls the key, "" for nothing.
func (self *SidecarTeamKeySheetViewController) SetKeyName(name string) {
	self.edit(func(state *sidecarTeamKeySheetState) { state.name = name })
}

// How many devices the key lets in.
func (self *SidecarTeamKeySheetViewController) SetUses(uses int64) {
	self.edit(func(state *sidecarTeamKeySheetState) { state.uses = min(max(uses, 1), self.settings.KeyMaxUses) })
}

// For how many days it lets them in.
func (self *SidecarTeamKeySheetViewController) SetExpireDays(days int64) {
	self.edit(func(state *sidecarTeamKeySheetState) { state.expireDays = min(max(days, 1), self.maxDays()) })
}

// Makes the key that the sheet shows, which digest names, once the browser's passkey says yes. It answers when that is over: an
// error where no key was made.
func (self *SidecarTeamKeySheetViewController) Confirm(digest string) error {
	if !self.confirming.CompareAndSwap(false, true) {
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	state, _, _ := self.since(0)
	ask := state.ask(self.settings)
	if ask == nil || digest == "" || ask.Digest() != digest {
		self.confirming.Store(false)
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	self.do(func() {
		self.change(func(state *sidecarTeamKeySheetState) { state.step, state.err = SidecarTeamStepSending, nil })
	})
	done := make(chan error, 1)
	end := func(err error) {
		select {
		case done <- err:
		default:
		}
	}
	// once it began it ends with the Worker, and not with the sheet
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecar.PreApprovedAuthKey, error) {
		made, err := self.make(ctx, ask)
		if err != nil {
			refusal := sidecarTeamKeySheetError(err)
			end(refusal)
			return nil, refusal
		}
		end(nil)
		return made, nil
	}, func(made *sidecar.PreApprovedAuthKey, err error) {
		self.confirming.Store(false)
		if errors.Is(err, errSidecarViewLeft) {
			// the person signed out before it began
			end(err)
			return
		}
		self.change(func(state *sidecarTeamKeySheetState) {
			if state.step, state.err, state.made = SidecarTeamStepDone, nil, made; err != nil {
				state.step, state.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			}
		})
		// what they may do can have changed meanwhile
		self.look()
	})
	select {
	case err := <-done:
		return err
	case <-self.ownerCtx.Done():
		return errSidecarViewLeft
	}
}

func (self *SidecarTeamKeySheetViewController) make(ctx context.Context, ask *sidecar.AuthKeyAsk) (*sidecar.PreApprovedAuthKey, error) {
	core, err := self.source.core()
	if err != nil {
		return nil, err
	}
	ctx = withSidecarFramePresence(ctx, self.source.owner.pagePresence())
	return core.MakePreApprovedAuthKey(ctx, ask, func(ctx context.Context) (*sidecar.AuthKeyMinted, error) {
		return self.source.requestAuthKey(ctx, ask)
	}, self.source.endAuthKey, self.source.owner.pageSavePresence(ctx, &sidecar.HarnessSaveStep{Save: sidecar.HarnessSaveTeamAuthKey}))
}

// What the core or the server says of a key that wasn't made, by the page's ids.
func sidecarTeamKeySheetError(err error) *sidecarTeamError {
	switch {
	case errors.Is(err, sidecar.ErrPreApprovalStorage):
		return &sidecarTeamError{code: SidecarTeamKeyNoStorage}
	case errors.Is(err, sidecar.ErrPreApprovalRefused):
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	case errors.Is(err, sidecar.ErrPreApprovalUnavailable) && !errors.Is(err, sidecar.ErrSidecarActPresence):
		return &sidecarTeamError{code: SidecarTeamErrorUnavailable}
	}
	return sidecarTeamPagePersonError(err)
}

// The person has the key: it is shown no more.
func (self *SidecarTeamKeySheetViewController) HandedOver() {
	self.do(func() {
		self.change(func(state *sidecarTeamKeySheetState) { state.made = nil })
		self.look()
	})
}

// The snapshot now.
func (self *SidecarTeamKeySheetViewController) GetSnapshot() *SidecarTeamKeySheetSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamKeySheetSnapshot{
		Version: version, Ready: state.ready, StateId: state.step, ReasonId: state.reason, NetworkName: state.networkName, NetworkId: state.networkId,
		Roles: &SidecarTeamAccessChoiceList{}, KeyName: state.name, KeyNameErrorId: self.settings.keyNameError(state.name),
		Uses: state.uses, MaxUses: self.settings.KeyMaxUses, ExpireDays: state.expireDays, MaxExpireDays: self.maxDays(),
	}
	for _, role := range state.roles {
		snapshot.Roles.Add(role.choice())
	}
	if role := state.role(); role != nil {
		snapshot.Role = role.choice()
	}
	if state.err != nil {
		snapshot.ErrorId, snapshot.PresenceId = state.err.code, state.err.presence()
	}
	if ask := state.ask(self.settings); ask != nil && state.step != SidecarTeamStepSending {
		snapshot.Digest = ask.Digest()
	}
	if made := state.made; made != nil {
		snapshot.Key, snapshot.ExpireMillis, snapshot.NameUnsaved = made.AuthKey, made.NotAfter.UnixMilli(), made.NameUnsaved
	}
	return snapshot
}
