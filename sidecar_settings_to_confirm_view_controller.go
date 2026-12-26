//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_settings_to_confirm_view_controller.go -- the page of the settings that wait for the person since a device was
// removed, which "Needs you", Settings and the Bot lead to: what holds until they answer, and why each waits.
//
//   - Confirm writes what is shown and chosen as the person's own, all in one write, and once. In a browser it takes the
//     browser's key. Another value is set on the setting's own page, which ends its question too.
//   - Of a setting that is unclear neither value is chosen for the person: it stays open until they choose one.
//   - NotUsed is only told: those are choices that limit nothing, and nothing waits for them.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What the person chose for a setting (SidecarSettingToConfirmRow.Choice). Keep these untyped so gomobile exports them
// on every app platform.
const (
	// nothing yet: Confirm leaves it open
	SidecarSettingChoiceNone = ""
	// Value, as it is shown
	SidecarSettingChoiceKeep = "keep"
	// Theirs, of a setting that is unclear
	SidecarSettingChoiceTheirs = "theirs"
)

// Why nothing was confirmed (SidecarSettingsToConfirmSnapshot.FailedReason), beside SidecarSaveNoKey,
// SidecarSaveNotConfirmed, and a SidecarVault* or SidecarStorage* value while it can't be saved for that.
const (
	SidecarSettingsToConfirmFailed  = "failed"
	SidecarSettingsToConfirmOffline = "offline"
	// what waits is not what was shown any more. It is shown as it is now, and nothing was written
	SidecarSettingsToConfirmChanged = "changed"
)

// One setting on the page.
type SidecarSettingToConfirmRow struct {
	Setting *SidecarSettingToConfirm `json:"setting"`
	// a SidecarSettingChoice* value
	Choice string `json:"choice"`
	// Theirs can be chosen
	CanChooseTheirs bool `json:"can_choose_theirs"`
}

type SidecarSettingToConfirmRowList struct {
	exportedList[*SidecarSettingToConfirmRow]
}

func NewSidecarSettingToConfirmRowList() *SidecarSettingToConfirmRowList {
	return &SidecarSettingToConfirmRowList{
		exportedList: *newExportedList[*SidecarSettingToConfirmRow](),
	}
}

// A choice made on the removed device that isn't used any more. It limits nothing, so nothing waits for it.
type SidecarSettingNotUsed struct {
	// the setting's own name in the member's config, which may be none of SidecarSetting*
	Key        string               `json:"key"`
	Value      *SidecarSettingValue `json:"value"`
	DeviceId   string               `json:"device_id"`
	DeviceName string               `json:"device_name"`
	TimeMillis int64                `json:"time_millis"`
}

type SidecarSettingNotUsedList struct {
	exportedList[*SidecarSettingNotUsed]
}

func NewSidecarSettingNotUsedList() *SidecarSettingNotUsedList {
	return &SidecarSettingNotUsedList{
		exportedList: *newExportedList[*SidecarSettingNotUsed](),
	}
}

// The page. Immutable. Version rises with every change.
type SidecarSettingsToConfirmSnapshot struct {
	Version int64 `json:"version"`
	// empty while nothing waits and nothing went out of use
	Read     *SidecarReadState               `json:"read"`
	Settings *SidecarSettingToConfirmRowList `json:"settings"`
	NotUsed  *SidecarSettingNotUsedList      `json:"not_used"`
	// agents call no model until the person answered: none at all, or none but those on the device
	ModelsWait       bool `json:"models_wait"`
	RemoteModelsWait bool `json:"remote_models_wait"`
	// names what is shown and chosen, for Confirm
	Revision string `json:"revision"`
	// as many settings are chosen, and Confirm can write them
	ChosenCount int  `json:"chosen_count"`
	CanConfirm  bool `json:"can_confirm"`
	// it is on its way
	IsSaving     bool   `json:"is_saving"`
	FailedReason string `json:"failed_reason"`
}

type SidecarSettingsToConfirmListener interface {
	SettingsToConfirmChanged()
}

// What waits, with the names of the member's devices. Immutable.
type sidecarSettingsToConfirmRead struct {
	review      *sidecar.MemberSettingsReview
	deviceNames map[string]string
}

