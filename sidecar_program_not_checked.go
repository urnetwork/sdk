//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_not_checked.go -- a program whose newest text a device wrote that was removed since, and what else such
// a device turned off (DESIGN-UI T13, T14; the core's program_list.go, ProgramStateOffUnchecked). The page says it of
// each by itself:
//
//   - The program: it doesn't run, on any device, until the person keeps one of its texts as their own. The newest is
//     offered first, and the last that was checked beside it. One that was not checked is kept without its trust, so the
//     page asks for that next, with every word of it, before anything runs.
//   - Its schedule: approving it again turns it on.
//   - A link: only a new share opens it again, at another address.
//
// Nothing here is decided by time or by itself: a text that nobody keeps stays as it is.

import (
	"context"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The person keeps a text of the program (SidecarProgramSnapshot.Making and Failed), with its Version as the key.
const SidecarProgramActKeep = "keep"

// An agent on a personal plan and its model, which keeping the text chooses again. Immutable.
type SidecarProgramTextPlan struct {
	// untrusted, both
	Agent string `json:"agent"`
	Model string `json:"model"`
}

type SidecarProgramTextPlanList struct {
	exportedList[*SidecarProgramTextPlan]
}

func NewSidecarProgramTextPlanList() *SidecarProgramTextPlanList {
	return &SidecarProgramTextPlanList{exportedList: *newExportedList[*SidecarProgramTextPlan]()}
}

// One text that the person can keep. Immutable.
type SidecarProgramText struct {
	// for KeepText
	Version string `json:"version"`
	// the device that saved it, its name "" where none is known, and when
	DeviceId      string `json:"device_id"`
	DeviceName    string `json:"device_name"`
	SavedAtMillis int64  `json:"saved_at_millis"`
	// the one that the removed device wrote: kept, it has to be trusted again before it runs
	NotChecked bool `json:"not_checked"`
	// untrusted, both
	Name        string `json:"name"`
	Description string `json:"description"`
	// the agents whose personal plan is chosen again with it: named in the question before KeepText. Empty for none
	Plans *SidecarProgramTextPlanList `json:"plans"`
}

type SidecarProgramTextList struct {
	exportedList[*SidecarProgramText]
}

func NewSidecarProgramTextList() *SidecarProgramTextList {
	return &SidecarProgramTextList{exportedList: *newExportedList[*SidecarProgramText]()}
}

// Why the program doesn't run, and what it can go on with. Immutable.
type SidecarProgramNotChecked struct {
	// the removed device, its name "" where none is known
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// what KeepText can keep, the newest first, one or two. Empty where the person can't choose here: on a device tagged
	// for others, and of a skill's import
	Texts *SidecarProgramTextList `json:"texts"`
}

// The device that turned something of the program off and was removed since, "" where nothing did, or something else.
func sidecarProgramOffDevice(object sidecarJsonObject) string {
	if state, _ := object.text("state"); state != sidecar.ProgramStateOffUnchecked {
		return ""
	}
	return object.plainText("unchecked_device")
}

// What the page says of a newest text that nobody checked, nil for a program whose text was.
func newSidecarProgramNotChecked(object sidecarJsonObject, actions *StringList) *SidecarProgramNotChecked {
	program := object.object("program")
	if state, _ := program.text("state"); state != sidecar.ProgramStateOffUnchecked {
		return nil
	}
	notChecked := &SidecarProgramNotChecked{DeviceId: sidecarProgramOffDevice(program), Texts: NewSidecarProgramTextList()}
	if !actions.Contains(SidecarProgramActKeep) {
		return notChecked
	}
	for _, one := range object.objects("keep") {
		text := &SidecarProgramText{
			NotChecked: one.flag("unchecked"), Name: one.shownText("name"), Description: one.shownText("description"), Plans: NewSidecarProgramTextPlanList(),
		}
		text.Version, _ = one.id("version")
		text.DeviceId, _ = one.id("sidecar_id")
		text.SavedAtMillis, _ = one.millis("saved")
		fits := text.Version != "" && text.Name != ""
		for _, agent := range one.objects("plans") {
			plan := &SidecarProgramTextPlan{Agent: agent.plainText("agent"), Model: agent.plainText("model")}
			// what the person can't be shown as it is, they can't choose
			fits = fits && plan.Agent != "" && plan.Model != ""
			text.Plans.Add(plan)
		}
		if fits {
			notChecked.Texts.Add(text)
		}
	}
	return notChecked
}

// The text with version among those shown, nil for none.
func (self *SidecarProgramNotChecked) text(version string) *SidecarProgramText {
	if self == nil {
		return nil
	}
	for _, text := range self.Texts.getAll() {
		if text.Version == version {
			return text
		}
	}
	return nil
}

// The models that keeping the text chooses again, by agent, nil for none.
func (self *SidecarProgramText) planModels() map[string]string {
	models := map[string]string(nil)
	for _, plan := range self.Plans.getAll() {
		if models == nil {
			models = map[string]string{}
		}
		models[plan.Agent] = plan.Model
	}
	return models
}

// Whether the page names a device by its id alone, so its name is asked for.
func (self *SidecarProgramPage) namesDevices() bool {
	return self.NotChecked != nil || self.Times != nil && self.Times.OffDeviceId != "" ||
		slices.ContainsFunc(self.Links.getAll(), func(link *SidecarProgramLink) bool { return link.OffDeviceId != "" })
}

// Gives each device that the page names its name, before the page is shown.
func (self *SidecarProgramPage) setDeviceNames(names map[string]string) {
	if self.NotChecked != nil {
		self.NotChecked.DeviceName = names[self.NotChecked.DeviceId]
		for _, text := range self.NotChecked.Texts.getAll() {
			text.DeviceName = names[text.DeviceId]
		}
	}
	if self.Times != nil {
		self.Times.OffDeviceName = names[self.Times.OffDeviceId]
	}
	for _, link := range self.Links.getAll() {
		link.OffDeviceName = names[link.OffDeviceId]
	}
}

// Keeps the text shown with that Version as the person's own: what the program runs from now on, on every device. The app
// asks first, with the text's device, time and Plans. One of NotChecked is trusted by ReviewTrust after it, and a schedule
// stays off until it is approved again.
func (self *SidecarProgramViewController) KeepText(version string) {
	self.do(func() {
		if !self.canAct() {
			return
		}
		if text := self.page.NotChecked.text(version); text != nil {
			models := text.planModels()
			self.send(SidecarProgramActKeep, version, func(ctx context.Context) error { return self.source.keep(ctx, version, models) }, func() {})
		}
	})
}
