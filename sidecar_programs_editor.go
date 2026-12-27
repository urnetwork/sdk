//go:build !ios_extension && (!js || sidecar_page)

// Goal-based exports for the apps (§29.7, QD-1512 and QD-2058). A model review never
// invokes the model. Editing or accepting turns over the proposal id. Even acceptance
// cannot write an archive or share. The person chooses that in a separate review.

package sdk

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodProgramEditor  = "program.export.editor"
	sidecarControlMethodProgramPropose = "program.export.propose"
	sidecarControlMethodProgramDecide  = "program.export.decide"
)

type sidecarProgramEditorOptions struct {
	Goal         string `json:"goal"`
	AllowHistory bool   `json:"allow_history"`
	EditorReview string `json:"editor_review,omitempty"`
}

type sidecarControlProgramEditorParams struct {
	Network      string `json:"network,omitempty"`
	Program      string `json:"program"`
	Goal         string `json:"goal"`
	AllowHistory bool   `json:"allow_history"`
	EditorReview string `json:"editor_review,omitempty"`
}

type sidecarControlProgramDecisionParams struct {
	Network      string            `json:"network,omitempty"`
	Proposal     string            `json:"proposal"`
	Decision     string            `json:"decision"`
	Instructions map[string]string `json:"instructions,omitempty"`
	PlanModels   map[string]string `json:"plan_models,omitempty"`
}

// ReviewEditor shows the default model and any applicable disclosure for a goal and
// the person's explicit permission to use history. It does not grant that disclosure.
func (self *SidecarPrograms) ReviewEditor(programId string, optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.editor(self.ctx(), programId, optionsJson, false)
	})
}

// ProposeExport invokes the editor only for an exact review. The preview is inert.
// It is neither an instruction to save a program nor an export authorization.
func (self *SidecarPrograms) ProposeExport(programId string, optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.editor(self.ctx(), programId, optionsJson, true)
	})
}

// The review, or the proposal, ended by ctx as well as with the core.
func (self *SidecarPrograms) editor(ctx context.Context, programId string, optionsJson string, propose bool) (string, error) {
	id, err := sidecarProgramsId(programId)
	if err != nil {
		return "", err
	}
	var options sidecarProgramEditorOptions
	if !validProgramOptions(optionsJson, &options) || strings.TrimSpace(options.Goal) == "" ||
		propose != (options.EditorReview != "") || (propose && strings.TrimSpace(options.EditorReview) == "") {
		return "", errSidecarProgramsRequest
	}
	exporter, remote, err := self.exportBackend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		params := &sidecarControlProgramEditorParams{
			Network: sidecarSupportNetwork(remote), Program: id.String(), Goal: options.Goal,
			AllowHistory: options.AllowHistory, EditorReview: options.EditorReview,
		}
		var result json.RawMessage
		if propose {
			// as long as the model works: one given up would have spent the review and the model's charges
			err = sidecarCallApart(ctx, remote, sidecarControlMethodProgramPropose, params, true, &result)
		} else {
			err = remote.call(ctx, sidecarControlMethodProgramEditor, params, true, &result)
		}
		if err != nil {
			return "", err
		}
		return string(result), nil
	}
	args := &sidecar.ProgramEditorArgs{
		ProgramId: id, Goal: options.Goal, AllowHistory: options.AllowHistory, EditorReview: options.EditorReview,
	}
	if propose {
		return sidecarProgramsJson(exporter.Propose(ctx, args, true))
	}
	return sidecarProgramsJson(exporter.ReviewEditor(ctx, args, true))
}

// DecideExport edits, accepts or discards one proposal. Instructions is a JSON
// object keyed by agent for an edit, otherwise empty. Use only the returned token.
func (self *SidecarPrograms) DecideExport(proposal string, decision string, instructionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var instructions map[string]string
		if !validProgramOptions(instructionsJson, &instructions) || strings.TrimSpace(proposal) == "" {
			return "", errSidecarProgramsRequest
		}
		switch decision {
		case "edit":
			if len(instructions) == 0 {
				return "", errSidecarProgramsRequest
			}
		case "accept", "discard":
			if len(instructions) != 0 {
				return "", errSidecarProgramsRequest
			}
		default:
			return "", errSidecarProgramsRequest
		}
		return self.decideExport(proposal, decision, instructions, nil)
	})
}

// DecideExportWithPlans accepts the shown revision with an explicit plan-model choice
// per named agent. A selection never carries across an edit, proposal or program.
func (self *SidecarPrograms) DecideExportWithPlans(proposal string, planModelsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var planModels map[string]string
		if strings.TrimSpace(proposal) == "" || !validProgramOptions(planModelsJson, &planModels) || len(planModels) == 0 {
			return "", errSidecarProgramsRequest
		}
		for agent, model := range planModels {
			if strings.TrimSpace(agent) == "" || strings.TrimSpace(model) == "" {
				return "", errSidecarProgramsRequest
			}
		}
		return self.decideExport(proposal, "accept", nil, planModels)
	})
}

func (self *SidecarPrograms) decideExport(proposal string, decision string, instructions map[string]string, planModels map[string]string) (string, error) {
	exporter, remote, err := self.exportBackend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		params := &sidecarControlProgramDecisionParams{
			Network: sidecarSupportNetwork(remote), Proposal: proposal, Decision: decision, Instructions: instructions, PlanModels: planModels,
		}
		var result json.RawMessage
		if err := remote.call(self.ctx(), sidecarControlMethodProgramDecide, params, true, &result); err != nil {
			return "", err
		}
		return string(result), nil
	}
	args := &sidecar.ProgramEditorDecision{Proposal: proposal, Decision: decision, Instructions: instructions, PlanModels: planModels}
	return sidecarProgramsJson(exporter.Decide(self.ctx(), args, true))
}

// Accept the existing empty options value or one complete JSON object. A second value must never override a decision.
func validProgramOptions(text string, options any) bool {
	if text == "" {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(text), "{") && json.Valid([]byte(text)) && sidecarComputeDecode(text, options) == nil
}

func validProgramHistory(history bool, proposal string, citations []string, binary []string) bool {
	if !history {
		return len(citations) == 0 && len(binary) == 0
	}
	return (proposal != "") == (len(citations) != 0)
}