// Where the settings are. Its calls are made off the controller's goroutine.
type sidecarSettingsToConfirmSource interface {
	read(ctx context.Context) (*sidecarSettingsToConfirmRead, error)
	// writes nothing when one of them waits otherwise now (errSidecarSettingsChanged)
	confirm(ctx context.Context, answers []sidecarSettingToConfirmAnswer) error
	listen(changed func()) Sub
}

type sidecarSettingsToConfirmState struct {
	read  sidecarRead
	shown *sidecarSettingsToConfirmRead
	// what the person chose where it isn't what the page begins with, by the setting's name and what was shown of it
	choices map[string]string

	isSaving     bool
	failedReason string
}

// The controller. Its methods are safe for concurrent use; its fields are its goroutine's.
type SidecarSettingsToConfirmViewController struct {
	*sidecarView[sidecarSettingsToConfirmState]

	source  sidecarSettingsToConfirmSource
	reviews sidecarReader[sidecarSettingsToConfirmState, *sidecarSettingsToConfirmRead]
	sends   sidecarViewSends
}

// The settings that wait for the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenSettingsToConfirmViewController(api *Api) *SidecarSettingsToConfirmViewController {
	return newSidecarSettingsToConfirmViewController(self.ctx, newSidecarSettingsToConfirmSource(self, api), newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

func newSidecarSettingsToConfirmViewController(
	ownerCtx context.Context,
	source sidecarSettingsToConfirmSource,
	member sidecarViewMember,
	settings *sidecarViewSettings,
) *SidecarSettingsToConfirmViewController {
	self := &SidecarSettingsToConfirmViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarSettingsToConfirmState{}, sidecarViewHooks[sidecarSettingsToConfirmState]{
		member: member,
		left: func(state *sidecarSettingsToConfirmState) {
			*state = sidecarSettingsToConfirmState{read: sidecarRead{hidden: SidecarReadNotAllowed}}
		},
		start: func() {
			self.keep(source.listen(func() { self.do(func() { self.reviews.ask(false) }) }))
			self.reviews.ask(false)
		},
	})
	self.reviews = sidecarReader[sidecarSettingsToConfirmState, *sidecarSettingsToConfirmRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSettingsToConfirmState) *sidecarRead { return &state.read },
		read:   source.read,
		set: func(state *sidecarSettingsToConfirmState, read *sidecarSettingsToConfirmRead) bool {
			state.shown = read
			state.keepChoices()
			return len(state.waiting()) == 0 && len(read.review.NotUsed) == 0
		},
	}
	return self
}

func (self *SidecarSettingsToConfirmViewController) AddListener(listener SidecarSettingsToConfirmListener) Sub {
	return self.listen(listener.SettingsToConfirmChanged)
}

// What waits, in the core's order; none once it can't be shown.
func (self *sidecarSettingsToConfirmState) waiting() []*sidecar.MemberHarnessConfigUnconfirmed {
	if self.shown == nil || self.read.hidden != "" {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(self.shown.review.Unconfirmed), func(entry *sidecar.MemberHarnessConfigUnconfirmed) bool {
		return entry == nil
	})
}

// Names a setting with what is shown of it: a choice holds for nothing else.
func sidecarSettingShownKey(entry *sidecar.MemberHarnessConfigUnconfirmed) string {
	return sidecarDigestOf(entry.Name, string(entry.Value), string(entry.Theirs), string(entry.Reason))
}

// Lets go of the choices for what isn't shown any more.
func (self *sidecarSettingsToConfirmState) keepChoices() {
	kept := map[string]string{}
	for _, entry := range self.waiting() {
		key := sidecarSettingShownKey(entry)
		if choice, isChosen := self.choices[key]; isChosen {
			kept[key] = choice
		}
	}
	self.choices = kept
}

func (self *sidecarSettingsToConfirmState) choiceOf(entry *sidecar.MemberHarnessConfigUnconfirmed) string {
	if choice, isChosen := self.choices[sidecarSettingShownKey(entry)]; isChosen {
		return choice
	}
	if entry.Reason == sidecar.MemberSettingUnclear {
		return SidecarSettingChoiceNone
	}
	return SidecarSettingChoiceKeep
}

