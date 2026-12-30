//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_secret_save_view_controller.go -- saving a private value in the app (Settings > Privacy, "Saved secrets"; T41,
// owner decision 1653), as `ur secrets add` does: for an address of a service that the person connected, under a name
// that their agents ask for it by. The value is redacted on this device for good before it is saved, and each run that
// uses it is confirmed apart.
//
// On ur.io the key origin's own sheet draws it (sidecar_secret_save_sheet_js.go), and the passkey confirms the save.
//
//   - No snapshot, event or error has the value. It is held for the one call that saves it, and cleared after.
//   - What came of a call whose answer was lost is what the list of saved secrets says, not what the call suggests.

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

type SidecarSecretSaveListener interface {
	SecretSaveChanged()
}

// What is wrong with the name (SidecarSecretSaveSnapshot.NameErrorId), "" for nothing. Keep these untyped so gomobile
// exports them on every app platform.
const (
	// other characters than letters, digits, spaces, dots, hyphens and underscores, or more than NameCharacterCount
	SidecarSecretSaveNameCharacters = "characters"
	SidecarSecretSaveNameTaken      = "taken"
)

// Why the last press saved nothing (SidecarSecretSaveSnapshot.ErrorId), "" for none.
const (
	// too long, or no text
	SidecarSecretSaveErrorValue = "value"
	// the service isn't connected any more, or not with this address
	SidecarSecretSaveErrorPlace  = "place"
	SidecarSecretSaveErrorFailed = "failed"
	// no answer came, and the saved secrets can't be read: it may be saved
	SidecarSecretSaveErrorUnsure = "unsure"
)

// One address of a connected service, which a secret can be saved for. Immutable.
type SidecarSecretPlace struct {
	// what Choose takes
	Key string `json:"key"`
	// the connected account's name, a person's text
	Label   string `json:"label"`
	Address string `json:"address"`
	// a SidecarHumanInputAddress* reason to read Address twice, "" for none
	AddressFlag string `json:"address_flag"`
	Chosen      bool   `json:"chosen"`
}

type SidecarSecretPlaceList struct {
	exportedList[*SidecarSecretPlace]
}

func NewSidecarSecretPlaceList() *SidecarSecretPlaceList {
	return &SidecarSecretPlaceList{
		exportedList: *newExportedList[*SidecarSecretPlace](),
	}
}

// What the sheet draws. Immutable.
type SidecarSecretSaveSnapshot struct {
	Version int64 `json:"version"`
	// of Places. Empty: no service is connected that a secret can be saved for
	Read   *SidecarReadState       `json:"read"`
	Places *SidecarSecretPlaceList `json:"places"`
	// as the person typed it
	Name string `json:"name"`
	// a SidecarSecretSaveName* value, "" for none and while there is no name
	NameErrorId        string `json:"name_error_id"`
	NameCharacterCount int    `json:"name_character_count"`
	// a place is chosen and the name can be used: Save works once the secret's field has something
	CanSave bool `json:"can_save"`
	Saving  bool `json:"saving"`
	// it is saved, under Name. The sheet closes, and the page under it reads again
	Saved bool `json:"saved"`
	// a SidecarSecretSaveError* value, "" for none
	ErrorId string `json:"error_id"`
}

type sidecarSecretSaveSettings struct {
	// How long a save may take, with the wait for a repository that another device is making.
	SaveTimeout time.Duration
}

func defaultSidecarSecretSaveSettings() *sidecarSecretSaveSettings {
	return &sidecarSecretSaveSettings{
		SaveTimeout: 90 * time.Second,
	}
}

// Where the places are read and the secret is saved. Each method runs off the view's goroutine.
type sidecarSecretSaveSource interface {
	sidecarViewMember
	places(ctx context.Context) ([]sidecar.HumanSecretChoice, error)
	saved(ctx context.Context) ([]sidecar.HumanSecret, error)
	// keeps nothing of value
	save(ctx context.Context, name string, place sidecar.HumanSecretChoice, value []byte) error
}

