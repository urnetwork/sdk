//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_schedule_review.go -- what the person confirms before a program
// is scheduled (DESIGN-UI T18), read from the core's review and held to what was
// asked.
//
// A review is taken whole or not at all: one that differs from what the person
// asked, or that says anything this version does not know, is refused, because
// a permission that is not shown must not be given.

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// How an agent's work is reviewed before it goes out
// (SidecarProgramReviewAgent.Reviewer).
const (
	SidecarReviewerNone  = "none"
	SidecarReviewerAuto  = "auto"
	SidecarReviewerNamed = "named"
)

// An agent the review covers. Immutable.
type SidecarProgramReviewAgent struct {
	// its name and model, untrusted, and the model's label: none, AP, A1, A2 or
	// local
	Name  string `json:"name"`
	Model string `json:"model"`
	Label string `json:"label"`
	// a SidecarReviewer* value
	Reviewer      string `json:"reviewer"`
	ReviewerModel string `json:"reviewer_model"`
	ReviewerLabel string `json:"reviewer_label"`
	// auto found no other family of model, so this one's own reviews it
	SameFamily bool `json:"same_family"`
	// what one check costs at most, and what is held for it, which is two
	CheckNanoUsd int64 `json:"check_nano_usd"`
	HoldNanoUsd  int64 `json:"hold_nano_usd"`
}

type SidecarProgramReviewAgentList struct {
	exportedList[*SidecarProgramReviewAgent]
}

func NewSidecarProgramReviewAgentList() *SidecarProgramReviewAgentList {
	return &SidecarProgramReviewAgentList{
		exportedList: *newExportedList[*SidecarProgramReviewAgent](),
	}
}

// A calendar or connection a run may use. Immutable.
type SidecarProgramReviewLink struct {
	// its own name, untrusted
	Label string `json:"label"`
	// a calendar's link and target
	Link   string `json:"link"`
	Target string `json:"target"`
	// the HTTP methods a connection's calls may use
	Methods *StringList `json:"methods"`
}

type SidecarProgramReviewLinkList struct {
	exportedList[*SidecarProgramReviewLink]
}

func NewSidecarProgramReviewLinkList() *SidecarProgramReviewLinkList {
	return &SidecarProgramReviewLinkList{
		exportedList: *newExportedList[*SidecarProgramReviewLink](),
	}
}

// The template a schedule installs or keeps, as its approval names it.
// Immutable.
type SidecarProgramReviewTemplate struct {
	// untrusted, all of it
	Id         string      `json:"id"`
	Version    string      `json:"release"`
	Repository string      `json:"repository"`
	Prefix     string      `json:"prefix"`
	Files      *StringList `json:"files"`
	// the model that drafts for it beside the agents, and its most a run on top of
	// theirs, inside the run's budget. "" for no drafts
	DraftModel   string `json:"draft_model"`
	DraftLabel   string `json:"draft_label"`
	DraftNanoUsd int64  `json:"draft_nano_usd"`
}

// The schedule as it will be approved. Immutable.
type SidecarProgramScheduleTerms struct {
	// it takes away from what is allowed now, and adds nothing. A schedule that is
	// saved again as it is does neither
	Narrows bool `json:"narrows"`
	// what it allows that is not allowed now, in the daemon's words: shown first
	Widens *StringList                    `json:"widens"`
	Agents *SidecarProgramReviewAgentList `json:"agents"`

	// when it runs, as the form's controls say it, and the zone
	When     *SidecarProgramScheduleForm `json:"when"`
	TimeZone string                      `json:"zone"`
	// where: the name the person knows it by, untrusted
	RunnerName     string `json:"runner_name"`
	CatchUpMinutes int64  `json:"catch_up_minutes"`
	PauseMinutes   int64  `json:"pause_minutes"`

	// what a run may use and reach, whole
	Tools       *StringList                   `json:"tools"`
	Recipients  *StringList                   `json:"recipients"`
	Domains     *StringList                   `json:"domains"`
	Sites       *StringList                   `json:"sites"`
	Calendars   *SidecarProgramReviewLinkList `json:"calendars"`
	Connections *SidecarProgramReviewLinkList `json:"connections"`
	Finishes    *SidecarProgramFinishList     `json:"finishes"`

	RunBudgetNanoUsd   int64 `json:"run_budget_nano_usd"`
	MonthBudgetNanoUsd int64 `json:"month_budget_nano_usd"`

	// a run may wait for a cheaper price inside the time it is due in: whether it
	// does, how long that is, and what a run would save, as last measured. No
	// offer: it runs on time
	HasCheapest          bool  `json:"has_cheapest"`
	Cheapest             bool  `json:"cheapest"`
	CheapestSeconds      int64 `json:"cheapest_seconds"`
	CheapestSavesNanoUsd int64 `json:"cheapest_saves_nano_usd"`

	// nil for a program of no template
	Template *SidecarProgramReviewTemplate `json:"template"`

	// for the answer to its act
	scheduleId string
}