func (self *sidecarSettingsToConfirmState) answers() []sidecarSettingToConfirmAnswer {
	answers := []sidecarSettingToConfirmAnswer{}
	for _, entry := range self.waiting() {
		if choice := self.choiceOf(entry); choice != SidecarSettingChoiceNone {
			answers = append(answers, sidecarSettingToConfirmAnswer{shown: entry, isTheirs: choice == SidecarSettingChoiceTheirs})
		}
	}
	return answers
}

// Names what is shown and chosen, "" where nothing waits.
func (self *sidecarSettingsToConfirmState) revision() string {
	parts := []any{}
	for _, entry := range self.waiting() {
		parts = append(parts, sidecarSettingShownKey(entry), self.choiceOf(entry))
	}
	if len(parts) == 0 {
		return ""
	}
	return sidecarDigestOf(parts...)
}

func (self *sidecarSettingsToConfirmState) canConfirm() bool {
	return !self.isSaving && len(self.answers()) != 0
}

// All that is shown. The settings are few, so they cross whole.
func (self *SidecarSettingsToConfirmViewController) GetSnapshot() *SidecarSettingsToConfirmSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSettingsToConfirmSnapshot{
		Version:      version,
		Read:         state.read.snapshot(),
		Settings:     NewSidecarSettingToConfirmRowList(),
		NotUsed:      NewSidecarSettingNotUsedList(),
		Revision:     state.revision(),
		ChosenCount:  len(state.answers()),
		CanConfirm:   state.canConfirm(),
		IsSaving:     state.isSaving,
		FailedReason: state.failedReason,
	}
	if state.shown == nil || state.read.hidden != "" {
		return snapshot
	}
	var device *sidecar.Id
	if passedOver := state.shown.review.PassedOver; len(passedOver) != 0 && passedOver[0] != nil {
		device = &passedOver[0].SidecarId
	}
	for _, entry := range state.waiting() {
		snapshot.Settings.Add(&SidecarSettingToConfirmRow{
			Setting:         newSidecarSettingToConfirm(entry, device, state.shown.deviceNames),
			Choice:          state.choiceOf(entry),
			CanChooseTheirs: entry.Reason == sidecar.MemberSettingUnclear,
		})
		if entry.Ask && strings.HasPrefix(entry.Name, "models.") {
			snapshot.RemoteModelsWait = true
			snapshot.ModelsWait = snapshot.ModelsWait || entry.Name != SidecarSettingModelsEgress
		}
	}
	for _, notUsed := range state.shown.review.NotUsed {
		if notUsed == nil {
			continue
		}
		deviceId := notUsed.SidecarId.String()
		snapshot.NotUsed.Add(&SidecarSettingNotUsed{
			Key:        sidecarSessionLine(notUsed.Name),
			Value:      newSidecarSettingValue(notUsed.Name, notUsed.Value),
			DeviceId:   deviceId,
			DeviceName: state.shown.deviceNames[deviceId],
			TimeMillis: notUsed.TimeMillis,
		})
	}
	return snapshot
}

// Reads them again.
func (self *SidecarSettingsToConfirmViewController) Retry() {
	self.do(func() { self.reviews.ask(true) })
}

// Chooses for the setting named key: a SidecarSettingChoice* value. Nothing is saved.
func (self *SidecarSettingsToConfirmViewController) Choose(key string, choice string) {
	self.do(func() {
		self.change(func(state *sidecarSettingsToConfirmState) {
			if state.isSaving {
				return
			}
			waiting := state.waiting()
			i := slices.IndexFunc(waiting, func(entry *sidecar.MemberHarnessConfigUnconfirmed) bool { return sidecarSessionLine(entry.Name) == key })
			if i < 0 {
				return
			}
			switch choice {
			case SidecarSettingChoiceNone, SidecarSettingChoiceKeep:
			case SidecarSettingChoiceTheirs:
				if waiting[i].Reason != sidecar.MemberSettingUnclear {
					return
				}
			default:
				return
			}
			state.choices = maps.Clone(state.choices)
			state.choices[sidecarSettingShownKey(waiting[i])] = choice
			state.failedReason = ""
		})
	})
}

