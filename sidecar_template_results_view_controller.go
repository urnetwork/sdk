//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_template_results_view_controller.go -- an installed template's checks,
// or its eval report (DESIGN-UI T52, T53). Both are reads; on the checks a person
// says a finding is not useful, or lets a paused rule hold branches back again.
// Such a word is sent once, for the page it was read on, and the page is read
// again after, whatever came of it.

import (
	"context"
)

// Where a template's results come from. Each method runs off the view's
// goroutine.
type sidecarTemplateResultsSource interface {
	sidecarViewMember
	checks(ctx context.Context, programId string) ([]byte, error)
	report(ctx context.Context, programId string) ([]byte, error)
	// says a finding is not useful, or resumes a paused rule: the request's
	// finding_id tells them apart
	mark(ctx context.Context, request []byte) error
	resume(ctx context.Context, request []byte) error
}

type SidecarTemplateResultsListener interface {
	TemplateResultsChanged()
}

// What the page draws. Immutable.
type SidecarTemplateResultsSnapshot struct {
	Version   int64             `json:"version"`
	ProgramId string            `json:"program_id"`
	Read      *SidecarReadState `json:"read"`
	// of the checks shown, for Mark and Resume, which refuse any other
	ChecksVersion int64 `json:"checks_version"`
	// nil before they are read, and on the other page
	Checks *SidecarTemplateChecks `json:"checks"`
	Report *SidecarTemplateReport `json:"report"`
	// a word is on its way, by the key of its row or finding, "" for none
	SendingKey string `json:"sending_key"`
	// a SidecarReviewProblem* value, "" for none
	Problem string `json:"problem"`
}

// The snapshot's state. Immutable.
type sidecarTemplateResultsState struct {
	read          sidecarRead
	checksVersion int64
	checks        *SidecarTemplateChecks
	report        *SidecarTemplateReport
	sendingKey    string
	problem       string
}

type sidecarTemplateResults struct {
	checks *SidecarTemplateChecks
	report *SidecarTemplateReport
}

type SidecarTemplateResultsViewController struct {
	*sidecarView[sidecarTemplateResultsState]
	source    sidecarTemplateResultsSource
	programId string
	isReport  bool
	// between Start and Stop
	shown bool

	reader *sidecarReader[sidecarTemplateResultsState, *sidecarTemplateResults]
	words  sidecarViewSends
}

// Opens the checks of a program's template, for the member signed in to api.
func (self *Sidecar) OpenTemplateChecksViewController(api *Api, programId string) *SidecarTemplateResultsViewController {
	programId = idTextOf(programId)
	return newSidecarTemplateResultsViewController(self.ctx, newSidecarTemplateResultsSource(self, api), programId, false, defaultSidecarViewSettings())
}

// Opens the report of its eval.
func (self *Sidecar) OpenTemplateReportViewController(api *Api, programId string) *SidecarTemplateResultsViewController {
	programId = idTextOf(programId)
	return newSidecarTemplateResultsViewController(self.ctx, newSidecarTemplateResultsSource(self, api), programId, true, defaultSidecarViewSettings())
}

func newSidecarTemplateResultsViewController(
	ownerCtx context.Context,
	source sidecarTemplateResultsSource,
	programId string,
	isReport bool,
	viewSettings *sidecarViewSettings,
) *SidecarTemplateResultsViewController {
	self := &SidecarTemplateResultsViewController{source: source, programId: programId, isReport: isReport}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarTemplateResultsState{}, sidecarViewHooks[sidecarTemplateResultsState]{
		member: source,
		left: func(state *sidecarTemplateResultsState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.shown = true
			self.reader.ask(false)
		},
		stop: func() { self.shown = false },
	})
	self.reader = &sidecarReader[sidecarTemplateResultsState, *sidecarTemplateResults]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTemplateResultsState) *sidecarRead { return &state.read },
		read:   self.readResults,
		set:    setSidecarTemplateResults,
	}
	return self
}

func (self *SidecarTemplateResultsViewController) AddListener(listener SidecarTemplateResultsListener) Sub {
	return self.listen(listener.TemplateResultsChanged)
}

