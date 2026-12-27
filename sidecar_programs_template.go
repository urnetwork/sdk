//go:build !ios_extension && (!js || sidecar_page)

// The program gallery and the person's preview, install and update over either backend.
// The app renders the preview and sends its digest with the person's choices.

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Lists this device's verified release, including while its daemon is unavailable.
func (self *SidecarPrograms) Templates() (string, error) {
	return traceWithReturnError(func() (string, error) { return sidecarProgramsJson(sidecar.ProgramTemplates(), nil) })
}

// Reads a repository snapshot without saving a program, filing an approval or running checks.
func (self *SidecarPrograms) Preview(requestJson string) (string, error) {
	return self.previewWithCtx(self.ctx(), requestJson)
}

// Preview, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) previewWithCtx(ctx context.Context, requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.templateRequest(ctx, requestJson, false) })
}

// Files the exact preview on a person's confirmation. A changed snapshot requires another preview.
func (self *SidecarPrograms) Install(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.templateRequest(self.ctx(), requestJson, true) })
}

// Only a resolved network may provide the runner and repository.
func (self *SidecarPrograms) templateRequest(ctx context.Context, requestJson string, install bool) (string, error) {
	request := &sidecar.ProgramTemplateRequest{}
	if sidecarComputeDecode(requestJson, request) != nil || request.Template == "" || request.Network != "" || install && request.PreviewSha256 == "" {
		return "", errSidecarProgramsRequest
	}
	if request.DraftChange {
		if request.Template != "evals" || request.Update || request.ProgramId == nil || *request.ProgramId == (sidecar.Id{}) ||
			request.EntryId == nil || *request.EntryId == (sidecar.Id{}) || request.Repository != "" || request.Trigger != "" ||
			request.Zone != "" || request.ReviewerModel != "" || request.ReviewerQuote != "" ||
			request.Pending != nil && (!install || *request.Pending == (sidecar.Id{})) {
			return "", errSidecarProgramsRequest
		}
	} else if request.Pending != nil || request.ProgramId != nil {
		return "", errSidecarProgramsRequest
	}
	if local := self.args.local; local != nil {
		standing, err := local.ProgramStanding()
		if err != nil {
			return "", err
		}
		if install {
			return sidecarProgramsJson(standing.InstallTemplate(sidecar.WithPersonStart(ctx, sidecar.SidecarActionProgramSchedule), request, true))
		}
		return sidecarProgramsJson(standing.PreviewTemplate(ctx, request))
	}
	remote := self.args.remote
	if remote == nil {
		return "", errSidecarProgramsNoCore
	}
	method, call := "program.template.preview", remote.call
	if install {
		// once approved, it answers after the first run, whose checks have times of their own
		method, call = "program.template.install", self.callApart
	}
	network := sidecarSupportNetwork(remote)
	request.Network = network
	var result json.RawMessage
	if err := call(ctx, method, request, install, &result); err != nil {
		return "", err
	}
	if sidecarSupportNetwork(remote) != network || request.DraftChange && !templateSettingsResponse(request, install, result) {
		return "", errSidecarProgramsRequest
	}
	return string(result), nil
}

// An older daemon cannot accept the predecessor on an ordinary install.
// Refuse any response that lost that distinction, even on a stale link.
func templateSettingsResponse(request *sidecar.ProgramTemplateRequest, install bool, raw json.RawMessage) bool {
	if install {
		result := &sidecar.ProgramTemplateResult{}
		if json.Unmarshal(raw, result) != nil || !result.DraftChange || result.Program != *request.ProgramId ||
			result.Schedule == (sidecar.Id{}) || result.Branch != "" || result.Draft || result.Parked || result.Findings != 0 {
			return false
		}
		if result.Pending != "" {
			id, err := sidecar.ParseId(result.Pending)
			if err != nil || id == (sidecar.Id{}) || request.Pending != nil && id != *request.Pending {
				return false
			}
		}
		return true
	}
	result := &sidecar.ProgramTemplatePreview{}
	if json.Unmarshal(raw, result) != nil || !result.DraftChange || result.Template != "evals" ||
		result.ProgramId == nil || *result.ProgramId != *request.ProgramId ||
		result.PreviousEntryId == nil || *result.PreviousEntryId != *request.EntryId ||
		result.ScheduleId == nil || *result.ScheduleId == (sidecar.Id{}) || result.ScheduleEntryId == nil || *result.ScheduleEntryId == (sidecar.Id{}) ||
		result.Prefix != "" || result.Proposal || result.PreviewSha256 == "" || result.PriorAction == "" ||
		len(result.Files) != 0 || len(result.Changes) != 0 || len(result.Checks) != 0 || len(result.Reviewers) == 0 {
		return false
	}
	if result.Drafts == nil {
		return request.DraftModel == ""
	}
	return request.DraftModel != "" && request.DraftModel == result.Drafts.Model
}
