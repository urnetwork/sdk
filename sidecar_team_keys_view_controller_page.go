//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_keys_view_controller_page.go -- what only a device of the Team knows of its auth keys, for ur.io's list of them
// (DESIGN-UI.md's TM4; DESIGN §7.8, §7.9). The page's own Team lists the keys that the server has (teamAdd), which knows neither
// a key's name nor that its devices are let in without a question. Here are both, by the log and the config that the Worker's
// core verified, each under the server's id of the key.
//
// One whose statement no name says the key of has a row of its own (Id "" and OnlyAdmits), as every app's list has it: a copy of
// such a key can still let devices in, and ending it here is what stops that. A key with a name whose key the server no longer
// has is told by the page, whose list has no such id.
//
// EndLettingIn takes access away and gives none, so it asks nobody but the person on the page.

import (
	"cmp"
	"context"
	"encoding/hex"
	"slices"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The most rows: the newest keys come first.
const sidecarTeamKeyNamedRowCount = 500

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamKeysViewListener interface {
	TeamKeysChanged()
}

// What the Team knows of one auth key.
type SidecarTeamKeyKnown struct {
	// what EndLettingIn takes
	Key string `json:"key"`
	// the server's id of the key, "" where no name says it
	Id   string `json:"id"`
	Name string `json:"name"`
	// the role that its devices take, nil for one that lets nobody in by itself
	Role *SidecarTeamAccessChoice `json:"role"`
	// it lets devices in without a question until then, LetInLeft more of them; 0 for one that lets nobody in by itself
	AdmitsUntilMillis int64 `json:"admits_until_millis"`
	LetInLeft         int64 `json:"let_in_left"`
	// no name says which key of the server's it is
	OnlyAdmits bool `json:"only_admits"`
	// it is ended at this moment, or the end failed: a SidecarTeamStep* value and a SidecarTeamError* value, else ""
	EndStateId string `json:"end_state_id"`
	EndErrorId string `json:"end_error_id"`
}

type SidecarTeamKeyKnownList struct {
	exportedList[*SidecarTeamKeyKnown]
}

// A role of the access policy that this person can give the devices of a key, which wait for a person all the same.
type SidecarTeamKeyTag struct {
	// what the page's own Team makes the key with (its SetKeyTag)
	TagId string `json:"tag_id"`
	// a person's text
	Name string `json:"name"`
}

type SidecarTeamKeyTagList struct {
	exportedList[*SidecarTeamKeyTag]
}

// The keys as this device knows them now.
type SidecarTeamKeysSnapshot struct {
	Version int64 `json:"version"`
	// it was read, and why not: a SidecarTeamError* value
	Ready   bool                     `json:"ready"`
	ErrorId string                   `json:"error_id"`
	Keys    *SidecarTeamKeyKnownList `json:"keys"`
	// any role for an Owner or Admin, and for everybody else the ones they own, by the policy that this device verified. The
	// server decides again as the key is made
	Tags *SidecarTeamKeyTagList `json:"tags"`
	// why this person can make none that lets devices in, "" where they can (OpenTeamKeySheetViewController): a
	// SidecarTeamNot* value or SidecarTeamKeyNoStorage
	MakeReasonId string `json:"make_reason_id"`
}

type sidecarTeamKeysState struct {
	ready bool
	err   *sidecarTeamError
	read  *sidecarTeamKeysRead
	// by the row's key
	ending map[string]string
	failed map[string]string
}

type sidecarTeamKeysRead struct {
	keys       []*SidecarTeamKeyKnown
	tags       []*SidecarTeamKeyTag
	makeReason string
}

// The controller. Safe for concurrent use.
type SidecarTeamKeysViewController struct {
	*sidecarView[sidecarTeamKeysState]
	source *sidecarTeamAccessPageSource

	// the goroutine's own
	sends sidecarViewSends
	reads sidecarViewAsks
}

// Close it with the screen.
func (self *Sidecar) OpenTeamKeysViewController(api *Api) *SidecarTeamKeysViewController {
	view := &SidecarTeamKeysViewController{source: newSidecarTeamViewSource(self, api)}
	view.sidecarView = newSidecarView(self.ctx, defaultSidecarViewSettings(), sidecarTeamKeysState{}, sidecarViewHooks[sidecarTeamKeysState]{
		member: newSidecarViewPersonMember(self, api),
		left:   func(state *sidecarTeamKeysState) { *state = sidecarTeamKeysState{} },
		start: func() {
			view.keep(view.source.listen(func() { view.do(view.look) }))
			view.look()
		},
	})
	return view
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamKeysViewController) AddListener(listener SidecarTeamKeysViewListener) Sub {
	return self.listen(listener.TeamKeysChanged)
}

func (self *SidecarTeamKeysViewController) look() {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecarTeamKeysRead, error) {
		core, err := self.source.core()
		if err != nil {
			return nil, err
		}
		return sidecarTeamKeysOf(core)
	}, func(read *sidecarTeamKeysRead, err error) {
		self.change(func(state *sidecarTeamKeysState) {
			state.ready, state.err = true, sidecarTeamPagePersonError(err)
			if err == nil {
				state.read = read
			}
		})
	})
}