type sidecarSecretSaveRead struct {
	places []sidecar.HumanSecretChoice
	// the names in use, nil when they can't be read: a save says then whether one is
	names map[string]bool
}

type sidecarSecretSaveState struct {
	read    sidecarRead
	places  []sidecar.HumanSecretChoice
	names   map[string]bool
	chosen  string
	name    string
	saving  bool
	saved   bool
	errorId string
}

// The sheet's controller, for one secret. It is safe for concurrent use.
type SidecarSecretSaveViewController struct {
	*sidecarView[sidecarSecretSaveState]
	source sidecarSecretSaveSource

	reader *sidecarReader[sidecarSecretSaveState, *sidecarSecretSaveRead]
	saves  sidecarViewSends
}

// Opens the sheet for the member signed in to api.
func (self *Sidecar) OpenSecretSaveViewController(api *Api) *SidecarSecretSaveViewController {
	return self.openSecretSave(self.ctx, api, defaultSidecarSecretSaveSettings())
}

func (self *Sidecar) openSecretSave(ctx context.Context, api *Api, settings *sidecarSecretSaveSettings) *SidecarSecretSaveViewController {
	source := &sidecarSecretSaveNetworkSource{sidecarNetworkMember: newSidecarNetworkMember(self, api), settings: settings}
	return newSidecarSecretSaveViewController(ctx, source, defaultSidecarViewSettings())
}

func newSidecarSecretSaveViewController(ownerCtx context.Context, source sidecarSecretSaveSource, settings *sidecarViewSettings) *SidecarSecretSaveViewController {
	self := &SidecarSecretSaveViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarSecretSaveState{}, sidecarViewHooks[sidecarSecretSaveState]{
		member: source,
		left: func(state *sidecarSecretSaveState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reader.ask(false)
		},
		forget: func(state *sidecarSecretSaveState) {
			if state.read.hidden != "" {
				*state = sidecarSecretSaveState{read: state.read, saving: state.saving, saved: state.saved}
			}
		},
	})
	self.reader = &sidecarReader[sidecarSecretSaveState, *sidecarSecretSaveRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSecretSaveState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarSecretSaveRead, error) {
			places, err := source.places(ctx)
			if err != nil {
				return nil, err
			}
			saved, err := source.saved(ctx)
			if err != nil {
				return &sidecarSecretSaveRead{places: places}, nil
			}
			return &sidecarSecretSaveRead{places: places, names: sidecarSecretNames(saved)}, nil
		},
		set: func(state *sidecarSecretSaveState, answer *sidecarSecretSaveRead) bool {
			state.places, state.names = answer.places, answer.names
			if state.place() == nil {
				state.chosen = ""
			}
			if len(state.places) == 1 {
				state.chosen = sidecarSecretPlaceKey(state.places[0])
			}
			return len(state.places) == 0
		},
	}
	return self
}

func sidecarSecretNames(saved []sidecar.HumanSecret) map[string]bool {
	names := map[string]bool{}
	for _, secret := range saved {
		names[secret.Name] = true
	}
	return names
}

func sidecarSecretPlaceKey(place sidecar.HumanSecretChoice) string {
	return place.Destination.ConnectionId.String() + " " + place.Destination.Origin
}

func (self *SidecarSecretSaveViewController) AddListener(listener SidecarSecretSaveListener) Sub {
	return self.listen(listener.SecretSaveChanged)
}

func (self *SidecarSecretSaveViewController) GetSnapshot() *SidecarSecretSaveSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSecretSaveSnapshot{
		Version: version, Read: state.read.snapshot(), Places: NewSidecarSecretPlaceList(), Name: state.name, NameErrorId: state.nameErrorId(),
		NameCharacterCount: sidecar.DefaultHumanInputSettings().LabelCharacterCount, CanSave: state.canSave(), Saving: state.saving, Saved: state.saved,
		ErrorId: state.errorId,
	}
	if state.read.hidden != "" {
		return snapshot
	}
	for _, place := range state.places {
		key := sidecarSecretPlaceKey(place)
		snapshot.Places.Add(&SidecarSecretPlace{
			Key: key, Label: place.Label, Address: place.Destination.Origin, AddressFlag: place.Destination.Flag(), Chosen: key == state.chosen,
		})
	}
	return snapshot
}

