//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_personal_plans_snapshot.go -- what the page of the person's own plans
// draws.

import (
	"strings"
)

// An app that may use a plan, on one of the person's computers.
type SidecarPersonalPlanAppRow struct {
	Key string `json:"key"`
	// "" for a computer this device can't name: "another of your computers".
	DeviceName string `json:"device_name"`
	// This computer. Its switch is here (SetAllowed), another's is only shown.
	Here    bool   `json:"here"`
	Harness string `json:"harness"`
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
}

type SidecarPersonalPlanAppRowList struct {
	exportedList[*SidecarPersonalPlanAppRow]
}

func NewSidecarPersonalPlanAppRowList() *SidecarPersonalPlanAppRowList {
	return &SidecarPersonalPlanAppRowList{exportedList: *newExportedList[*SidecarPersonalPlanAppRow]()}
}

// A limit of a Google AI plan: a group of models, over a window.
type SidecarPlanLimitRow struct {
	Group  string `json:"group"`
	Window string `json:"window"`
	// The share left, in basis points, rounded down.
	LeftBasisPoints int64 `json:"left_basis_points"`
	ResetMillis     int64 `json:"reset_millis"`
}

type SidecarPlanLimitRowList struct {
	exportedList[*SidecarPlanLimitRow]
}

func NewSidecarPlanLimitRowList() *SidecarPlanLimitRowList {
	return &SidecarPlanLimitRowList{exportedList: *newExportedList[*SidecarPlanLimitRow]()}
}

// A machine that Antigravity can run on.
type SidecarPlanMachineRow struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// This computer: its sign-in opens Google's page in its own browser.
	Local   bool `json:"local"`
	Enclave bool `json:"enclave"`
	// SidecarPlanMachine*. Rows of one state stand together, to group by.
	State   string `json:"state"`
	Version string `json:"version"`
	Account string `json:"account"`
	Plan    string `json:"plan"`

	// What AskMachine takes for it.
	CanSignIn     bool `json:"can_sign_in"`
	CanSetUp      bool `json:"can_set_up"`
	CanDisconnect bool `json:"can_disconnect"`
	CanSetSandbox bool `json:"can_set_sandbox"`
	Sandbox       bool `json:"sandbox"`

	// What it said it offers, and when, 0 for nothing yet.
	UpdatedMillis int64                    `json:"updated_millis"`
	Models        *StringList              `json:"models"`
	Limits        *SidecarPlanLimitRowList `json:"limits"`
	// The person turned Google's paid credits on.
	Credits   bool `json:"credits"`
	Workspace bool `json:"workspace"`
}

type SidecarPlanMachineRowList struct {
	exportedList[*SidecarPlanMachineRow]
}

func NewSidecarPlanMachineRowList() *SidecarPlanMachineRowList {
	return &SidecarPlanMachineRowList{exportedList: *newExportedList[*SidecarPlanMachineRow]()}
}

