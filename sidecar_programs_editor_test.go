//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Exercise the actual SDK adapter against the daemon's strict parameter types. A preview, its
// edit and acceptance each require their own request. Neither review grants history by default.
func TestProgramsEditorOverDaemon(t *testing.T) {
	original, derived := sidecar.NewId(), sidecar.NewId()
	daemon := newTestingListenersDaemon(nil)
	calls := []string{}
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls = append(calls, name)
		if !confirmed {
			return nil, sidecar.ErrProgramPersonAct
		}
		decoder := json.NewDecoder(bytes.NewReader(params))
		decoder.DisallowUnknownFields()
		switch name {
		case sidecar.DaemonMethodProgramEditor, sidecar.DaemonMethodProgramPropose:
			request := &sidecar.DaemonProgramEditorParams{}
			if err := decoder.Decode(request); err != nil {
				return nil, err
			}
			if request.Program != original.String() || request.Goal != "original goal" || !request.AllowHistory {
				return nil, errors.New("changed editor inputs")
			}
			if name == sidecar.DaemonMethodProgramEditor {
				if request.EditorReview != "" {
					return nil, errors.New("a review spent an earlier review")
				}
				return &sidecar.ProgramEditorReview{ReviewId: "reviewed", ProgramId: original, Goal: "masked goal", AllowHistory: true}, nil
			}
			if request.EditorReview != "reviewed" {
				return nil, errors.New("missing review")
			}
			return &sidecar.ProgramEditorPreview{Proposal: "initial", ParentId: original}, nil
		case sidecar.DaemonMethodProgramDecide:
			decision := &sidecar.DaemonProgramDecisionParams{}
			if err := decoder.Decode(decision); err != nil {
				return nil, err
			}
			if decision.Proposal == "initial" && decision.Decision == "edit" && len(decision.PlanModels) == 0 && decision.Instructions["writer"] == "new instruction" {
				return &sidecar.ProgramEditorPreview{Proposal: "edited", ParentId: original}, nil
			}
			if decision.Proposal != "edited" || decision.Decision != "accept" || len(decision.Instructions) != 0 || decision.PlanModels["writer"] != "personal-model" {
				return nil, errors.New("stale proposal")
			}
			return &sidecar.ProgramEditorPreview{Proposal: "accepted", ProgramId: derived, ParentId: original, Accepted: true}, nil
		case sidecar.DaemonMethodProgramExportReview:
			review := &sidecar.DaemonProgramExportReviewParams{}
			if err := decoder.Decode(review); err != nil {
				return nil, err
			}
			if review.Program != derived.String() || review.Proposal != "accepted" || !review.History ||
				!slices.Equal(review.Citations, []string{"node"}) || !slices.Equal(review.Binary, []string{"part"}) {
				return nil, errors.New("the file lost an explicit selection")
			}
			return &sidecar.ProgramExportReview{ReviewId: "file"}, nil
		case sidecar.DaemonMethodProgramShareReview:
			review := &sidecar.DaemonProgramShareReviewParams{}
			if err := decoder.Decode(review); err != nil {
				return nil, err
			}
			if review.Program != derived.String() || review.Proposal != "accepted" || review.History ||
				len(review.Citations) != 0 || len(review.Binary) != 0 || review.Goal != "" {
				return nil, errors.New("the share inherited an earlier selection")
			}
			return &sidecar.ProgramShareReview{ReviewId: "share"}, nil
		}
		return nil, errors.New("unexpected archive write")
	}
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	id := original.String()
	decode := func(data string, err error) map[string]any {
		t.Helper()
		result := map[string]any{}
		if err != nil || json.Unmarshal([]byte(data), &result) != nil {
			t.Fatalf("SDK editor response failed: %v", err)
		}
		return result
	}
	review := decode(programs.ReviewEditor(id, `{"goal":"original goal","allow_history":true}`))
	if review["review_id"] != "reviewed" || review["goal"] != "masked goal" {
		t.Fatal("the reviewed input was not the one the daemon supplied")
	}
	preview := decode(programs.ProposeExport(id, `{"goal":"original goal","allow_history":true,"editor_review":"reviewed"}`))
	edit := decode(programs.DecideExport(preview["proposal"].(string), "edit", `{"writer":"new instruction"}`))
	accepted := decode(programs.DecideExportWithPlans(edit["proposal"].(string), `{"writer":"personal-model"}`))
	if accepted["proposal"] != "accepted" || accepted["accepted"] != true || accepted["program_id"] != derived.String() {
		t.Fatal("the accepted program did not replace the reviewed proposal")
	}
	file := decode(programs.ReviewExport(derived.String(), `{"proposal":"accepted","history":true,"citations":["node"],"binary":["part"]}`))
	share := decode(programs.ReviewShare(derived.String(), `{"proposal":"accepted"}`))
	if file["review_id"] != "file" || share["review_id"] != "share" || len(calls) != 6 {
		t.Fatal("the model, file and share decisions were not independent")
	}
}

// Refuse a malformed act before touching either backend.
func TestProgramsEditorRejectsUnreviewedRequests(t *testing.T) {
	id := sidecar.NewId().String()
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background()})
	for _, request := range []func() (string, error){
		func() (string, error) { return programs.ReviewEditor(id, `{"goal":""}`) },
		func() (string, error) { return programs.ReviewEditor(id, `{"goal":"x","unknown":true}`) },
		func() (string, error) { return programs.ReviewEditor(id, `{"goal":"x"} {}`) },
		func() (string, error) { return programs.ReviewEditor(id, `{"goal":"x","editor_review":"old"}`) },
		func() (string, error) { return programs.ProposeExport(id, `{"goal":"x"}`) },
		func() (string, error) { return programs.DecideExport("", "accept", "") },
		func() (string, error) { return programs.DecideExport("old", "accept", `{"agent":"edit"}`) },
		func() (string, error) { return programs.DecideExport("old", "edit", `{}`) },
		func() (string, error) { return programs.DecideExport("old", "write", "") },
		func() (string, error) { return programs.DecideExportWithPlans("old", `{}`) },
		func() (string, error) { return programs.DecideExportWithPlans("old", `{"agent":""}`) },
		func() (string, error) { return programs.ReviewExport(id, `{"binary":["part"]}`) },
		func() (string, error) { return programs.ReviewShare(id, `{"citations":["node"],"history":true}`) },
	} {
		if _, err := request(); !errors.Is(err, errSidecarProgramsRequest) {
			t.Errorf("malformed request got %v", err)
		}
	}
}