// Keeps what is shown and chosen as the person's own, by the snapshot's Revision. Any other revision does nothing.
func (self *SidecarSettingsToConfirmViewController) Confirm(revision string) {
	self.do(func() {
		state := self.current()
		if !state.canConfirm() || state.revision() != revision {
			return
		}
		answers := state.answers()
		self.change(func(state *sidecarSettingsToConfirmState) {
			state.isSaving, state.failedReason = true, ""
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.confirm(ctx, answers)
		}, func(_ struct{}, err error) {
			self.change(func(state *sidecarSettingsToConfirmState) {
				state.isSaving, state.failedReason = false, sidecarSettingsToConfirmReason(err)
				if err == nil {
					state.answered(answers)
				}
			})
			// a read that began before the write says what was before it
			self.reviews.drop()
			self.reviews.ask(false)
		})
	})
}

// They wait no more, whatever a read says when.
func (self *sidecarSettingsToConfirmState) answered(answers []sidecarSettingToConfirmAnswer) {
	if self.shown == nil {
		return
	}
	review := *self.shown.review
	review.Unconfirmed = slices.DeleteFunc(slices.Clone(review.Unconfirmed), func(entry *sidecar.MemberHarnessConfigUnconfirmed) bool {
		return slices.ContainsFunc(answers, func(answer sidecarSettingToConfirmAnswer) bool {
			return entry != nil && sidecarSettingShownKey(entry) == sidecarSettingShownKey(answer.shown)
		})
	})
	self.shown = &sidecarSettingsToConfirmRead{review: &review, deviceNames: self.shown.deviceNames}
	self.keepChoices()
	self.read.answer(len(review.Unconfirmed) == 0 && len(review.NotUsed) == 0)
}

func sidecarSettingsToConfirmReason(err error) string {
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return reason
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errSidecarSettingsChanged):
		return SidecarSettingsToConfirmChanged
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case sidecarIsOffline(err):
		return SidecarSettingsToConfirmOffline
	}
	return SidecarSettingsToConfirmFailed
}

// The member's config, in the core of this process or through its daemon.
type sidecarSettingsToConfirmCoreSource struct {
	*sidecarNetworkMember
	host sidecarModelsHost
}

func newSidecarSettingsToConfirmSource(owner *Sidecar, api *Api) sidecarSettingsToConfirmSource {
	return &sidecarSettingsToConfirmCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api), host: newSidecarModelsHost(owner)}
}

// See sidecarSettingsToConfirmSource.
func (self *sidecarSettingsToConfirmCoreSource) read(ctx context.Context) (*sidecarSettingsToConfirmRead, error) {
	review, err := readSidecarSettingsToConfirm(ctx, self.core, self.remote)
	if err != nil {
		return nil, err
	}
	read := &sidecarSettingsToConfirmRead{review: review}
	if len(review.Unconfirmed) != 0 || len(review.NotUsed) != 0 {
		read.deviceNames = self.deviceNames()
	}
	return read, nil
}

// See sidecarSettingsToConfirmSource.
func (self *sidecarSettingsToConfirmCoreSource) confirm(ctx context.Context, answers []sidecarSettingToConfirmAnswer) error {
	review, err := readSidecarSettingsToConfirm(ctx, self.core, self.remote)
	if err != nil {
		return err
	}
	still, isChanged := sidecarSettingAnswersOf(review, answers)
	if isChanged {
		return errSidecarSettingsChanged
	}
	if len(still) == 0 {
		// each was answered elsewhere
		return nil
	}
	if err := writeSidecarSettingAnswers(ctx, self.core, self.remote, self.owner.harnessSaveArgs(), still); err != nil {
		return err
	}
	self.host.changed()
	return nil
}

// See sidecarSettingsToConfirmSource.
func (self *sidecarSettingsToConfirmCoreSource) listen(changed func()) Sub {
	return self.host.listen(changed, func(status *sidecar.InferPullStatus) {})
}
