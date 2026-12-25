//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_providers_snapshot.go -- what the providers' page draws. Amounts
// are whole nano dollars, which an app shows to as many places as they have: a
// fraction of a cent past a budget is not nothing.

import (
	"slices"
)

// A direct provider, in the page's order: paused, waiting for an answer,
// stopped, kept, in use.
type SidecarModelProviderRow struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// SidecarModelProvider*
	State string `json:"state"`
	// Someone has to answer whether to keep it. The person when CanKeep.
	Question bool `json:"question"`
	// What Ask takes for it.
	CanKeep   bool `json:"can_keep"`
	CanStop   bool `json:"can_stop"`
	CanResume bool `json:"can_resume"`
	// The answer to it is on its way.
	Sending bool `json:"sending"`
	// The person decides, and this device can't tell what a Stop would do, so
	// there is none: say so.
	StopUnknown bool `json:"stop_unknown"`
	// Who answered last, "" when this device can't name them, and when, 0 for
	// no answer.
	AnsweredBy   string `json:"answered_by"`
	AnswerMillis int64  `json:"answer_millis"`
	// The calls of the last 30 days that went past a budget, what went past it,
	// and how many came since the last answer.
	OverrunCount     int64 `json:"overrun_count"`
	OverrunNanoUsd   int64 `json:"overrun_nano_usd"`
	SinceAnswerCount int64 `json:"since_answer_count"`
	// The newest of them, nil for none.
	Latest *SidecarModelOverrunRow `json:"latest"`
}

type SidecarModelProviderRowList struct {
	exportedList[*SidecarModelProviderRow]
}

func NewSidecarModelProviderRowList() *SidecarModelProviderRowList {
	return &SidecarModelProviderRowList{exportedList: *newExportedList[*SidecarModelProviderRow]()}
}

// A call that charged past a budget.
type SidecarModelOverrunRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the provider's key
	Provider     string `json:"provider"`
	SettleMillis int64  `json:"settle_millis"`
	// What it charged, what of that went past the budget, and what the budget
	// had left for it.
	AmountNanoUsd  int64 `json:"amount_nano_usd"`
	OverrunNanoUsd int64 `json:"overrun_nano_usd"`
	LeftNanoUsd    int64 `json:"left_nano_usd"`
	// "agent", "device", "tagged", "ceiling" or "policy", then "_day" or
	// "_month"; "" when it went past what was set aside for the call.
	Budget string `json:"budget"`
	// "" for one this device can't name.
	AgentName string `json:"agent_name"`
	// The model that served, and the one asked for when it was another, else "".
	Model      string `json:"model"`
	AskedModel string `json:"asked_model"`
}

func (self *SidecarModelOverrunRow) rowKey() string {
	return self.Key
}

func (self *SidecarModelOverrunRow) rowVersion() *int64 {
	return &self.Version
}

func (self *SidecarModelOverrunRow) rowMillis() int64 {
	return self.SettleMillis
}

type SidecarModelOverrunRowList struct {
	exportedList[*SidecarModelOverrunRow]
}

func NewSidecarModelOverrunRowList() *SidecarModelOverrunRowList {
	return &SidecarModelOverrunRowList{exportedList: *newExportedList[*SidecarModelOverrunRow]()}
}

// A model of a provider that is stopped, and where its calls go.
type SidecarModelProviderMove struct {
	Model string `json:"model"`
	// The provider it moves to, "" when the model stops.
	Destination string `json:"destination"`
}

type SidecarModelProviderMoveList struct {
	exportedList[*SidecarModelProviderMove]
}

func NewSidecarModelProviderMoveList() *SidecarModelProviderMoveList {
	return &SidecarModelProviderMoveList{exportedList: *newExportedList[*SidecarModelProviderMove]()}
}

// An answer before it is given.
type SidecarModelProviderReview struct {
	// Names all that is shown here, for Answer.
	Revision string `json:"revision"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// SidecarModelProviderKeep, SidecarModelProviderStop or
	// SidecarModelProviderResume
	Answer string `json:"answer"`
	// The provider is not as it was when this opened: say so.
	Changed bool `json:"changed"`
	Sending bool `json:"sending"`
	// Of a Stop: the models that move to another provider, then those that stop.
	Moves     *SidecarModelProviderMoveList `json:"moves"`
	MoveCount int                           `json:"move_count"`
	StopCount int                           `json:"stop_count"`
}

// Something to tell the person of outside of the page, such as a notification:
// a provider charged past a budget. It goes away once it is no longer so, and
// the app withdraws it. Hide it on a locked screen.
type SidecarModelProviderNotice struct {
	// Its own, for OpenNotice. Nobody can guess it.
	Key      string `json:"key"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// It is paused.
	Paused bool `json:"paused"`
	// It was kept, and did it again. OpenNotice can ask for a Stop when CanStop.
	Again   bool `json:"again"`
	CanStop bool `json:"can_stop"`
	// The person decides. Else the network's admins were asked.
	CanAnswer bool                    `json:"can_answer"`
	Overrun   *SidecarModelOverrunRow `json:"overrun"`
}

type SidecarModelProviderNoticeList struct {
	exportedList[*SidecarModelProviderNotice]
}

func NewSidecarModelProviderNoticeList() *SidecarModelProviderNoticeList {
	return &SidecarModelProviderNoticeList{exportedList: *newExportedList[*SidecarModelProviderNotice]()}
}