type sidecarHeldSchedule = sidecarHeldReview[SidecarProgramScheduleTerms]

// Whether a text is the same in both.
func (self sidecarJsonObject) same(other sidecarJsonObject, name string) bool {
	value, ok := self.text(name)
	otherValue, otherOk := other.text(name)
	return ok && otherOk && value == otherValue
}

// The names of a field that is a list of texts, whole: false for one that isn't,
// or has a name that would show as another.
func (self sidecarJsonObject) names(name string) (*StringList, bool) {
	list := NewStringList()
	var lines []*string
	if self.has(name) && json.Unmarshal(self[name], &lines) != nil {
		return nil, false
	}
	for _, line := range lines {
		if line == nil || strings.TrimSpace(*line) == "" || sidecarShownText(*line) != *line {
			return nil, false
		}
		list.Add(*line)
	}
	return list, true
}

func sidecarLabelKnown(label string) bool {
	return slices.Contains([]string{"none", "AP", "A1", "A2", "local"}, label)
}

// The disclosure an agent or its reviewer needs accepted: one for a provider
// with no label, none for any other. False where the core says otherwise.
func (self sidecarJsonObject) disclosure(label string) (id string, version int64, ok bool) {
	if label != "none" {
		return "", 0, len(self["disclosure_id"]) == 0 && len(self["disclosure_version"]) == 0
	}
	id, _ = self.text("disclosure_id")
	version, _ = self.count("disclosure_version")
	family, slug, _ := strings.Cut(id, ":")
	return id, version, family != "" && slug != "" && 0 < version && version <= 1<<32-1
}

// An agent of a standing approval (sidecar.ProgramStandingAgent), nil for one
// that is not whole.
func newSidecarProgramReviewAgent(object sidecarJsonObject, ask func(kind string, agent string, disclosureId string, version int64)) *SidecarProgramReviewAgent {
	agent := &SidecarProgramReviewAgent{
		Name:     object.shownText("name"),
		Model:    object.shownText("model"),
		Reviewer: SidecarReviewerNone,
	}
	agent.Label, _ = object.text("label")
	id, version, ok := object.disclosure(agent.Label)
	if !ok || agent.Name == "" || agent.Model == "" || !sidecarLabelKnown(agent.Label) ||
		!object.within("reviewer", "name", "model", "label", "disclosure_id", "disclosure_version") {
		return nil
	}
	if id != "" {
		ask(SidecarReviewAskModel, agent.Name, id, version)
	}

	if !agent.setReviewer(object.object("reviewer"), ask) {
		return nil
	}
	return agent
}

// Sets who reviews the agent's work (sidecar.ProgramStandingReviewer), false for
// one that is not whole.
func (self *SidecarProgramReviewAgent) setReviewer(reviewer sidecarJsonObject, ask func(kind string, agent string, disclosureId string, version int64)) bool {
	choice, _ := reviewer.text("choice")
	switch choice {
	case SidecarReviewerNone:
		self.Reviewer = choice
		return reviewer.only("choice")
	case SidecarReviewerAuto, SidecarReviewerNamed:
	default:
		return false
	}
	self.Reviewer = choice
	self.ReviewerModel, _ = reviewer.text("model")
	self.ReviewerLabel, _ = reviewer.text("label")
	self.SameFamily = reviewer.flag("same_family")
	check, checkRead := reviewer.count("worst_case_nano_usd")
	id, version, ok := reviewer.disclosure(self.ReviewerLabel)
	if !ok || !sidecarLabelKnown(self.ReviewerLabel) || sidecarShownText(self.ReviewerModel) != self.ReviewerModel ||
		strings.TrimSpace(self.ReviewerModel) == "" || strings.ContainsAny(self.ReviewerModel, " \t\r\n") ||
		self.ReviewerModel == SidecarReviewerNone || self.ReviewerModel == SidecarReviewerAuto ||
		0 < len(reviewer["worst_case_nano_usd"]) && !checkRead || 1<<62 <= check ||
		!reviewer.within("choice", "label", "model", "worst_case_nano_usd", "disclosure_id", "disclosure_version", "same_family") {
		return false
	}
	self.CheckNanoUsd = check
	self.HoldNanoUsd = 2 * check
	if id != "" {
		ask(SidecarReviewAskReviewer, self.Name, id, version)
	}
	return true
}

