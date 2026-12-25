//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_tuning_snapshot.go -- what the tuning's page shows (the core's
// DESIGN-THIRD-PASS.md, 55.9), as the app draws it: the models by what pays for
// their calls, and beside each how its tuning stands.

import (
	"strings"

	"github.com/urnetwork/sidecar/tuning"
)

// Where a model stands on the page (SidecarTuningRow.GroupId). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// a tuning runs, or is paused and can go on
	SidecarTuningGroupActive = "active"
	// what pays, as SidecarTuningPays*: a plan, of which each has a group of its
	// own, the person's own keys, the balance, or nothing on this device
	SidecarTuningGroupPlan     = "plan"
	SidecarTuningGroupKey      = "key"
	SidecarTuningGroupBalance  = "balance"
	SidecarTuningGroupComputer = "computer"
	// the person's settings, where no tuning runs
	SidecarTuningGroupYours = "yours"
	// it can't be tuned: WhyNotId
	SidecarTuningGroupCannot = "cannot"
)

// Why a model can't be tuned (SidecarTuningRow.WhyNotId).
const (
	SidecarTuningCanBeTuned = ""
	// it runs in its own program, which the settings don't reach: a model of a
	// harness, or of a Google AI plan
	SidecarTuningWhyNotProgram = "program"
	SidecarTuningWhyNotTools   = "tools"
	// each call costs, and nobody knows how much. Of a person's own key they can
	// enter it, on the key's page
	SidecarTuningWhyNotPrice = "price"
	// it can't run now, for the reason in WhyNot
	SidecarTuningWhyNotUnavailable = "unavailable"
	// it isn't in the list of models any more. Its tuning is still here
	SidecarTuningWhyNotGone = "gone"
)

// One model. Immutable.
type SidecarTuningRow struct {
	// the model's name, for OpenModelTuningViewController
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the group it stands in, as in Groups
	GroupKey string `json:"group_key"`
	GroupId  string `json:"group_id"`
	Name     string `json:"name"`
	// "" where Name says the same
	FullName     string `json:"full_name"`
	ProviderName string `json:"provider_name"`
	// as SidecarModelTuningSnapshot's
	State       string `json:"state"`
	Pays        string `json:"pays"`
	PlanName    string `json:"plan_name"`
	PauseId     string `json:"pause_id"`
	UntilMillis int64  `json:"until_millis"`
	// of a tuning that runs or is paused: the runs done, and about how many
	// there will be
	Runs      int `json:"runs"`
	LikelyAll int `json:"likely_all"`
	// a SidecarTuningWhyNot* value, and the catalog's own words, "" for none
	WhyNotId string `json:"why_not_id"`
	WhyNot   string `json:"why_not"`
	// the day of the person's own settings in use, "" for the release's
	InUseDay string `json:"in_use_day"`
	// a SidecarTuningStale* value: they don't count now
	StaleId string `json:"stale_id"`
}

func (self *SidecarTuningRow) rowKey() string {
	return self.Key
}