// What the providers' page draws.
type SidecarModelProvidersSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// The person decides for the network. Else its admins do: say so.
	CanAnswer bool                         `json:"can_answer"`
	Rows      *SidecarModelProviderRowList `json:"rows"`
	// The rows that wait for the person's answer, and those that are paused or
	// stopped: with none, "No stopped or paused providers".
	QuestionCount int `json:"question_count"`
	StoppedCount  int `json:"stopped_count"`
	// The companies that never charge past a budget: their calls run in verified
	// hardware.
	VerifiedHardware *StringList `json:"verified_hardware"`

	// The row that is open, nil for none, its calls that went past a budget, and
	// how they lead from the ones the app holds.
	Open         *SidecarModelProviderRow    `json:"open"`
	OverrunsRead *SidecarReadState           `json:"overruns_read"`
	Overruns     *SidecarModelOverrunRowList `json:"overruns"`
	Window       *SidecarListWindow          `json:"window"`

	// The answer that is reviewed, nil for none.
	Review *SidecarModelProviderReview `json:"review"`
	// Why the last answer was not taken, "" for none, and the provider it was
	// for. On ur.io also SidecarSaveNoKey or SidecarSaveNotConfirmed.
	ErrorProvider string `json:"error_provider"`
	ErrorId       string `json:"error_id"`

	Notices *SidecarModelProviderNoticeList `json:"notices"`
}

// The page as it is now, never nil.
func (self *SidecarModelProvidersViewController) GetSnapshot() *SidecarModelProvidersSnapshot {
	return self.GetSnapshotSince(0)
}

// The page as it is now, with the calls that changed since heldVersion.
func (self *SidecarModelProvidersViewController) GetSnapshotSince(heldVersion int64) *SidecarModelProvidersSnapshot {
	now, version, held := self.since(heldVersion)
	return now.snapshot(version, held)
}

func (self *sidecarModelProvidersState) snapshot(version int64, held *sidecarModelProvidersState) *SidecarModelProvidersSnapshot {
	snapshot := &SidecarModelProvidersSnapshot{
		Version: version, Read: self.read.snapshot(), OverrunsRead: self.overrunsRead.snapshot(), Rows: NewSidecarModelProviderRowList(),
		VerifiedHardware: NewStringList(), Overruns: NewSidecarModelOverrunRowList(), Notices: NewSidecarModelProviderNoticeList(),
		ErrorProvider: self.errorProvider, ErrorId: self.errorId,
	}
	var heldOverruns *sidecarWindow[SidecarModelOverrunRow]
	if held != nil && held.open == self.open {
		heldOverruns = &held.overruns
	}
	snapshot.Window = sidecarListWindowOf(&self.overruns, heldOverruns, snapshot.Overruns.Add)
	providers := self.providers
	if providers == nil {
		return snapshot
	}
	snapshot.CanAnswer = providers.canAnswer
	snapshot.VerifiedHardware.addAll(providers.verified...)
	for i := range providers.providers {
		row := providers.providers[i].row(providers.canAnswer)
		row.Sending = self.sending == row.Key
		snapshot.Rows.Add(row)
		if row.Question && row.CanKeep {
			snapshot.QuestionCount += 1
		}
		if row.State == SidecarModelProviderPaused || row.State == SidecarModelProviderStopped {
			snapshot.StoppedCount += 1
		}
		if row.Key == self.open {
			snapshot.Open = row
		}
	}
	if provider := self.provider(self.reviewed); provider != nil {
		snapshot.Review = provider.review(self.answer)
		snapshot.Review.Changed, snapshot.Review.Sending = self.changed, self.sending == provider.provider
	}
	for _, notice := range self.notices {
		if provider := self.provider(notice.provider); provider != nil {
			snapshot.Notices.Add(&SidecarModelProviderNotice{
				Key: notice.key, Provider: notice.provider, Name: provider.name, Paused: provider.state == SidecarModelProviderPaused,
				Again: notice.again, CanStop: notice.again && providers.canAnswer && provider.takes(SidecarModelProviderStop),
				CanAnswer: providers.canAnswer, Overrun: notice.charge,
			})
		}
	}
	return snapshot
}

func (self *sidecarModelProvider) row(canAnswer bool) *SidecarModelProviderRow {
	return &SidecarModelProviderRow{
		Key: self.provider, Name: self.name, TierId: self.tierId, State: self.state, Question: self.open,
		CanKeep:     canAnswer && self.takes(SidecarModelProviderKeep),
		CanStop:     canAnswer && self.takes(SidecarModelProviderStop),
		CanResume:   canAnswer && self.takes(SidecarModelProviderResume),
		StopUnknown: canAnswer && self.state != SidecarModelProviderStopped && self.stop == nil,
		AnsweredBy:  self.answeredBy, AnswerMillis: self.answerMillis,
		OverrunCount: self.overrunCount, OverrunNanoUsd: self.overrunNanoUsd, SinceAnswerCount: self.sinceAnswer,
		Latest: self.latest,
	}
}

func (self *sidecarModelProvider) review(answer string) *SidecarModelProviderReview {
	review := &SidecarModelProviderReview{
		Revision: self.digest(), Provider: self.provider, Name: self.name, Answer: answer, Moves: NewSidecarModelProviderMoveList(),
	}
	if answer != SidecarModelProviderStop || self.stop == nil {
		return review
	}
	moves := slices.Clone(self.stop.moves)
	slices.SortStableFunc(moves, func(a sidecarModelProviderMove, b sidecarModelProviderMove) int {
		switch {
		case (a.provider == "") == (b.provider == ""):
			return 0
		case a.provider != "":
			return -1
		}
		return 1
	})
	for _, move := range moves {
		if move.provider == "" {
			review.StopCount += 1
		} else {
			review.MoveCount += 1
		}
		review.Moves.Add(&SidecarModelProviderMove{Model: move.model, Destination: move.providerName})
	}
	return review
}