// The review of a schedule (sidecar.ProgramPageScheduleReview) of programId,
// asked with options.
func newSidecarProgramScheduleReview(encoded []byte, programId string, options sidecarJsonObject, now time.Time) (*sidecarHeldSchedule, error) {
	object := newSidecarJsonObject(encoded)
	held, open := newSidecarHeldReview[SidecarProgramScheduleTerms](object, now)
	approval := object.object("approval")
	schedule := approval.object("schedule")
	scope := approval.object("scope")
	// a term this version does not know can't be shown, so it can't be agreed to
	if !open ||
		!schedule.within("program_id", "program_entry_id", "name", "manifest_sha256", "trigger", "zone", "runner_sidecar_id", "runner_name",
			"catch_up_minutes", "pause_limit_minutes", "cheapest_by", "schedule_id") ||
		!approval.within("template", "format", "schedule", "agents", "tools", "scope", "run_budget", "month_budget", "widens") ||
		!scope.within("mail_recipients", "mail_domains", "fetch_hosts", "calendars", "connections", "finish_threads") {
		return nil, errSidecarReview
	}
	// the same program, time, zone, runner and price as was asked
	reviewedProgramId, _ := schedule.id("program_id")
	runner, _ := schedule.id("runner_sidecar_id")
	askedRunner, _ := options.text("runner")
	scheduleId, scheduleRead := schedule.id("schedule_id")
	askedScheduleId, isChange := options.text("schedule_id")
	_, versionRead := schedule.id("program_entry_id")
	if reviewedProgramId != programId || !scheduleRead || !versionRead || isChange && scheduleId != askedScheduleId ||
		runner == "" || runner != askedRunner || !schedule.same(options, "trigger") || !schedule.same(options, "zone") ||
		schedule.flag("cheapest_by") != options.flag("cheapest_by") {
		return nil, errSidecarReview
	}

	trigger, _ := schedule.text("trigger")
	when, ok := parseSidecarProgramTrigger(trigger)
	if !ok {
		return nil, errSidecarReview
	}
	terms := &SidecarProgramScheduleTerms{
		When:        (&sidecarProgramScheduleDraft{trigger: when}).form(),
		RunnerName:  schedule.shownText("runner_name"),
		Calendars:   NewSidecarProgramReviewLinkList(),
		Connections: NewSidecarProgramReviewLinkList(),
		Finishes:    NewSidecarProgramFinishList(),
		Cheapest:    schedule.flag("cheapest_by"),
		Narrows:     object.flag("narrows") && !object.flag("unchanged"),
		Agents:      NewSidecarProgramReviewAgentList(),
		scheduleId:  scheduleId,
	}
	held.shown = terms
	terms.When.Problems = NewStringList()
	terms.TimeZone, _ = schedule.text("zone")
	terms.When.TimeZone = terms.TimeZone
	var catchUpRead, pauseRead, runRead, monthRead, toolsRead, recipientsRead, domainsRead, sitesRead, widensRead bool
	terms.CatchUpMinutes, catchUpRead = schedule.count("catch_up_minutes")
	terms.PauseMinutes, pauseRead = schedule.count("pause_limit_minutes")
	terms.RunBudgetNanoUsd, runRead = approval.object("run_budget").count("amount")
	terms.MonthBudgetNanoUsd, monthRead = approval.object("month_budget").count("amount")
	terms.Tools, toolsRead = approval.names("tools")
	terms.Recipients, recipientsRead = scope.names("mail_recipients")
	terms.Domains, domainsRead = scope.names("mail_domains")
	terms.Sites, sitesRead = scope.names("fetch_hosts")
	terms.Widens, widensRead = approval.names("widens")
	if !(catchUpRead && pauseRead && runRead && monthRead && toolsRead && recipientsRead && domainsRead && sitesRead && widensRead) ||
		terms.RunBudgetNanoUsd == 0 || terms.MonthBudgetNanoUsd == 0 || !terms.setLinks(scope) || !terms.setFinishes(scope, options.object("scope")) ||
		!terms.setTemplate(approval, held.ask) || !terms.setCheapest(object) {
		return nil, errSidecarReview
	}

	if !terms.setAgents(approval, min(terms.RunBudgetNanoUsd, terms.MonthBudgetNanoUsd), held.ask) {
		return nil, errSidecarReview
	}
	if 0 < terms.Finishes.Len() {
		held.asks = append(held.asks, &SidecarReviewAsk{Key: SidecarReviewAskFinish, Kind: SidecarReviewAskFinish, Agents: NewStringList()})
	}
	return held, nil
}