// The chosen place, nil for none.
func (self *sidecarSecretSaveState) place() *sidecar.HumanSecretChoice {
	for _, place := range self.places {
		if sidecarSecretPlaceKey(place) == self.chosen {
			return &place
		}
	}
	return nil
}

func (self *sidecarSecretSaveState) nameErrorId() string {
	name := strings.TrimSpace(self.name)
	switch {
	case name == "" || self.saving || self.saved:
		// one that is being saved may be in the list already
		return ""
	case !sidecar.HumanSecretNameValid(name):
		return SidecarSecretSaveNameCharacters
	case self.names[name]:
		return SidecarSecretSaveNameTaken
	}
	return ""
}

func (self *sidecarSecretSaveState) canSave() bool {
	return self.read.hidden == "" && self.read.answered && self.place() != nil && strings.TrimSpace(self.name) != "" && self.nameErrorId() == "" &&
		!self.saving && !self.saved
}

// Reads the places again, as after the person connected a service.
func (self *SidecarSecretSaveViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// The address that the secret may be sent to, by its key.
func (self *SidecarSecretSaveViewController) Choose(key string) {
	self.set(func(state *sidecarSecretSaveState) {
		held := state.chosen
		state.chosen = key
		if state.place() == nil {
			state.chosen = held
		}
	})
}

// As the person types it. Spaces around it are no part of the name.
func (self *SidecarSecretSaveViewController) SetName(name string) {
	self.set(func(state *sidecarSecretSaveState) { state.name = name })
}

// A choice of the person's, which what the last press came to no longer fits.
func (self *SidecarSecretSaveViewController) set(set func(state *sidecarSecretSaveState)) {
	self.do(func() {
		if state := self.current(); state.saving || state.saved {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarSecretSaveState) {
			set(state)
			state.errorId = ""
		})
	})
}

// Saves what is in the secret's field, which the app clears at once. value is copied and then cleared, since a binding
// hands over a copy that no app can reach.
func (self *SidecarSecretSaveViewController) Save(value []byte) {
	secret := newSidecarTeamSecret(bytes.Clone(value))
	clear(value)
	self.do(func() {
		state := self.current()
		if !state.canSave() {
			secret.clear()
			return
		}
		valid := false
		secret.use(func(value []byte) { valid = sidecar.HumanSecretValueValid(value) })
		if !valid {
			secret.clear()
			sidecarViewSet(self.sidecarView, func(state *sidecarSecretSaveState) { state.errorId = SidecarSecretSaveErrorValue })
			return
		}
		name, place := strings.TrimSpace(state.name), *state.place()
		sidecarViewSet(self.sidecarView, func(state *sidecarSecretSaveState) {
			state.name, state.saving, state.errorId = name, true, ""
		})
		sidecarViewSend(self.sidecarView, &self.saves, func(ctx context.Context) (string, error) {
			defer secret.clear()
			return self.save(ctx, name, place, secret), nil
		}, func(errorId string, err error) {
			// a send that never ran, as after another person signed in
			secret.clear()
			if err != nil {
				errorId = SidecarSecretSaveErrorFailed
			}
			sidecarViewSet(self.sidecarView, func(state *sidecarSecretSaveState) {
				state.saving, state.saved = false, errorId == ""
				if errorId == SidecarSecretSaveNameTaken {
					// the name's own line says it
					state.names, errorId = map[string]bool{name: true}, ""
				}
				state.errorId = errorId
			})
			if !self.stopped && !self.current().saved {
				self.reader.ask(false)
			}
		})
	})
	if self.ctx.Err() != nil {
		// the sheet closed, and nothing will take it
		secret.clear()
	}
}

