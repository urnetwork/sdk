//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_settings_to_confirm.go -- the person's settings that wait for them since a device was removed: a setting that
// device may have loosened holds at its stricter value until the person answers (the core's
// models_member_unconfirmed.go). Here is what a screen shows of one, and the one way every screen writes the answer: a
// page of them, and a run that waits for them (sidecar_run_requests_view_controller.go, sidecar_session_thread_tell.go).
//
// An answer is written only over what was shown. One that another device answered meanwhile, or that waits at another
// value now, isn't.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as the core names them (models_member_daemon.go).
const (
	sidecarControlMethodSettingsReview  = "settings.review"
	sidecarControlMethodSettingsConfirm = "settings.confirm"
)

type sidecarControlSettingsParams struct {
	Network string                        `json:"network,omitempty"`
	Answers []sidecar.MemberSettingAnswer `json:"answers,omitempty"`
}

// The settings that can wait (SidecarSettingToConfirm.Key), by their own names. A later version may have others: show
// one that isn't known here by its key. Keep these untyped so gomobile exports them on every app platform.
const (
	// "ask" for every approval, or "auto"
	SidecarSettingApprovals = "approvals"
	// the models that agents may use: the default is every one, and an empty list none
	SidecarSettingModelsAllow = "models.allow"
	// the privacy tiers that are on: the default is every one
	SidecarSettingModelsTiers   = "models.tiers"
	SidecarSettingModelsTeeOnly = "models.tee_only"
	// where work may run
	SidecarSettingModelsResidency = "models.residency"
	// how each provider is reached, by its slug, "default" for the rest
	SidecarSettingModelsEgress     = "models.egress"
	SidecarSettingModelsAnySeller  = "models.any_seller"
	SidecarSettingModelsMcpMail    = "models.mcp_mail"
	SidecarSettingModelsSignInMail = "models.sign_in_mail"
	// the one company web searches may ask
	SidecarSettingModelsSearchEngine = "models.search_engine"
	SidecarSettingCacheLonger        = "harness.cache_longer"
	// default_minutes, proposal_cap_minutes and notify_first_pass
	SidecarSettingDeadlines = "deadline_defaults"
	// the services whose disclosure was accepted, each with the version of its text
	SidecarSettingDisclosures  = "compute.disclosures"
	SidecarSettingIndexerGrant = "compute.indexer_grant"
	// the programs that a model refines
	SidecarSettingPrograms = "programs"
	// the person's own instructions: Value is what is in use, and Theirs only shown
	SidecarSettingInstructions = "instructions"
)

// Why a setting waits (SidecarSettingToConfirm.Reason). One that isn't known here is shown without a sentence.
const (
	// it was set on Device, and holds until it is confirmed
	SidecarSettingWritten = "written"
	// the settings were last saved on Device, so this is back at its strict value, even if it wasn't changed there
	SidecarSettingReset = "reset"
	// not every older version could be read, so a stricter value may be missing
	SidecarSettingUnread = "unread"
	// Device set it differently, and neither value is clearly the stricter one: both are shown, and neither is chosen
	SidecarSettingUnclear = "unclear"
	// the text was written differently on Device
	SidecarSettingOther = "other"
)

// How a value is shown (SidecarSettingValue.Kind).
const (
	// nothing is set, which each setting has its own meaning of
	SidecarSettingValueDefault = "default"
	SidecarSettingValueOn      = "on"
	SidecarSettingValueOff     = "off"
	// Text is one of the setting's own words, such as "ask"
	SidecarSettingValueWord = "word"
	// Text is the person's, whole
	SidecarSettingValueText = "text"
	// Items, none included
	SidecarSettingValueList = "list"
	// Fields, by their names
	SidecarSettingValueFields = "fields"
)

// One field of a value.
type SidecarSettingField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SidecarSettingFieldList struct {
	exportedList[*SidecarSettingField]
}

func NewSidecarSettingFieldList() *SidecarSettingFieldList {
	return &SidecarSettingFieldList{
		exportedList: *newExportedList[*SidecarSettingField](),
	}
}