// The agents, and what each needs accepted: each disclosure once, for all it is
// about. False when their reviews could not be paid for, together, out of room.
func (self *SidecarProgramScheduleTerms) setAgents(approval sidecarJsonObject, room int64, ask func(kind string, agent string, disclosureId string, version int64)) bool {
	agents, ok := approval.wholeObjects("agents")
	if !ok || len(agents) == 0 {
		return false
	}
	names := map[string]bool{}
	for _, one := range agents {
		agent := newSidecarProgramReviewAgent(one, ask)
		if agent == nil || names[agent.Name] || room < agent.HoldNanoUsd {
			return false
		}
		names[agent.Name] = true
		room -= agent.HoldNanoUsd
		self.Agents.Add(agent)
	}
	return true
}

func (self *SidecarProgramScheduleTerms) setLinks(scope sidecarJsonObject) bool {
	calendars, calendarsRead := scope.wholeObjects("calendars")
	connections, connectionsRead := scope.wholeObjects("connections")
	if !calendarsRead || !connectionsRead {
		return false
	}
	for _, one := range calendars {
		if !one.only("link", "target", "label") {
			return false
		}
		self.Calendars.Add(&SidecarProgramReviewLink{Label: one.shownText("label"), Link: one.shownText("link"), Target: one.shownText("target"), Methods: NewStringList()})
	}
	for _, one := range connections {
		methods, ok := one.names("methods")
		if !ok || !one.only("label", "methods") {
			return false
		}
		self.Connections.Add(&SidecarProgramReviewLink{Label: one.shownText("label"), Methods: methods})
	}
	return true
}

// Exactly the branches that were asked for: a daemon adds none and leaves none
// out.
func (self *SidecarProgramScheduleTerms) setFinishes(scope sidecarJsonObject, asked sidecarJsonObject) bool {
	reviewed, reviewedRead := scope.wholeObjects("finish_threads")
	wanted, wantedRead := asked.wholeObjects("finish_threads")
	if !reviewedRead || !wantedRead || len(reviewed) != len(wanted) {
		return false
	}
	for i := range reviewed {
		finish := newSidecarProgramFinish(reviewed[i])
		want := newSidecarProgramFinish(wanted[i])
		if finish == nil || want == nil || *finish != *want {
			return false
		}
		self.Finishes.Add(finish)
	}
	return true
}

func (self *SidecarProgramScheduleTerms) setTemplate(approval sidecarJsonObject, ask func(kind string, agent string, disclosureId string, version int64)) bool {
	template := approval.object("template")
	if template == nil {
		return !approval.has("template")
	}
	files, ok := template.names("files")
	self.Template = &SidecarProgramReviewTemplate{
		Id: template.shownText("id"), Version: template.shownText("version"),
		Repository: template.shownText("repository"), Prefix: template.shownText("prefix"), Files: files,
	}
	if !ok || self.Template.Id == "" ||
		!template.within("draft_change", "drafts", "id", "version", "sha256", "preview_sha256", "repository", "prefix", "files", "update") {
		return false
	}
	if !template.has("drafts") {
		return true
	}
	drafts := template.object("drafts")
	self.Template.DraftModel = drafts.shownText("model")
	self.Template.DraftLabel, _ = drafts.text("label")
	var costRead bool
	self.Template.DraftNanoUsd, costRead = drafts.count("extra_nano_usd")
	id, version, ok := drafts.disclosure(self.Template.DraftLabel)
	if id != "" {
		ask(SidecarReviewAskDrafts, "", id, version)
	}
	return ok && costRead && self.Template.DraftModel != "" && sidecarLabelKnown(self.Template.DraftLabel) &&
		drafts.within("model", "label", "disclosure_id", "disclosure_version", "extra_nano_usd")
}

// The offer to wait for a cheaper price, only from a verified estimate.
func (self *SidecarProgramScheduleTerms) setCheapest(review sidecarJsonObject) bool {
	offer := review.object("timing_offer")
	if offer == nil {
		return !review.has("timing_offer") && !self.Cheapest
	}
	self.CheapestSeconds, _ = offer.count("window_seconds")
	self.CheapestSavesNanoUsd, _ = offer.count("saving_nano_usd")
	self.HasCheapest = true
	return offer.only("window_seconds", "saving_nano_usd") && 0 < self.CheapestSeconds && 0 < self.CheapestSavesNanoUsd
}