// The keys that the config names, and the statements that let devices in.
func sidecarTeamKeysOf(core *sidecar.Sidecar) (*sidecarTeamKeysRead, error) {
	access, err := core.TeamAccess()
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	states, err := core.DelegationStates()
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	read := &sidecarTeamKeysRead{makeReason: SidecarTeamNotRole}
	roles := map[string]*SidecarTeamAccessChoice{}
	for _, role := range access.Roles {
		if role == nil || role.Kind != sidecar.TeamAccessRoleTag || !sidecarTeamTagIdValid(role.TagId) {
			continue
		}
		roles[idDigitsOf(role.TagId)] = (&sidecarTeamKeyRole{key: role.Key, name: role.Name}).choice()
		// only an Owner or Admin has rights to give
		if role.MayApply || len(access.MayGiveRights) != 0 {
			read.tags = append(read.tags, &SidecarTeamKeyTag{TagId: role.TagId, Name: sidecarViewLine(role.Name)})
		}
		if tagId, err := sidecar.ParseId(role.TagId); err == nil && core.PreApprovalRefusal([]sidecar.Id{tagId}) == nil {
			read.makeReason = ""
		}
	}
	if core.StorageMode() == sidecar.StorageModeIsland {
		read.makeReason = SidecarTeamKeyNoStorage
	}
	letsIn := map[string]*SidecarTeamKeyKnown{}
	for _, state := range sidecarTeamLettingIn(states) {
		if !time.Now().Before(state.NotAfter) {
			continue
		}
		row := &SidecarTeamKeyKnown{OnlyAdmits: true, AdmitsUntilMillis: state.NotAfter.UnixMilli(), LetInLeft: int64(state.AdmissionsLeft)}
		for _, tagId := range state.TagIds {
			if role := roles[hex.EncodeToString(tagId.Bytes())]; row.Role == nil {
				row.Role = role
			}
		}
		letsIn[string(state.DelegationId)] = row
	}
	named, _ := core.AuthKeysNamed()
	for authKeyId, key := range named {
		row := letsIn[string(key.DelegationId)]
		if len(key.DelegationId) == 0 || row == nil {
			row = &SidecarTeamKeyKnown{}
			read.keys = append(read.keys, row)
		}
		row.Id, row.Key, row.Name, row.OnlyAdmits = connect.Id(authKeyId).String(), connect.Id(authKeyId).String(), sidecarViewLine(key.Name), false
	}
	for delegationId, row := range letsIn {
		// its statement ends by this name, whatever the key is called
		row.Key = sidecarTeamOnlyAdmitsKey + hex.EncodeToString([]byte(delegationId))
		read.keys = append(read.keys, row)
	}
	slices.SortFunc(read.keys, func(a *SidecarTeamKeyKnown, b *SidecarTeamKeyKnown) int {
		// what still lets devices in stands first, then the newest keys, whose ids start with their time
		return cmp.Or(cmp.Compare(b.AdmitsUntilMillis, a.AdmitsUntilMillis), cmp.Compare(b.Id, a.Id), cmp.Compare(a.Key, b.Key))
	})
	read.keys = read.keys[:min(len(read.keys), sidecarTeamKeyNamedRowCount)]
	return read, nil
}

// Ends that the key lets devices in without a question, by its row's Key. A key that the server has is ended there too, by the
// page's own Team, or its devices ask a person from then on.
func (self *SidecarTeamKeysViewController) EndLettingIn(key string) {
	self.do(func() {
		state := self.current()
		if state.read == nil || state.ending[key] != "" {
			return
		}
		i := slices.IndexFunc(state.read.keys, func(row *SidecarTeamKeyKnown) bool { return row.Key == key && row.AdmitsUntilMillis != 0 })
		if i < 0 {
			return
		}
		delegationId, err := hex.DecodeString(key[len(sidecarTeamOnlyAdmitsKey):])
		if err != nil {
			return
		}
		self.setEnd(key, SidecarTeamStepSending, "")
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.endLettingIn(ctx, delegationId)
		}, func(_ struct{}, err error) {
			if err != nil {
				self.setEnd(key, "", sidecarTeamErrorOf(err).code)
			} else {
				self.setEnd(key, "", "")
			}
			self.look()
		})
	})
}

func (self *SidecarTeamKeysViewController) setEnd(key string, step string, errorId string) {
	self.change(func(state *sidecarTeamKeysState) {
		ending, failed := map[string]string{}, map[string]string{}
		for each, held := range state.ending {
			ending[each] = held
		}
		for each, held := range state.failed {
			failed[each] = held
		}
		delete(ending, key)
		delete(failed, key)
		if step != "" {
			ending[key] = step
		}
		if errorId != "" {
			failed[key] = errorId
		}
		state.ending, state.failed = ending, failed
	})
}

// The snapshot now.
func (self *SidecarTeamKeysViewController) GetSnapshot() *SidecarTeamKeysSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamKeysSnapshot{Version: version, Ready: state.ready, Keys: &SidecarTeamKeyKnownList{}, Tags: &SidecarTeamKeyTagList{}}
	if state.err != nil {
		snapshot.ErrorId = state.err.code
	}
	if state.read != nil {
		snapshot.MakeReasonId = state.read.makeReason
		snapshot.Tags.addAll(state.read.tags...)
		for _, held := range state.read.keys {
			row := *held
			if row.EndStateId = state.ending[row.Key]; state.failed[row.Key] != "" {
				row.EndStateId, row.EndErrorId = SidecarTeamStepFailed, state.failed[row.Key]
			}
			snapshot.Keys.Add(&row)
		}
	}
	return snapshot
}