// A plan, connected or not.
type SidecarPersonalPlanRow struct {
	// SidecarPersonalPlanChatGpt, SidecarPersonalPlanGrok or
	// SidecarPersonalPlanGoogle
	Key  string `json:"key"`
	Name string `json:"name"`
	// The company whose page signs the person in.
	Company string `json:"company"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// SidecarPersonalPlan*
	State string `json:"state"`
	// "" when the company gave no name.
	Account string `json:"account"`
	// When a limit that is reached resets, 0 when the company gave no time.
	ResetMillis int64 `json:"reset_millis"`
	WaitAtLimit bool  `json:"wait_at_limit"`

	CanConnect    bool `json:"can_connect"`
	CanReplace    bool `json:"can_replace"`
	CanDisconnect bool `json:"can_disconnect"`
	// Why it can't be connected or replaced here though it stands to be, a
	// SidecarPersonalPlanError* value: say it beside the button.
	ConnectError string `json:"connect_error"`

	// The other apps on the person's computers, off at first, for a login that
	// works. AppsWarn when one is on: say what the company may do.
	Apps     *SidecarPersonalPlanAppRowList `json:"apps"`
	AppsWarn bool                           `json:"apps_warn"`
	// Google AI's connected machines, as they last said it.
	Machines *SidecarPlanMachineRowList `json:"machines"`
}

type SidecarPersonalPlanRowList struct {
	exportedList[*SidecarPersonalPlanRow]
}

func NewSidecarPersonalPlanRowList() *SidecarPersonalPlanRowList {
	return &SidecarPersonalPlanRowList{exportedList: *newExportedList[*SidecarPersonalPlanRow]()}
}

// The step that is open.
type SidecarPersonalPlanStep struct {
	// Names all that is shown here, for Proceed. "" while it only waits.
	Revision string `json:"revision"`
	// SidecarPersonalPlanStep*
	Kind string `json:"kind"`
	// SidecarPersonalPlan* or SidecarPlanMachine* acts
	Act         string `json:"act"`
	Plan        string `json:"plan"`
	PlanName    string `json:"plan_name"`
	Company     string `json:"company"`
	MachineName string `json:"machine_name"`
	// What is shown is not what it was: say so.
	Changed bool `json:"changed"`

	// A notice's words, or the disclosure's summary with its lines. Show them
	// whole.
	Text         string      `json:"text"`
	ExposedLines *StringList `json:"exposed_lines"`
	PrivateLines *StringList `json:"private_lines"`

	Code         string `json:"code"`
	Address      string `json:"address"`
	ExpireMillis int64  `json:"expire_millis"`
	Account      string `json:"account"`
	NewAccount   string `json:"new_account"`
	// A SidecarSignInPage* value, of a step of the kind browser on a desktop: OpenPageAgain opens the page once more.
	SignInPageId string `json:"sign_in_page_id"`
}

// What the page draws.
type SidecarPersonalPlansSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// ChatGPT, Grok and Google AI, in this order.
	Plans *SidecarPersonalPlanRowList `json:"plans"`

	// The page of the machines, with those of the query. MoreMachines when
	// LoadMoreMachines shows more.
	MachinesOpen bool                       `json:"machines_open"`
	MachinesRead *SidecarReadState          `json:"machines_read"`
	Machines     *SidecarPlanMachineRowList `json:"machines"`
	MachineCount int                        `json:"machine_count"`
	MoreMachines bool                       `json:"more_machines"`

	// nil for none
	Step *SidecarPersonalPlanStep `json:"step"`

	// The last act that was not done, and why, "" for none.
	ErrorAct     string `json:"error_act"`
	ErrorPlan    string `json:"error_plan"`
	ErrorMachine string `json:"error_machine"`
	ErrorId      string `json:"error_id"`
}

// The page as it is now, never nil.
func (self *SidecarPersonalPlansViewController) GetSnapshot() *SidecarPersonalPlansSnapshot {
	return self.GetSnapshotSince(0)
}

// The page as it is now, whole: it holds no long list or text.
func (self *SidecarPersonalPlansViewController) GetSnapshotSince(heldVersion int64) *SidecarPersonalPlansSnapshot {
	now, version, _ := self.since(heldVersion)
	return now.snapshot(version)
}

// The plan's name and its company, which are the same in every language.
func sidecarPersonalPlanNames(plan string) (name string, company string) {
	switch plan {
	case SidecarPersonalPlanChatGpt:
		return "ChatGPT", "OpenAI"
	case SidecarPersonalPlanGrok:
		return "Grok", "xAI"
	case SidecarPersonalPlanGoogle:
		return "Google AI", "Google"
	}
	return plan, plan
}

func (self *sidecarPersonalPlansState) snapshot(version int64) *SidecarPersonalPlansSnapshot {
	snapshot := &SidecarPersonalPlansSnapshot{
		Version: version, Read: self.read.snapshot(), Plans: NewSidecarPersonalPlanRowList(),
		MachinesOpen: self.machinesOpen, MachinesRead: self.machinesRead.snapshot(), Machines: NewSidecarPlanMachineRowList(),
		ErrorAct: self.errorAct, ErrorPlan: self.errorPlan, ErrorMachine: self.errorMachine, ErrorId: self.errorId,
	}
	if self.plans == nil || self.read.hidden != "" {
		return snapshot
	}
	for _, login := range self.plans.logins {
		snapshot.Plans.Add(login.row())
	}
	offers := map[string]*sidecarPlanOffer{}
	if google := self.plans.google; google != nil {
		row := google.row()
		for _, offer := range self.plans.offers {
			offers[offer.machineId] = offer
			machine := &sidecarPlanMachine{
				machineId: offer.machineId, name: offer.machineName, enclave: offer.enclave, incarnation: offer.incarnation,
				state: SidecarPlanMachineSignedIn, version: offer.version, account: offer.account, plan: offer.plan, sandbox: offer.sandbox,
			}
			row.Machines.Add(machine.row(offer))
		}
		snapshot.Plans.Add(row)
		// nothing of a machine is shown before the disclosure was
		if google.disclosure != nil && google.disclosure.accepted && self.machinesRead.hidden == "" {
			words := strings.Fields(strings.ToLower(self.machineQuery))
			for _, machine := range self.machines {
				if !machine.matches(words) {
					continue
				}
				snapshot.MachineCount += 1
				if snapshot.MachineCount <= self.machinesShown {
					snapshot.Machines.Add(machine.row(offers[machine.machineId]))
				}
			}
			snapshot.MoreMachines = self.machinesShown < snapshot.MachineCount
		}
	}
	snapshot.Step = self.stepSnapshot()
	return snapshot
}

func (self *sidecarPlanMachine) matches(words []string) bool {
	said := strings.ToLower(self.name + "\n" + self.account + "\n" + self.version)
	for _, word := range words {
		if !strings.Contains(said, word) {
			return false
		}
	}
	return true
}

func (self *sidecarPersonalPlan) row() *SidecarPersonalPlanRow {
	row := &SidecarPersonalPlanRow{
		Key: self.plan, TierId: self.tierId, State: self.state, Account: self.account, ResetMillis: self.resetMillis, WaitAtLimit: self.waitAtLimit,
		CanConnect:    self.takes(SidecarPersonalPlanConnect),
		CanReplace:    self.takes(SidecarPersonalPlanReplace),
		CanDisconnect: self.takes(SidecarPersonalPlanDisconnect),
		Apps:          NewSidecarPersonalPlanAppRowList(), Machines: NewSidecarPlanMachineRowList(),
	}
	row.Name, row.Company = sidecarPersonalPlanNames(self.plan)
	if self.state != SidecarPersonalPlanOff {
		row.ConnectError = self.connectError
	}
	if self.state == SidecarPersonalPlanActive || self.state == SidecarPersonalPlanLimited {
		for _, allowed := range self.allowed {
			row.Apps.Add(&SidecarPersonalPlanAppRow{
				Key: allowed.deviceId + "/" + allowed.harness, DeviceName: allowed.deviceName, Here: allowed.here, Harness: allowed.harness,
				Name: allowed.name, Allowed: allowed.allowed,
			})
			row.AppsWarn = row.AppsWarn || allowed.allowed
		}
	}
	return row
}

func (self *sidecarPlanMachine) row(offer *sidecarPlanOffer) *SidecarPlanMachineRow {
	row := &SidecarPlanMachineRow{
		Key: self.machineId, Name: self.name, Local: self.local, Enclave: self.enclave, State: self.state, Version: self.version,
		Account: self.account, Plan: self.plan, Sandbox: self.sandbox,
		CanSignIn: self.takes(SidecarPlanMachineSignIn), CanSetUp: self.takes(SidecarPlanMachineSetup),
		CanDisconnect: self.takes(SidecarPlanMachineDisconnect), CanSetSandbox: self.state == SidecarPlanMachineSignedIn,
		Models: NewStringList(), Limits: NewSidecarPlanLimitRowList(),
	}
	if offer == nil || !offer.of(self) {
		return row
	}
	row.UpdatedMillis, row.Credits, row.Workspace = offer.updatedMillis, offer.credits, offer.workspace
	if row.Plan == "" {
		row.Plan = offer.plan
	}
	row.Models.addAll(offer.models...)
	for _, limit := range offer.limits {
		row.Limits.Add(&SidecarPlanLimitRow{
			Group: limit.group, Window: limit.window, LeftBasisPoints: limit.leftBasisPoints, ResetMillis: limit.resetMillis,
		})
	}
	return row
}

func (self *sidecarPersonalPlansState) stepSnapshot() *SidecarPersonalPlanStep {
	step := self.step
	if step == nil {
		return nil
	}
	shown := &SidecarPersonalPlanStep{
		Revision: self.stepRevision(), Kind: step.kind, Act: step.act, Plan: step.plan, MachineName: step.machine, Changed: step.changed,
		ExposedLines: NewStringList(), PrivateLines: NewStringList(), Code: step.code, Address: step.address, ExpireMillis: step.expireMillis,
		Account: step.account, NewAccount: step.newAccount, SignInPageId: step.signInPageId,
	}
	shown.PlanName, shown.Company = sidecarPersonalPlanNames(step.plan)
	plan := self.plan(step.plan)
	if plan == nil {
		return shown
	}
	switch step.kind {
	case SidecarPersonalPlanStepNotice:
		shown.Text = plan.notice
		if step.act == SidecarPersonalPlanAllow {
			shown.Text = ""
			if allowed := plan.allowedHere(step.harness); allowed != nil {
				shown.Text = allowed.warning
			}
		}
	case SidecarPersonalPlanStepDisclosure:
		if plan.disclosure == nil {
			return shown
		}
		shown.Text = plan.disclosure.summary
		shown.ExposedLines.addAll(plan.disclosure.exposed...)
		shown.PrivateLines.addAll(plan.disclosure.private...)
	}
	return shown
}
