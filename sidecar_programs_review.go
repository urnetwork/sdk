//go:build !ios_extension && (!js || sidecar_page)

// The program controller's private checks and evaluation sheets. A fresh
// snapshot supplies the exact entry, finding and action the person can take.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The paired network comes only from the controller, never from the app's JSON.
type sidecarTemplateReviewParams struct {
	Network   string                               `json:"network,omitempty"`
	ProgramId *sidecar.Id                          `json:"program_id,omitempty"`
	Rule      string                               `json:"rule,omitempty"`
	Change    *sidecar.ProgramTemplateCheckRequest `json:"change,omitempty"`
}

// Reads the installed checks and the actions available on this device.
func (self *SidecarPrograms) TemplateChecks(programId string) (string, error) {
	return self.templateReviewWithCtx(self.ctx(), programId, false, "")
}

// Reads measured results and any compared drafts. No new model work starts.
func (self *SidecarPrograms) TemplateReport(programId string) (string, error) {
	return self.templateReviewWithCtx(self.ctx(), programId, true, "")
}

// Either, ended by ctx as well, for a view that closes before the answer. A report is of rule alone, "" for the newest.
func (self *SidecarPrograms) templateReviewWithCtx(ctx context.Context, programId string, report bool, rule string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.templateReview(ctx, programId, report, rule) })
}

// Reads the newest report on one rule, by its name in the view's own list.
func (self *SidecarPrograms) TemplateRuleReport(programId string, rule string) (string, error) {
	if rule == "" {
		return "", errSidecarProgramsRequest
	}
	return self.templateReviewWithCtx(self.ctx(), programId, true, rule)
}

// Only the selected controller's member is eligible.
func (self *SidecarPrograms) templateReview(ctx context.Context, programId string, report bool, rule string) (string, error) {
	id, err := sidecarProgramsId(programId)
	if err != nil {
		return "", err
	}
	if local := self.args.local; local != nil {
		standing, err := local.ProgramStanding()
		if err != nil {
			return "", err
		}
		if report {
			return sidecarProgramsJson(standing.TemplateRuleReport(ctx, id, rule))
		}
		return sidecarProgramsJson(standing.TemplateChecks(ctx, id))
	}
	remote := self.args.remote
	if remote == nil {
		return "", errSidecarProgramsNoCore
	}
	method := "program.template.checks"
	if report {
		method = "program.template.report"
	}
	request := &sidecarTemplateReviewParams{Network: sidecarSupportNetwork(remote), ProgramId: &id, Rule: rule}
	var reply json.RawMessage
	if err := remote.call(ctx, method, request, false, &reply); err != nil {
		return "", err
	}
	return string(reply), nil
}

// Not useful on the single reviewed finding.
func (self *SidecarPrograms) TemplateFinding(requestJson string) error {
	return traceWithError(func() error { return self.templateCheckChange(requestJson, false) })
}

// Resume a paused rule without changing its existing history or the CI job.
func (self *SidecarPrograms) ResumeTemplateCheck(requestJson string) error {
	return traceWithError(func() error { return self.templateCheckChange(requestJson, true) })
}

// A confirmation covers one shape. Reject extra, duplicate and aliased keys
// and mixed actions before any backend can observe a tap.
func (self *SidecarPrograms) templateCheckChange(requestJson string, resume bool) error {
	request := &sidecar.ProgramTemplateCheckRequest{}
	raw, err := sidecar.CanonicalJson([]byte(requestJson))
	if err != nil || sidecarComputeDecode(requestJson, request) != nil || request.ProgramId == (sidecar.Id{}) ||
		request.EntryId == (sidecar.Id{}) || request.Rule == "" || resume != (request.FindingId == nil) ||
		request.FindingId != nil && *request.FindingId == (sidecar.Id{}) {
		return errSidecarProgramsRequest
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return errSidecarProgramsRequest
	}
	expected, err := sidecar.CanonicalJson(encoded)
	if err != nil || !bytes.Equal(expected, raw) {
		return errSidecarProgramsRequest
	}
	if local := self.args.local; local != nil {
		standing, err := local.ProgramStanding()
		if err != nil {
			return err
		}
		if resume {
			return standing.ResumeTemplateCheck(self.ctx(), request, true)
		}
		return standing.TemplateFinding(self.ctx(), request, true)
	}
	remote := self.args.remote
	if remote == nil {
		return errSidecarProgramsNoCore
	}
	method := "program.template.finding"
	if resume {
		method = "program.template.resume"
	}
	params := &sidecarTemplateReviewParams{Network: sidecarSupportNetwork(remote), Change: request}
	var reply json.RawMessage
	return remote.call(self.ctx(), method, params, true, &reply)
}