func (self *SidecarTuningRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarTuningRowList struct {
	exportedList[*SidecarTuningRow]
}

func NewSidecarTuningRowList() *SidecarTuningRowList {
	return &SidecarTuningRowList{exportedList: *newExportedList[*SidecarTuningRow]()}
}

// Models that stand together, in the order of the rows.
type SidecarTuningGroup struct {
	Key string `json:"key"`
	// a SidecarTuningGroup* value, and the plan's name for a plan
	GroupId  string `json:"group_id"`
	PlanName string `json:"plan_name"`
	// of all its models, those beyond the window too
	Count int `json:"count"`
}

type SidecarTuningGroupList struct {
	exportedList[*SidecarTuningGroup]
}

func NewSidecarTuningGroupList() *SidecarTuningGroupList {
	return &SidecarTuningGroupList{exportedList: *newExportedList[*SidecarTuningGroup]()}
}

// Another computer of the person, whose tunings the page can show. Immutable.
type SidecarTuningDevice struct {
	// for SetDevice and OpenModelTuningViewControllerOn
	Key string `json:"key"`
	// "" for one without a name
	Name string `json:"name"`
	// a SidecarHarness* status, and a SidecarHarnessDeniedBy* value, as on the
	// harnesses screen
	Status   string `json:"status"`
	DeniedBy string `json:"denied_by"`
}

type SidecarTuningDeviceList struct {
	exportedList[*SidecarTuningDevice]
}

func NewSidecarTuningDeviceList() *SidecarTuningDeviceList {
	return &SidecarTuningDeviceList{exportedList: *newExportedList[*SidecarTuningDevice]()}
}

// What the tuning's page shows. Immutable.
type SidecarTuningSnapshot struct {
	Version int64 `json:"version"`
	// empty where there is no model, or, where no tuning runs, none with the
	// person's settings
	Read *SidecarReadState `json:"read"`
	// a tuning runs where the page looks: in this app, in this computer's ur, or on
	// the computer that was chosen. Else the page says where one runs, offers
	// Devices, and lists the settings in use alone
	RunsHere bool `json:"runs_here"`
	// the person's other computers, by their names, and why none of them can be
	// opened from here, as on the harnesses screen, "" for no such reason
	Devices         *SidecarTuningDeviceList `json:"devices"`
	DevicesDeniedBy string                   `json:"devices_denied_by"`
	// the one that SetDevice chose, both "" for this device. Unreachable says that
	// it doesn't answer now, and the page shows what it said last
	DeviceKey   string                  `json:"device_key"`
	DeviceName  string                  `json:"device_name"`
	Unreachable bool                    `json:"unreachable"`
	Query       string                  `json:"query"`
	Groups      *SidecarTuningGroupList `json:"groups"`
	List        *SidecarListWindow      `json:"list"`
	Rows        *SidecarTuningRowList   `json:"rows"`
	// the search found nothing among the models there are
	NoMatch bool `json:"no_match"`
}

func (self *SidecarTuningViewController) GetSnapshot() *SidecarTuningSnapshot {
	return self.GetSnapshotSince(0)
}

// What the page shows now, its rows as what changed since the version the app
// holds, 0 for none.
func (self *SidecarTuningViewController) GetSnapshotSince(heldVersion int64) *SidecarTuningSnapshot {
	now, version, held := self.since(heldVersion)
	return now.snapshot(version, held)
}

func (self *sidecarTuningState) snapshot(version int64, held *sidecarTuningState) *SidecarTuningSnapshot {
	snapshot := &SidecarTuningSnapshot{
		Version: version, Read: self.read.snapshot(), RunsHere: self.here, Query: self.query,
		Groups: NewSidecarTuningGroupList(), Rows: NewSidecarTuningRowList(),
		Devices: NewSidecarTuningDeviceList(), DevicesDeniedBy: self.devicesDeniedBy, DeviceKey: self.deviceKey, Unreachable: self.unreachable,
	}
	snapshot.Devices.addAll(self.devices...)
	for _, device := range self.devices {
		if device.Key == self.deviceKey {
			snapshot.DeviceName = device.Name
		}
	}
	var heldWindow *sidecarWindow[SidecarTuningRow]
	if held != nil {
		heldWindow = &held.window
	}
	window := &self.window
	if self.read.hidden != "" {
		window = &sidecarWindow[SidecarTuningRow]{}
	} else {
		snapshot.Groups.addAll(self.groups...)
		snapshot.NoMatch = self.query != "" && self.modelCount != 0 && window.empty()
	}
	snapshot.List = sidecarListWindowOf(window, heldWindow, snapshot.Rows.Add)
	return snapshot
}

// Whether a tuning runs, or waits for the person or its plan.
func sidecarTuningActive(shown *tuning.View) bool {
	return shown != nil && (shown.State == tuning.StateRunning || shown.State == tuning.StatePaused)
}

// The group a model stands in, and the plan it is for.
func sidecarTuningGroupOf(here bool, model *tuning.ModelView, shown *tuning.View) (id string, planName string) {
	switch {
	case !here:
		return SidecarTuningGroupYours, ""
	case sidecarTuningActive(shown):
		return SidecarTuningGroupActive, ""
	case model.Why != "" && !(model.Pays == SidecarTuningPaysKey && model.WhyId == tuning.WhyPrice):
		return SidecarTuningGroupCannot, ""
	case model.Pays == SidecarTuningPaysPlan:
		return SidecarTuningGroupPlan, sidecarShownText(model.Plan)
	}
	// the other payers are groups of their own names
	return model.Pays, ""
}

// The groups' places, from the first: what the person waits for, then what costs
// them nothing more, then what does.
var sidecarTuningGroupPlaces = map[string]int{
	SidecarTuningGroupActive: 0, SidecarTuningGroupYours: 1, SidecarTuningGroupPlan: 2, SidecarTuningGroupKey: 3,
	SidecarTuningGroupBalance: 4, SidecarTuningGroupComputer: 5, SidecarTuningGroupCannot: 7,
}

// The row of a model as it is now, without its version.
func sidecarTuningRowOf(here bool, model *tuning.ModelView, shown *tuning.View) *SidecarTuningRow {
	id, planName := sidecarTuningGroupOf(here, model, shown)
	row := &SidecarTuningRow{
		Key: model.Model, GroupKey: id, GroupId: id, FullName: sidecarShownText(model.Model),
		Name: sidecarModelNameOf(model.Provider, sidecarShownText(model.Model)), ProviderName: sidecarShownText(sidecarModelProviderName(model.Provider)),
		State: sidecarTuningStateOf(here, model, shown), Pays: model.Pays, PlanName: sidecarShownText(model.Plan),
		WhyNotId: sidecarTuningWhyNotOf(model), WhyNot: sidecarShownText(model.Why),
	}
	if planName != "" {
		row.GroupKey = id + ":" + planName
	}
	if row.FullName == row.Name {
		row.FullName = ""
	}
	if tuned := model.Tuned; tuned != nil && tuned.HarnessTunedRow != nil {
		row.InUseDay, row.StaleId = sidecarShownText(tuned.MeasuredOn), string(tuned.Stale)
	}
	if sidecarTuningActive(shown) {
		row.Runs, row.LikelyAll = shown.Runs, shown.Runs
		if shown.Left != nil {
			row.LikelyAll += shown.Left.LikelyRuns
		}
		if shown.State == tuning.StatePaused {
			row.PauseId, row.UntilMillis = string(shown.Pause), shown.UntilMs
		}
	}
	return row
}

// Whether a model's names, its provider or its plan hold every word of a search.
func sidecarTuningMatches(model *tuning.ModelView, words []string) bool {
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(strings.Join([]string{model.Model, sidecarModelNameOf(model.Provider, model.Model), sidecarModelProviderName(model.Provider), model.Plan}, "\n"))
	for _, word := range words {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}