// What a setting is set to. Immutable.
type SidecarSettingValue struct {
	// a SidecarSettingValue* kind
	Kind   string                   `json:"kind"`
	Text   string                   `json:"text"`
	Items  *StringList              `json:"items"`
	Fields *SidecarSettingFieldList `json:"fields"`
}

// The value of the setting named key, from the member's config.
func newSidecarSettingValue(key string, raw json.RawMessage) *SidecarSettingValue {
	shown := &SidecarSettingValue{Kind: SidecarSettingValueDefault, Items: NewStringList(), Fields: NewSidecarSettingFieldList()}
	var value any
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return shown
	}
	switch value := value.(type) {
	case nil:
	case bool:
		shown.Kind = SidecarSettingValueOff
		if value {
			shown.Kind = SidecarSettingValueOn
		}
	case string:
		shown.Kind, shown.Text = SidecarSettingValueWord, sidecarSessionLine(value)
		if key == SidecarSettingInstructions {
			shown.Kind, shown.Text = SidecarSettingValueText, sidecarShownText(value)
		}
	case []any:
		shown.Kind = SidecarSettingValueList
		for _, item := range value {
			shown.Items.Add(sidecarSettingWordOf(item))
		}
	case map[string]any:
		if mode, isMode := value["mode"].(string); isMode && key == SidecarSettingApprovals {
			shown.Kind, shown.Text = SidecarSettingValueWord, sidecarSessionLine(mode)
			break
		}
		shown.Kind = SidecarSettingValueFields
		for _, name := range slices.Sorted(maps.Keys(value)) {
			shown.Fields.Add(&SidecarSettingField{Name: sidecarSessionLine(name), Value: sidecarSettingWordOf(value[name])})
		}
	default:
		shown.Kind, shown.Text = SidecarSettingValueWord, sidecarSettingWordOf(value)
	}
	return shown
}