func (self *SidecarTemplateResultsViewController) GetSnapshot() *SidecarTemplateResultsSnapshot {
	state, version, _ := self.since(0)
	return &SidecarTemplateResultsSnapshot{
		Version: version, ProgramId: self.programId, Read: state.read.snapshot(), ChecksVersion: state.checksVersion, Checks: state.checks, Report: state.report,
		SendingKey: state.sendingKey, Problem: state.problem,
	}
}

func (self *SidecarTemplateResultsViewController) readResults(ctx context.Context) (*sidecarTemplateResults, error) {
	results := &sidecarTemplateResults{}
	if self.isReport {
		encoded, err := self.source.report(ctx, self.programId)
		if err != nil {
			return nil, err
		}
		results.report = newSidecarTemplateReport(encoded, self.programId)
	} else {
		encoded, err := self.source.checks(ctx, self.programId)
		if err != nil {
			return nil, err
		}
		results.checks = newSidecarTemplateChecks(encoded, self.programId)
	}
	if results.checks == nil && results.report == nil {
		return nil, &sidecarReadError{}
	}
	return results, nil
}

func setSidecarTemplateResults(state *sidecarTemplateResultsState, results *sidecarTemplateResults) bool {
	state.checks = results.checks
	state.report = results.report
	if results.checks == nil {
		return false
	}
	state.checksVersion += 1
	return results.checks.Rows.Len() == 0 && results.checks.Fast == nil
}

func (self *SidecarTemplateResultsViewController) Refresh() {
	self.do(func() {
		self.change(func(state *sidecarTemplateResultsState) {
			state.problem = ""
		})
		self.reader.ask(true)
	})
}

// Says that a finding of the checks of version is not useful.
func (self *SidecarTemplateResultsViewController) Mark(checksVersion int64, findingKey string) {
	self.do(func() {
		self.send(checksVersion, func(row *SidecarTemplateCheckRow) (string, string) {
			for _, finding := range row.Findings.getAll() {
				if finding.Key == findingKey && finding.CanMark {
					return finding.Key, finding.Key
				}
			}
			return "", ""
		}, self.source.mark)
	})
}

// Lets a paused rule of the checks of version hold branches back again.
func (self *SidecarTemplateResultsViewController) Resume(checksVersion int64, rowKey string) {
	self.do(func() {
		self.send(checksVersion, func(row *SidecarTemplateCheckRow) (string, string) {
			if row.Key == rowKey && row.CanResume {
				return row.Key, ""
			}
			return "", ""
		}, self.source.resume)
	})
}

// Sends one word for the row that select finds one in: the key shown while it is
// on its way, and the finding it is about.
func (self *SidecarTemplateResultsViewController) send(checksVersion int64, find func(row *SidecarTemplateCheckRow) (key string, findingId string), write func(ctx context.Context, request []byte) error) {
	state := self.current()
	if state.checks == nil || state.checksVersion != checksVersion || state.sendingKey != "" {
		return
	}
	for _, row := range state.checks.Rows.getAll() {
		key, findingId := find(row)
		if key == "" {
			continue
		}
		request := sidecarJsonObject{}
		request.setText("program_id", self.programId)
		request.setText("entry_id", state.checks.entryId)
		request.setText("rule", row.Key)
		if findingId != "" {
			request.setText("finding_id", findingId)
		}
		self.change(func(state *sidecarTemplateResultsState) {
			// the page is spent, so that no word is sent twice for it
			state.checksVersion += 1
			state.sendingKey = key
			state.problem = ""
		})
		sidecarViewSend(self.sidecarView, &self.words, func(ctx context.Context) (bool, error) {
			return true, write(ctx, request.encode())
		}, func(_ bool, err error) {
			self.change(func(state *sidecarTemplateResultsState) {
				state.sendingKey = ""
				if err != nil {
					state.problem = sidecarReviewProblem(err, SidecarReviewProblemActFailed)
				}
			})
			// what it came to is on the page, whether or not the answer came
			if self.shown {
				self.reader.ask(false)
			}
		})
		return
	}
}
