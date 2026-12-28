//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_personal_plans_snapshot.go -- what the page of the person's own plans
// draws.

import (
	"github.com/urnetwork/sidecar"
)

// Another app of this computer that may use a plan.
type SidecarPersonalPlanAppRow struct {
	Key     string `json:"key"`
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

// A plan, connected on this device or not.
type SidecarPersonalPlanRow struct {
	// SidecarPersonalPlanChatGpt or SidecarPersonalPlanGrok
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
	// The account that was connected here last, while none is: "Continue as".
	KnownAccount string `json:"known_account"`
	// When a limit that is reached resets, 0 when the company gave no time.
	ResetMillis int64 `json:"reset_millis"`
	// When Sidecar asks the company again by itself, 0 for no limit.
	RetryMillis int64 `json:"retry_millis"`
	// Work waits for a limit to pass, without asking the person.
	WaitAtLimit bool `json:"wait_at_limit"`
	// Work that starts without the person may use the plan.
	Background bool `json:"background"`
	// The company's page of what the plan has left, "" where it has none.
	UsageUrl string `json:"usage_url"`

	// Connect: for the first time, or again once the company took the login no
	// more.
	CanConnect     bool `json:"can_connect"`
	CanSignInAgain bool `json:"can_sign_in_again"`
	// ConnectAnother.
	CanUseAnother    bool `json:"can_use_another"`
	CanDisconnect    bool `json:"can_disconnect"`
	CanTryAgain      bool `json:"can_try_again"`
	CanSetLimitWait  bool `json:"can_set_limit_wait"`
	CanSetBackground bool `json:"can_set_background"`
	// Why it can't be connected here though it stands to be, a
	// SidecarPersonalPlanError* value: say it beside the button.
	ConnectError string `json:"connect_error"`

	// The other apps on this computer, off at first, for a login that works.
	// AppsWarn when one is on: say what the company may do.
	Apps     *SidecarPersonalPlanAppRowList `json:"apps"`
	AppsWarn bool                           `json:"apps_warn"`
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
	// SidecarPersonalPlan* acts
	Act      string `json:"act"`
	Plan     string `json:"plan"`
	PlanName string `json:"plan_name"`
	Company  string `json:"company"`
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
	// ChatGPT and Grok, in this order.
	Plans *SidecarPersonalPlanRowList `json:"plans"`

	// nil for none
	Step *SidecarPersonalPlanStep `json:"step"`

	// The last act that was not done, and why, "" for none. SidecarPersonalPlanErrorNotEnded is of one that was, but for
	// the company, and stands beside the step SidecarPersonalPlanStepConnected where another account took its place.
	ErrorAct  string `json:"error_act"`
	ErrorPlan string `json:"error_plan"`
	ErrorId   string `json:"error_id"`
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
	}
	return plan, plan
}

// The plan's name where a listed model answers by the person's own plan, "" where it doesn't.
func sidecarPlanNameOf(listed *sidecar.InferModelsEntry) string {
	if listed == nil || listed.Kind != sidecar.InferCatalogKindPlan {
		return ""
	}
	name, _ := sidecarPersonalPlanNames(listed.Provider)
	return sidecarShownText(name)
}

func sidecarPersonalPlanCompany(plan string) string {
	_, company := sidecarPersonalPlanNames(plan)
	return company
}

func (self *sidecarPersonalPlansState) snapshot(version int64) *SidecarPersonalPlansSnapshot {
	snapshot := &SidecarPersonalPlansSnapshot{
		Version: version, Read: self.read.snapshot(), Plans: NewSidecarPersonalPlanRowList(),
		ErrorAct: self.errorAct, ErrorPlan: self.errorPlan, ErrorId: self.errorId,
	}
	if self.plans == nil || self.read.hidden != "" {
		return snapshot
	}
	for _, login := range self.plans.logins {
		snapshot.Plans.Add(login.row())
	}
	snapshot.Step = self.stepSnapshot()
	return snapshot
}

func (self *sidecarPersonalPlan) row() *SidecarPersonalPlanRow {
	row := &SidecarPersonalPlanRow{
		Key: self.plan, TierId: self.tierId, State: self.state, Account: self.account, ResetMillis: self.resetMillis, RetryMillis: self.retryMillis,
		WaitAtLimit: self.waitAtLimit, Background: self.background, UsageUrl: self.usageUrl,
		CanConnect:       self.takes(SidecarPersonalPlanConnect) && self.state == SidecarPersonalPlanNotConnected,
		CanSignInAgain:   self.takes(SidecarPersonalPlanConnect) && self.state == SidecarPersonalPlanRejected,
		CanUseAnother:    self.takes(SidecarPersonalPlanAnother),
		CanDisconnect:    self.takes(SidecarPersonalPlanDisconnect),
		CanTryAgain:      self.takes(SidecarPersonalPlanTryAgain),
		CanSetLimitWait:  self.takes(SidecarPersonalPlanWait),
		CanSetBackground: self.takes(SidecarPersonalPlanBackground),
		Apps:             NewSidecarPersonalPlanAppRowList(),
	}
	row.Name, row.Company = sidecarPersonalPlanNames(self.plan)
	if self.state == SidecarPersonalPlanNotConnected {
		row.KnownAccount = self.knownAccount
	}
	if self.state != SidecarPersonalPlanOff {
		row.ConnectError = self.connectError
	}
	if self.state == SidecarPersonalPlanActive || self.state == SidecarPersonalPlanLimited {
		for _, allowed := range self.allowed {
			row.Apps.Add(&SidecarPersonalPlanAppRow{Key: allowed.harness, Harness: allowed.harness, Name: allowed.name, Allowed: allowed.allowed})
			row.AppsWarn = row.AppsWarn || allowed.allowed
		}
	}
	return row
}

func (self *sidecarPersonalPlansState) stepSnapshot() *SidecarPersonalPlanStep {
	step := self.step
	if step == nil {
		return nil
	}
	shown := &SidecarPersonalPlanStep{
		Revision: self.stepRevision(), Kind: step.kind, Act: step.act, Plan: step.plan, Changed: step.changed,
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
