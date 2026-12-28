//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam_view_controller.go -- Spam in Burner's Mail tools
// (DESIGN-UI.md B18; DESIGN.md §15.9's mail tools 2 and 3): the model that reads
// new mail for spam beside the filter, and whom the person's reports of spam tell.
// Both are the same on all of the person's devices.
//
// A model off this device reads the sender, the subject and the start of each new
// message, so its row says who can read that, and the app asks before it calls
// Choose. One whose disclosure the person has not accepted isn't chosen:
// DisclosureId names what to show, and Choose is pressed again.
//
// The switches say whom a report tells, and a report is always a tap of the
// person's (sidecar_mail_spam_report_ask.go). None goes out before they have read
// what one sends: beside the switch here (ReportsWait), or with their first report.

import (
	"context"
	"errors"
)

// The choices that are no model of the catalog's (SidecarMailSpamChoice.Id). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// the mailbox's own filter alone
	SidecarMailSpamModelNone = ""
	// the model this device answers with
	SidecarMailSpamModelDevice = "device"
)

// Where a choice's model runs, and who reads what it gets
// (SidecarMailSpamChoice.KindId). Keep these untyped so gomobile exports them on
// every app platform.
const (
	// no model: the filter
	SidecarMailSpamKindFilter = "filter"
	// this device: nothing leaves it
	SidecarMailSpamKindDevice = "device"
	// a sealed machine whose whole code the device checked: nobody else can read it
	SidecarMailSpamKindSealed = "sealed"
	// ProviderName can read it
	SidecarMailSpamKindProvider = "provider"
	// ProviderName can read it, and the person's own key pays
	SidecarMailSpamKindKey = "key"
)

// Why the chosen model doesn't answer on this device, or a model wasn't chosen
// (SidecarMailSpamChoice.NotHereId, SidecarMailSpamSnapshot.RefusedId). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// this device can't run a model
	SidecarMailSpamNoModel = "no_model"
	// it can, once a model is downloaded
	SidecarMailSpamModelNotReady = "model_not_ready"
	// its models could not be read
	SidecarMailSpamModelUnread = "model_unread"
	// the person hasn't accepted who can read it: DisclosureId
	SidecarMailSpamDisclosure = "disclosure"
	// the balance or a limit it is paid from is used up
	SidecarMailSpamNoBalance = "no_balance"
	// the person's or the network's settings don't allow it
	SidecarMailSpamNotAllowed = "not_allowed"
	// it was not reached, and is asked again
	SidecarMailSpamNotReached = "not_reached"
	// it read as many messages in 24 hours as it may
	SidecarMailSpamDayLimit = "day_limit"
)

// Why what the person asked for was not done (SidecarMailSpamSnapshot.ErrorId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarMailSpamErrorFailed  = "failed"
	SidecarMailSpamErrorOffline = "offline"
)

// Called when the page changed. Read GetSnapshotSince; the call says nothing more,
// and comes on a Go thread.
type SidecarMailSpamListener interface {
	MailSpamChanged()
}

// One thing that can read new mail for spam.
type SidecarMailSpamChoice struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// what Choose is given: a SidecarMailSpamModel* value, or a model's own name
	Id string `json:"id"`
	// a SidecarMailSpamKind* value
	KindId string `json:"kind_id"`
	// the model as a person reads it, "" for the filter, and for a device that has
	// none
	ModelName string `json:"model_name"`
	// whose it is, "" for the filter and the device's
	ProviderName string `json:"provider_name"`
	// its pill, a SidecarModelTier* value, "" for none
	TierId    string `json:"tier_id"`
	Selected  bool   `json:"selected"`
	CanChoose bool   `json:"can_choose"`
	// it is being chosen
	Working bool `json:"working"`
	// why it doesn't answer on this device, "" where it does or nothing says so
	// before it is chosen. The device's own can be chosen all the same: the
	// person's other devices ask theirs
	NotHereId string `json:"not_here_id"`
	// a model for it can be downloaded here
	CanGetModel bool `json:"can_get_model"`
}

func (self *SidecarMailSpamChoice) rowKey() string {
	return self.Key
}

func (self *SidecarMailSpamChoice) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailSpamChoiceList struct {
	exportedList[*SidecarMailSpamChoice]
}

func NewSidecarMailSpamChoiceList() *SidecarMailSpamChoiceList {
	return &SidecarMailSpamChoiceList{
		exportedList: *newExportedList[*SidecarMailSpamChoice](),
	}
}

type SidecarMailSpamSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the filter alone first, then the device's, then the others in the catalog's
	// order
	Choices *SidecarMailSpamChoiceList `json:"choices"`
	// the choice as Choose names it, and its model's shown name
	ChosenId   string `json:"chosen_id"`
	ChosenName string `json:"chosen_name"`
	// the model the person asked for last and why it wasn't chosen, "" for none, and
	// the disclosure to show for SidecarMailSpamDisclosure
	RefusedModelId string `json:"refused_model_id"`
	RefusedId      string `json:"refused_id"`
	DisclosureId   string `json:"disclosure_id"`
	// there are switches: none on a device that reads its mail through its network's
	// receiver, where they are kept
	HasReports bool `json:"has_reports"`
	// a report tells URnetwork of spam that was sent through it
	Reports bool `json:"reports"`
	// one is on, and the person has not read what a report sends, which SetReports
	// says they have
	ReportsWait bool `json:"reports_wait"`
	// a report tells the sender's provider of the rest, each by a mail the person
	// approves
	ProviderReports bool `json:"provider_reports"`
	CanSetReports   bool `json:"can_set_reports"`
	// a SidecarMailSpamError* value, "" for none
	ErrorId string `json:"error_id"`
}

type sidecarDeskMailSpamModel struct {
	id           string
	kindId       string
	modelName    string
	providerName string
	tierId       string
	notHereId    string
	unavailable  bool
}

// The choice as the mailbox has it, with the models that can be chosen. Immutable.
type sidecarDeskMailSpam struct {
	chosenId     string
	notHereId    string
	refusedId    string
	disclosureId string
	models       []*sidecarDeskMailSpamModel
	hasReports   bool
	reports      bool
	reportsRead  bool
	providers    bool
}

// Each write answers the page as it stands after it. A model that was refused says
// so there, and is no error.
type sidecarMailSpamSource interface {
	readMailSpam(ctx context.Context) (*sidecarDeskMailSpam, error)
	chooseMailSpamModel(ctx context.Context, id string) (*sidecarDeskMailSpam, error)
	// nil leaves a switch as it is
	setMailSpamReports(ctx context.Context, reports *bool, providers *bool) (*sidecarDeskMailSpam, error)
}

type sidecarMailSpamState struct {
	read sidecarRead
	// nil until it was read
	spam *sidecarDeskMailSpam
	rows sidecarWindow[SidecarMailSpamChoice]
	// something is being changed, and the choice being made, nil for a switch
	working   bool
	workingId *string
	// the model asked for that was refused, and why
	refusedModelId string
	refusedId      string
	disclosureId   string
	errorId        string
}

// The page Spam. Its methods return at once and are safe for concurrent use.
type SidecarMailSpamViewController struct {
	*sidecarView[sidecarMailSpamState]
	source sidecarMailSpamSource

	// the view's goroutine's own
	reader *sidecarReader[sidecarMailSpamState, *sidecarDeskMailSpam]
	sends  sidecarViewSends
	keeper sidecarRowKeeper[SidecarMailSpamChoice]
}

func newSidecarMailSpamViewController(
	ctx context.Context,
	source sidecarMailSpamSource,
	member sidecarViewMember,
	settings *sidecarViewSettings,
) *SidecarMailSpamViewController {
	self := &SidecarMailSpamViewController{source: source}
	self.sidecarView = newSidecarView(ctx, settings, sidecarMailSpamState{}, sidecarViewHooks[sidecarMailSpamState]{
		member: member,
		left: func(state *sidecarMailSpamState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reader.ask(false)
		},
	})
	self.reader = &sidecarReader[sidecarMailSpamState, *sidecarDeskMailSpam]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailSpamState) *sidecarRead { return &state.read },
		read:   source.readMailSpam,
		set: func(state *sidecarMailSpamState, spam *sidecarDeskMailSpam) bool {
			state.spam = spam
			state.read.answer(false)
			self.workOut(state)
			return false
		},
		done: func(err error) {
			if err != nil {
				sidecarViewSet(self.sidecarView, self.workOut)
			}
		},
	}
	return self
}

func (self *SidecarMailSpamViewController) AddListener(listener SidecarMailSpamListener) Sub {
	return self.listen(listener.MailSpamChanged)
}

func (self *SidecarMailSpamViewController) GetSnapshot() *SidecarMailSpamSnapshot {
	return self.GetSnapshotSince(0)
}

// The page as it is now. It is small, so it comes whole for any version.
func (self *SidecarMailSpamViewController) GetSnapshotSince(version int64) *SidecarMailSpamSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarMailSpamSnapshot{
		Version:        nowVersion,
		Read:           now.read.snapshot(),
		Choices:        NewSidecarMailSpamChoiceList(),
		RefusedModelId: now.refusedModelId,
		RefusedId:      now.refusedId,
		DisclosureId:   now.disclosureId,
		ErrorId:        now.errorId,
	}
	for _, choice := range now.rows.rows {
		snapshot.Choices.Add(choice)
		if choice.Selected {
			snapshot.ChosenName = choice.ModelName
		}
	}
	if spam := now.spam; spam != nil {
		snapshot.ChosenId = spam.chosenId
		snapshot.HasReports = spam.hasReports
		snapshot.CanSetReports = spam.hasReports && now.canChange()
		snapshot.Reports = spam.reports
		snapshot.ReportsWait = (spam.reports || spam.providers) && !spam.reportsRead
		snapshot.ProviderReports = spam.providers
	}
	return snapshot
}