// What came of it: "" once it is saved, else a SidecarSecretSaveError* value or SidecarSecretSaveNameTaken. The store
// refuses for any reason with one answer, so the two that the person can put right are looked for first.
func (self *SidecarSecretSaveViewController) save(ctx context.Context, name string, place sidecar.HumanSecretChoice, secret *sidecarTeamSecret) string {
	places, err := self.source.places(ctx)
	if err != nil {
		return SidecarSecretSaveErrorFailed
	}
	offered := false
	for _, other := range places {
		offered = offered || other == place
	}
	if !offered {
		return SidecarSecretSaveErrorPlace
	}
	saved, err := self.source.saved(ctx)
	if err != nil {
		return SidecarSecretSaveErrorFailed
	}
	if sidecarSecretNames(saved)[name] {
		return SidecarSecretSaveNameTaken
	}
	secret.use(func(value []byte) { err = self.source.save(ctx, name, place, value) })
	if err == nil {
		return ""
	}
	saved, err = self.source.saved(context.WithoutCancel(ctx))
	if err != nil {
		return SidecarSecretSaveErrorUnsure
	}
	for _, other := range saved {
		if other.Name == name {
			if other.Destination == place.Destination {
				return ""
			}
			return SidecarSecretSaveNameTaken
		}
	}
	return SidecarSecretSaveErrorFailed
}

// The core in this process, or the daemon that has the network.
type sidecarSecretSaveNetworkSource struct {
	*sidecarNetworkMember
	settings *sidecarSecretSaveSettings
}

// The control methods, whose names a phone's build doesn't have (sidecar's HumanSecretsMethodChoices and its neighbor).
const (
	sidecarControlMethodSecretsChoices = "secrets.choices"
	sidecarControlMethodSecretsAdd     = "secrets.add"
)

// See sidecar's HumanSecretAddParams.
type sidecarControlSecretAddParams struct {
	Network string                    `json:"network,omitempty"`
	Name    string                    `json:"name"`
	Choice  sidecar.HumanSecretChoice `json:"choice"`
	Value   []byte                    `json:"value"`
}

func (self *sidecarSecretSaveNetworkSource) places(ctx context.Context) ([]sidecar.HumanSecretChoice, error) {
	switch {
	case self.core != nil:
		places, err := self.core.HumanInputChoices(ctx)
		return places, sidecarSecretReadError(err)
	case self.remote != nil:
		places, err := sidecarDaemonCall[[]sidecar.HumanSecretChoice](ctx, self.remote, sidecarControlMethodSecretsChoices, false, sidecarSecretListParams)
		if err != nil {
			return nil, sidecarSecretReadError(err)
		}
		return *places, nil
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarSecretSaveNetworkSource) saved(ctx context.Context) ([]sidecar.HumanSecret, error) {
	switch {
	case self.core != nil:
		return self.core.SavedHumanInputs(ctx)
	case self.remote != nil:
		saved, err := sidecarDaemonCall[[]sidecar.HumanSecret](ctx, self.remote, sidecarControlMethodSecretsList, false, sidecarSecretListParams)
		if err != nil {
			return nil, err
		}
		return *saved, nil
	}
	return nil, errSidecarViewNotBuilt()
}

func sidecarSecretListParams(network string) any {
	return &sidecarControlSecretsParams{Network: network}
}

// A device of the Team's, as one that runs its agents, keeps no person's secrets.
func sidecarSecretReadError(err error) error {
	if err != nil && sidecarTeamAccessIs(err, sidecar.ErrRedactionsTagged) {
		return &sidecarReadError{state: SidecarReadUnavailable, cause: err}
	}
	return err
}

// The person's press on Save is the confirmation. On a session of its own at a daemon, since it may take longer than a
// call of the shared one.
func (self *sidecarSecretSaveNetworkSource) save(ctx context.Context, name string, place sidecar.HumanSecretChoice, value []byte) error {
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.SaveTimeout)
	defer cancel()
	switch {
	case self.core != nil:
		return self.core.SaveHumanInput(ctx, name, place, value)
	case self.remote != nil:
		params := &sidecarControlSecretAddParams{Network: sidecarBackendNetwork(self.remote), Name: name, Choice: place, Value: value}
		return sidecarCallApart(ctx, self.remote, sidecarControlMethodSecretsAdd, params, true, &struct{}{})
	}
	return errors.New("no sidecar has the network")
}