// A value inside another, in one line: a text as it is, anything else as JSON.
func sidecarSettingWordOf(value any) string {
	if text, isText := value.(string); isText {
		return sidecarSessionLine(text)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return sidecarSessionLine(string(encoded))
}

// A setting that waits for the person. Immutable.
type SidecarSettingToConfirm struct {
	// a SidecarSetting* name
	Key string `json:"key"`
	// what holds until the person answers
	Value *SidecarSettingValue `json:"value"`
	// what Device set, for SidecarSettingUnclear and SidecarSettingOther. nil for any other
	Theirs *SidecarSettingValue `json:"theirs"`
	// why it waits, a SidecarSettingWritten and its like, with the removed device and when it wrote. The device is ""
	// where none is known, and its name "" where that can't be read
	Reason     string `json:"reason"`
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	TimeMillis int64  `json:"time_millis"`
	// what the setting limits waits for the answer
	Waits bool `json:"waits"`
}

type SidecarSettingToConfirmList struct {
	exportedList[*SidecarSettingToConfirm]
}

func NewSidecarSettingToConfirmList() *SidecarSettingToConfirmList {
	return &SidecarSettingToConfirmList{
		exportedList: *newExportedList[*SidecarSettingToConfirm](),
	}
}

// entry as a screen shows it. device is the removed one where the entry names none, nil for one not known.
func newSidecarSettingToConfirm(entry *sidecar.MemberHarnessConfigUnconfirmed, device *sidecar.Id, deviceNames map[string]string) *SidecarSettingToConfirm {
	shown := &SidecarSettingToConfirm{
		Key:        sidecarSessionLine(entry.Name),
		Value:      newSidecarSettingValue(entry.Name, entry.Value),
		Reason:     string(entry.Reason),
		TimeMillis: entry.TimeMillis,
		Waits:      entry.Ask,
	}
	if entry.Reason == sidecar.MemberSettingUnclear || entry.Reason == sidecar.MemberSettingOther {
		shown.Theirs = newSidecarSettingValue(entry.Name, entry.Theirs)
	}
	if device = cmp.Or(entry.SidecarId, device); device != nil {
		shown.DeviceId = device.String()
		shown.DeviceName = deviceNames[shown.DeviceId]
	}
	return shown
}

// The person's answer about one setting that they were shown.
type sidecarSettingToConfirmAnswer struct {
	shown *sidecar.MemberHarnessConfigUnconfirmed
	// what they chose is the removed device's value, of one that is unclear
	isTheirs bool
}

// What waits is not what was shown any more: nothing was written.
var errSidecarSettingsChanged = errors.New("the settings to confirm changed since they were shown")

// What waits now, from the core in this process or through its daemon.
func readSidecarSettingsToConfirm(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend) (*sidecar.MemberSettingsReview, error) {
	switch {
	case remote != nil:
		return sidecarDaemonCall[sidecar.MemberSettingsReview](ctx, remote, sidecarControlMethodSettingsReview, false, func(network string) any {
			return &sidecarControlSettingsParams{Network: network}
		})
	case core != nil:
		return core.MemberSettingsReview(ctx)
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// The answers that review still waits for as they were shown, for the core to write, and whether another was changed
// meanwhile. One that waits no more was answered elsewhere.
func sidecarSettingAnswersOf(review *sidecar.MemberSettingsReview, answers []sidecarSettingToConfirmAnswer) (still []sidecar.MemberSettingAnswer, isChanged bool) {
	still = []sidecar.MemberSettingAnswer{}
	for _, answer := range answers {
		i := slices.IndexFunc(review.Unconfirmed, func(entry *sidecar.MemberHarnessConfigUnconfirmed) bool {
			return entry != nil && entry.Name == answer.shown.Name
		})
		if i < 0 {
			continue
		}
		waiting := review.Unconfirmed[i]
		if !sidecarSettingSame(waiting.Value, answer.shown.Value) || answer.isTheirs && !sidecarSettingSame(waiting.Theirs, answer.shown.Theirs) {
			isChanged = true
			continue
		}
		value := waiting.Value
		if answer.isTheirs {
			value = waiting.Theirs
		}
		still = append(still, sidecar.MemberSettingAnswer{Name: waiting.Name, Value: value})
	}
	return still, isChanged
}

// Whether two values say the same. One that went through an event or a daemon is written otherwise.
func sidecarSettingSame(a json.RawMessage, b json.RawMessage) bool {
	read := func(raw json.RawMessage) (value any, ok bool) {
		if len(raw) == 0 {
			return nil, true
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		err := decoder.Decode(&value)
		return value, err == nil
	}
	valueA, okA := read(a)
	valueB, okB := read(b)
	return okA && okB && reflect.DeepEqual(valueA, valueB)
}

// Writes the answers as the person's own settings, in one write. In a browser the core asks for its key right before.
func writeSidecarSettingAnswers(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend, args *sidecar.MemberHarnessConfigUpdateArgs, answers []sidecar.MemberSettingAnswer) error {
	var err error
	switch {
	case remote != nil:
		_, err = sidecarDaemonCall[sidecar.MemberSettingsReview](ctx, remote, sidecarControlMethodSettingsConfirm, true, func(network string) any {
			return &sidecarControlSettingsParams{Network: network, Answers: answers}
		})
	case core != nil:
		_, err = core.ConfirmMemberSettings(ctx, args, answers)
	default:
		err = &sidecarReadError{state: SidecarReadUnavailable}
	}
	if errors.Is(err, sidecar.ErrMemberSettingAnswer) || errors.Is(err, sidecar.ErrHarnessConfigConflict) {
		return errors.Join(errSidecarSettingsChanged, err)
	}
	return err
}

// Keeps the settings that a run waits for as the person was shown them, before the run is told so. One that changed
// meanwhile isn't: the run asks again, with what it is now.
func (self *Sidecar) confirmRunSettings(ctx context.Context, shown []*sidecar.MemberHarnessConfigUnconfirmed) error {
	core, remote := self.viewBackends()
	review, err := readSidecarSettingsToConfirm(ctx, core, remote)
	if err != nil {
		return err
	}
	answers := []sidecarSettingToConfirmAnswer{}
	for _, entry := range shown {
		if entry != nil {
			answers = append(answers, sidecarSettingToConfirmAnswer{shown: entry})
		}
	}
	still, _ := sidecarSettingAnswersOf(review, answers)
	if len(still) == 0 {
		return nil
	}
	if err := writeSidecarSettingAnswers(ctx, core, remote, self.harnessSaveArgs(), still); err != nil && !errors.Is(err, errSidecarSettingsChanged) {
		return err
	}
	return nil
}