// Reads the page again.
func (self *SidecarMailSpamViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

// Chooses what reads new mail, by a choice's Id. The same one once more, after its
// disclosure was accepted or a balance filled, asks again whether it can be.
func (self *SidecarMailSpamViewController) Choose(id string) {
	self.do(func() {
		choice := self.current().choice(id)
		if choice == nil || !choice.CanChoose {
			return
		}
		self.write(&id, func(ctx context.Context) (*sidecarDeskMailSpam, error) {
			return self.source.chooseMailSpamModel(ctx, id)
		})
	})
}

// Turns the reports to URnetwork on or off: the person has read what one sends.
func (self *SidecarMailSpamViewController) SetReports(on bool) {
	self.do(func() {
		if state := self.current(); !state.canChange() || !state.spam.hasReports || state.spam.reportsRead && state.spam.reports == on {
			return
		}
		self.write(nil, func(ctx context.Context) (*sidecarDeskMailSpam, error) {
			return self.source.setMailSpamReports(ctx, &on, nil)
		})
	})
}

// Turns the reports to the sender's provider on or off.
func (self *SidecarMailSpamViewController) SetProviderReports(on bool) {
	self.do(func() {
		if state := self.current(); !state.canChange() || !state.spam.hasReports || state.spam.providers == on {
			return
		}
		self.write(nil, func(ctx context.Context) (*sidecarDeskMailSpam, error) {
			return self.source.setMailSpamReports(ctx, nil, &on)
		})
	})
}

// The person saw what went wrong, or why a model wasn't chosen.
func (self *SidecarMailSpamViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarMailSpamState) {
			state.errorId = ""
			state.refusedModelId, state.refusedId, state.disclosureId = "", "", ""
		})
	})
}

// One change at a time. modelId is the choice being made, nil for a switch.
func (self *SidecarMailSpamViewController) write(modelId *string, ask func(ctx context.Context) (*sidecarDeskMailSpam, error)) {
	sidecarViewSet(self.sidecarView, func(state *sidecarMailSpamState) {
		state.working, state.workingId = true, modelId
		state.errorId = ""
		state.refusedModelId, state.refusedId, state.disclosureId = "", "", ""
		self.workOut(state)
	})
	sidecarViewSend(self.sidecarView, &self.sends, ask, func(spam *sidecarDeskMailSpam, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarMailSpamState) {
			state.working, state.workingId = false, nil
			switch {
			case err == nil:
				state.spam = spam
				if modelId != nil && spam.refusedId != "" {
					state.refusedModelId, state.refusedId, state.disclosureId = *modelId, spam.refusedId, spam.disclosureId
				}
			case sidecarIsOffline(err) || sidecarMailErrorIdOf(err) == sidecarMailCodeHolderOffline:
				state.errorId = SidecarMailSpamErrorOffline
			default:
				state.errorId = SidecarMailSpamErrorFailed
			}
			self.workOut(state)
		})
		if err != nil {
			// what stands, whatever came of it
			self.reader.ask(false)
		}
	})
}

func (self *sidecarMailSpamState) canChange() bool {
	return self.spam != nil && self.read.answered && !self.read.failed && !self.read.offline && !self.working
}

func (self *sidecarMailSpamState) choice(id string) *SidecarMailSpamChoice {
	for _, choice := range self.rows.rows {
		if choice.Id == id {
			return choice
		}
	}
	return nil
}

// Works out the choices that show, in a state that is being changed.
func (self *SidecarMailSpamViewController) workOut(state *sidecarMailSpamState) {
	rows := []*SidecarMailSpamChoice{}
	if spam := state.spam; spam != nil {
		models := spam.models
		if state.isChosenLost() {
			// it left the catalog, or the person's settings took it out
			models = append(models[:len(models):len(models)], &sidecarDeskMailSpamModel{
				id: spam.chosenId, kindId: SidecarMailSpamKindProvider, modelName: sidecarModelShownName(nil, spam.chosenId), unavailable: true,
			})
		}
		for _, model := range models {
			row := &SidecarMailSpamChoice{
				Key: "model:" + model.id, Id: model.id, KindId: model.kindId, ModelName: model.modelName, ProviderName: model.providerName,
				TierId: model.tierId, Selected: model.id == spam.chosenId, NotHereId: model.notHereId,
				Working: state.workingId != nil && *state.workingId == model.id,
			}
			if row.Selected && spam.notHereId != "" {
				row.NotHereId = spam.notHereId
			}
			if model.unavailable && row.NotHereId == "" {
				row.NotHereId = SidecarMailSpamNotAllowed
			}
			row.CanChoose = !row.Selected && !model.unavailable && state.canChange()
			row.CanGetModel = model.kindId == SidecarMailSpamKindDevice && row.NotHereId == SidecarMailSpamModelNotReady
			rows = append(rows, row)
		}
	}
	state.rows = self.keeper.keep(&state.rows, rows, len(rows))
}

// Whether the chosen model is none of those that can be.
func (self *sidecarMailSpamState) isChosenLost() bool {
	for _, model := range self.spam.models {
		if model.id == self.spam.chosenId {
			return false
		}
	}
	return true
}
